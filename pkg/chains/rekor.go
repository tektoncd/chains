/*
Copyright 2020 The Tekton Authors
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
	"crypto/mldsa"
	"crypto/sha256"

	"github.com/pkg/errors"
	"github.com/sigstore/cosign/v2/pkg/cosign"
	rc "github.com/sigstore/rekor/pkg/client"
	"github.com/sigstore/rekor/pkg/generated/client"
	"github.com/sigstore/rekor/pkg/generated/models"
	"github.com/sigstore/sigstore/pkg/cryptoutils"
	"github.com/tektoncd/chains/pkg/chains/annotations"
	"github.com/tektoncd/chains/pkg/chains/formats"
	"github.com/tektoncd/chains/pkg/chains/objects"
	"github.com/tektoncd/chains/pkg/chains/signing"
	"github.com/tektoncd/chains/pkg/config"
)

const (
	RekorAnnotation = "chains.tekton.dev/transparency-upload"

	// TransparencySkippedMLDSA is stored on chains.tekton.dev/transparency when
	// upload is intentionally skipped because public Rekor v1 does not accept
	// ML-DSA entries. Setting the annotation also prevents upload retries.
	TransparencySkippedMLDSA = "skipped-mldsa-rekor-v1-unsupported"
)

// errTransparencySkippedMLDSA is returned by UploadTlog when the signer uses
// ML-DSA. Callers must treat this as a non-fatal constrained-path skip, not a
// signing failure. Seam for a future PQC-capable Rekor endpoint.
var errTransparencySkippedMLDSA = errors.New("skipping Rekor upload: ML-DSA signatures are not accepted by Rekor v1 (constrained path until PQC Rekor)")

// IsTransparencySkipped reports whether err is an intentional transparency skip.
func IsTransparencySkipped(err error) bool {
	return errors.Is(err, errTransparencySkippedMLDSA)
}

type rekor struct {
	c *client.Rekor
}

type rekorClient interface {
	UploadTlog(ctx context.Context, signer signing.Signer, signature, rawPayload []byte, cert, payloadFormat string) (*models.LogEntryAnon, error)
}

func (r *rekor) UploadTlog(ctx context.Context, signer signing.Signer, signature, rawPayload []byte, cert, payloadFormat string) (*models.LogEntryAnon, error) {
	if signerUsesMLDSA(signer) {
		return nil, errTransparencySkippedMLDSA
	}
	pkoc, err := publicKeyOrCert(signer, cert)
	if err != nil {
		return nil, errors.Wrap(err, "public key or cert")
	}
	if _, ok := formats.IntotoAttestationSet[config.PayloadType(payloadFormat)]; ok {
		return cosign.TLogUploadDSSEEnvelope(ctx, r.c, signature, pkoc)
	}

	h := sha256.New()
	if _, err := h.Write(rawPayload); err != nil {
		return nil, errors.Wrap(err, "error checksuming payload")
	}
	return cosign.TLogUpload(ctx, r.c, signature, h, pkoc)
}

// signerUsesMLDSA reports whether the signer's public key is ML-DSA.
// Used to gate Rekor v1 upload (classical-only) without failing the TaskRun.
func signerUsesMLDSA(signer signing.Signer) bool {
	pub, err := signer.PublicKey()
	if err != nil {
		return false
	}
	_, ok := pub.(*mldsa.PublicKey)
	return ok
}

// return the cert if we have it, otherwise return public key
func publicKeyOrCert(signer signing.Signer, cert string) ([]byte, error) {
	if cert != "" {
		return []byte(cert), nil
	}
	pub, err := signer.PublicKey()
	if err != nil {
		return nil, errors.Wrap(err, "getting public key")
	}
	pem, err := cryptoutils.MarshalPublicKeyToPEM(pub)
	if err != nil {
		return nil, errors.Wrap(err, "key to pem")
	}
	return pem, nil
}

var getRekor = func(url string) (rekorClient, error) {
	rekorClient, err := rc.GetRekorClient(url)
	if err != nil {
		return nil, err
	}
	return &rekor{
		c: rekorClient,
	}, nil
}

func shouldUploadTlog(cfg config.Config, obj objects.TektonObject) bool {
	// if transparency isn't enabled, return false
	if !cfg.Transparency.Enabled {
		return false
	}
	// if transparency is enabled and verification is disabled, return true
	if !cfg.Transparency.VerifyAnnotation {
		return true
	}

	// Already uploaded, don't do it again
	if _, ok := obj.GetAnnotations()[annotations.ChainsTransparencyAnnotation]; ok {
		return false
	}

	// verify the annotation
	ann := obj.GetAnnotations()[RekorAnnotation]
	return ann == "true"
}
