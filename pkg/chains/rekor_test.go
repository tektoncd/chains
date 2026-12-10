/*
Copyright 2021 The Tekton Authors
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

package chains

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/mldsa"
	"crypto/rand"
	"testing"

	"github.com/sigstore/sigstore/pkg/signature"
	"github.com/tektoncd/chains/pkg/chains/annotations"
	"github.com/tektoncd/chains/pkg/chains/objects"
	"github.com/tektoncd/chains/pkg/chains/signing"
	"github.com/tektoncd/chains/pkg/config"
	v1 "github.com/tektoncd/pipeline/pkg/apis/pipeline/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type rekorTestSigner struct {
	signature.SignerVerifier
}

func (s *rekorTestSigner) Type() string  { return signing.TypeX509 }
func (s *rekorTestSigner) Cert() string  { return "" }
func (s *rekorTestSigner) Chain() string { return "" }

func TestShouldUploadTlog(t *testing.T) {
	tests := []struct {
		description string
		cfg         config.TransparencyConfig
		annotations map[string]string
		expected    bool
	}{
		{
			description: "transparency disabled",
			cfg: config.TransparencyConfig{
				Enabled:          false,
				VerifyAnnotation: true,
			},
			annotations: map[string]string{RekorAnnotation: "true"},
			expected:    false,
		},
		{
			description: "transparency enabled, verify annotation disabled",
			cfg: config.TransparencyConfig{
				Enabled:          true,
				VerifyAnnotation: false,
			},
			expected: true,
		},
		{
			description: "annotation doesn't exist",
			cfg: config.TransparencyConfig{
				Enabled:          true,
				VerifyAnnotation: true,
			},
			annotations: map[string]string{RekorAnnotation: "f"},
			expected:    false,
		},
		{
			description: "annotation exists",
			cfg: config.TransparencyConfig{
				Enabled:          true,
				VerifyAnnotation: true,
			},
			annotations: map[string]string{RekorAnnotation: "true"},
			expected:    true,
		},
		{
			description: "already uploaded",
			cfg: config.TransparencyConfig{
				Enabled:          true,
				VerifyAnnotation: true,
			},
			annotations: map[string]string{annotations.ChainsTransparencyAnnotation: "foo"},
			expected:    false,
		},
	}

	for _, test := range tests {
		t.Run(test.description, func(t *testing.T) {
			tr := &v1.TaskRun{
				ObjectMeta: metav1.ObjectMeta{
					Annotations: test.annotations,
				},
			}
			cfg := config.Config{Transparency: test.cfg}
			trObj := objects.NewTaskRunObjectV1(tr)
			got := shouldUploadTlog(cfg, trObj)
			if got != test.expected {
				t.Fatalf("got (%v) doesn't match expected (%v)", got, test.expected)
			}
		})
	}
}

func TestSignerUsesMLDSA(t *testing.T) {
	ecdsaPriv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecdsaSV, err := signature.LoadECDSASignerVerifier(ecdsaPriv, crypto.SHA256)
	if err != nil {
		t.Fatal(err)
	}
	if signerUsesMLDSA(&rekorTestSigner{ecdsaSV}) {
		t.Fatal("ECDSA signer reported as ML-DSA")
	}

	mldsaPriv, err := mldsa.GenerateKey(mldsa.MLDSA87())
	if err != nil {
		t.Fatal(err)
	}
	mldsaSV, err := signature.LoadMLDSASignerVerifier(mldsaPriv)
	if err != nil {
		t.Fatal(err)
	}
	if !signerUsesMLDSA(&rekorTestSigner{mldsaSV}) {
		t.Fatal("ML-DSA signer not detected")
	}
}

func TestUploadTlog_SkipsMLDSA(t *testing.T) {
	priv, err := mldsa.GenerateKey(mldsa.MLDSA87())
	if err != nil {
		t.Fatal(err)
	}
	sv, err := signature.LoadMLDSASignerVerifier(priv)
	if err != nil {
		t.Fatal(err)
	}

	// nil Rekor client is fine: skip must happen before any network call.
	r := &rekor{}
	entry, err := r.UploadTlog(context.Background(), &rekorTestSigner{sv}, []byte("sig"), []byte("payload"), "", "in-toto")
	if entry != nil {
		t.Fatalf("expected nil entry, got %#v", entry)
	}
	if !IsTransparencySkipped(err) {
		t.Fatalf("expected transparency skipped error, got %v", err)
	}
}

func TestShouldUploadTlog_SkipsAfterMLDSAAnnotation(t *testing.T) {
	tr := &v1.TaskRun{
		ObjectMeta: metav1.ObjectMeta{
			Annotations: map[string]string{
				annotations.ChainsTransparencyAnnotation: TransparencySkippedMLDSA,
			},
		},
	}
	cfg := config.Config{
		Transparency: config.TransparencyConfig{
			Enabled:          true,
			VerifyAnnotation: true,
		},
	}
	if shouldUploadTlog(cfg, objects.NewTaskRunObjectV1(tr)) {
		t.Fatal("expected shouldUploadTlog false after ML-DSA skip annotation")
	}
}
