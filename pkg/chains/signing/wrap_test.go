/*
Copyright 2026 The Tekton Authors
Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at
    http://www.apache.org/licenses/LICENSE-2.0
Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package signing

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"github.com/in-toto/in-toto-golang/in_toto"
	"github.com/secure-systems-lab/go-securesystemslib/dsse"
	"github.com/sigstore/sigstore/pkg/signature"
	"golang.org/x/crypto/ssh"
)

type testSigner struct {
	signature.SignerVerifier
	typ string
}

func (t *testSigner) Type() string  { return t.typ }
func (t *testSigner) Cert() string  { return "" }
func (t *testSigner) Chain() string { return "" }

func TestWrapECDSA_KeepsSSHFingerprintKeyID(t *testing.T) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sv, err := signature.LoadECDSASignerVerifier(priv, crypto.SHA256)
	if err != nil {
		t.Fatal(err)
	}

	wrapped, err := Wrap(&testSigner{SignerVerifier: sv, typ: TypeX509})
	if err != nil {
		t.Fatal(err)
	}

	payload := []byte(`{"hello":"ecdsa"}`)
	envBytes, err := wrapped.SignMessage(bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}

	var env dsse.Envelope
	if err := json.Unmarshal(envBytes, &env); err != nil {
		t.Fatal(err)
	}
	if len(env.Signatures) != 1 {
		t.Fatalf("got %d signatures, want 1", len(env.Signatures))
	}

	sshpk, err := ssh.NewPublicKey(&priv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	want := ssh.FingerprintSHA256(sshpk)
	if env.Signatures[0].KeyID != want {
		t.Fatalf("keyID = %q, want SSH fingerprint %q", env.Signatures[0].KeyID, want)
	}
}

func TestWrapMLDSA87_SucceedsAndVerifies(t *testing.T) {
	priv, err := mldsa.GenerateKey(mldsa.MLDSA87())
	if err != nil {
		t.Fatal(err)
	}
	sv, err := signature.LoadMLDSASignerVerifier(priv)
	if err != nil {
		t.Fatal(err)
	}

	wrapped, err := Wrap(&testSigner{SignerVerifier: sv, typ: TypeX509})
	if err != nil {
		t.Fatalf("Wrap with ML-DSA-87: %v", err)
	}

	payload := []byte(`{"hello":"mldsa87"}`)
	envBytes, err := wrapped.SignMessage(bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}

	var env dsse.Envelope
	if err := json.Unmarshal(envBytes, &env); err != nil {
		t.Fatal(err)
	}
	if len(env.Signatures) != 1 {
		t.Fatalf("got %d signatures, want 1", len(env.Signatures))
	}
	keyID := env.Signatures[0].KeyID
	if !strings.HasPrefix(keyID, "SHA256:") {
		t.Fatalf("keyID %q missing SHA256: prefix", keyID)
	}

	// golang.org/x/crypto/ssh now supports ML-DSA, so keyID stays on the SSH path.
	sshpk, err := ssh.NewPublicKey(priv.PublicKey())
	if err != nil {
		t.Fatal(err)
	}
	want := ssh.FingerprintSHA256(sshpk)
	if keyID != want {
		t.Fatalf("keyID = %q, want SSH fingerprint %q", keyID, want)
	}

	verifier, err := signature.LoadMLDSAVerifier(priv.PublicKey())
	if err != nil {
		t.Fatal(err)
	}
	ev, err := dsse.NewEnvelopeVerifier(&mldsaDSSEVerifier{verifier: verifier, pub: priv.PublicKey(), keyID: keyID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ev.Verify(context.Background(), &env); err != nil {
		t.Fatalf("DSSE envelope verify failed: %v", err)
	}
	if env.PayloadType != in_toto.PayloadType {
		t.Fatalf("payload type = %q, want %q", env.PayloadType, in_toto.PayloadType)
	}
}

func TestPublicKeyID_SPKIFallbackWhenSSHUnsupported(t *testing.T) {
	k, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub := k.Public()
	if _, err := ssh.NewPublicKey(pub); err == nil {
		t.Fatal("expected ssh.NewPublicKey to reject *ecdh.PublicKey")
	}

	keyID, err := publicKeyID(pub)
	if err != nil {
		t.Fatal(err)
	}

	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(der)
	want := "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
	if keyID != want {
		t.Fatalf("keyID = %q, want SPKI fingerprint %q", keyID, want)
	}
}

// mldsaDSSEVerifier adapts sigstore's ML-DSA verifier to go-securesystemslib DSSE.
type mldsaDSSEVerifier struct {
	verifier signature.Verifier
	pub      crypto.PublicKey
	keyID    string
}

func (v *mldsaDSSEVerifier) Verify(_ context.Context, data, sig []byte) error {
	return v.verifier.VerifySignature(bytes.NewReader(sig), bytes.NewReader(data))
}

func (v *mldsaDSSEVerifier) KeyID() (string, error) { return v.keyID, nil }

func (v *mldsaDSSEVerifier) Public() crypto.PublicKey { return v.pub }
