<!--
---
linkTitle: "Signing"
weight: 30
---
-->

# Signing Artifacts

## Signing Secrets

To get started signing things in Chains, you will need to generate a keypair and instruct Chains to sign with it via a Kubernetes secret.
Chains expects a private key, and password if the key is encrypted, to exist in a Kubernetes secret `signing-secrets` in the `tekton-chains` namespace.

Chains supports a few different signature schemes, including x509 and KMS systems.

This doc explains how to generate keys and configure Chains for each type.
Note, **only one** of the following keys needs to be set up for Chains to work:

* [x509](#x509)
* [Cosign](#cosign)
* [KMS](#KMS)
* [Keyless signing](sigstore.md#keyless-signing-mode)

See also [Cryptographic policy](#cryptographic-policy), [Crypto inventory](crypto-inventory.md), and [Constrained paths](#constrained-paths).

## Cryptographic policy

Chains signs build attestations and (optionally) OCI image signatures. That is
**integrity and authenticity**, not confidentiality: attestation payloads are
readable; only the private key is secret.

Guidance from the NSA “Immediate Actions to Push Toward Post-Quantum” advisory
and the Red Hat PQC migration KB applies strongly to **National Security
Systems (NSS)** and CNSA 2.0 environments. It is **not** a blanket claim that
classical algorithms are broken for all users. Chains’ posture:

* **Default remains classical ECDSA** for existing deployments (zero breaking change).
* **ML-DSA-87** is supported on the `x509.pem` path as an **opt-in** post-quantum
  signature algorithm (FIPS 204 / CNSA 2.0 signature suite).
* ML-DSA-44 and ML-DSA-65 keys are **rejected** on the x509 path (not CNSA 2.0-approved).
* Ed25519 is **not** accepted on the `x509.pem` path (never shipped there despite older docs).
* Ed25519 may still load via the encrypted `cosign.key` path; it is **not** post-quantum
  and **not** CNSA 2.0-approved — plan migration to ML-DSA-87 where policy requires PQC.
* For **new classical** keys where verifier compatibility allows, prefer **ECDSA P-384**
  over P-256 as an interim classical choice; Cosign’s generator still often defaults to P-256.
* Sigstore’s Go ML-DSA APIs are marked **experimental** and may change. Shipping ML-DSA
  support in Chains is a **capability**, not a claim of FIPS module validation or CNSA
  certification for a given deployment (capability ≠ compliance).

CNSSP-15 / CNSA 2.0 timeline (signatures): ML-DSA required in **new** products/services
from **1 Jan 2027**; broader protocol mandates extend further (see CNSA 2.0). Operators
should follow their own contractual and regulatory requirements.

## x509

For x509, Chains expects the private key to be stored in a secret called `signing-secrets` with the following structure:

* `x509.pem` (the private key)

Chains also has the following requirements:

* The private key must be stored as an unencrypted PKCS#8 PEM file (`BEGIN PRIVATE KEY`)
* Supported key types on this path:
  * **ECDSA** (existing; typically P-256 or P-384)
  * **ML-DSA-87** only (post-quantum; see [Generate an ML-DSA-87 key](#generate-an-ml-dsa-87-key))

Unsupported on `x509.pem`: ML-DSA-44, ML-DSA-65, Ed25519, RSA, and other PKCS#8 types.

The key type is detected automatically from the PKCS#8 key. No ConfigMap change is required
to select ML-DSA versus ECDSA.

### Generate an ECDSA key

```shell
openssl ecparam -genkey -name prime256v1 | openssl pkcs8 -topk8 -nocrypt -out x509.pem
# Or for P-384:
# openssl ecparam -genkey -name secp384r1 | openssl pkcs8 -topk8 -nocrypt -out x509.pem

kubectl create secret generic signing-secrets \
  --from-file=x509.pem \
  -n tekton-chains
```

### Generate an ML-DSA-87 key

Requires OpenSSL **3.5+** (or another tool that emits PKCS#8 ML-DSA-87), or Go 1.27+:

```shell
# OpenSSL 3.5+
openssl genpkey -algorithm ML-DSA-87 -out x509.pem

kubectl create secret generic signing-secrets \
  --from-file=x509.pem \
  -n tekton-chains
```

Go 1.27 sketch (write PKCS#8 PEM to `x509.pem`):

```go
package main

import (
	"crypto/mldsa"
	"crypto/x509"
	"encoding/pem"
	"os"
)

func main() {
	priv, err := mldsa.GenerateKey(mldsa.MLDSA87())
	if err != nil {
		panic(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		panic(err)
	}
	_ = os.WriteFile("x509.pem", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600)
}
```

ML-DSA-87 signatures and keys are larger than ECDSA (on the order of a few KiB per
signature). Chains storage backends accept this size; Kubernetes annotation limits
(256 KiB per object) remain ample for typical tekton-backend use.

### Verifying ML-DSA signatures

**Honest gap (verifier-first):** released Cosign CLI and sigstore-go **cannot** yet
verify ML-DSA Chains signatures the way they verify ECDSA. Public Sigstore PQC
infrastructure (including a PQC-capable Rekor) is targeted around **mid-2027** and
will be a separate stack from classical Rekor v1.

Until then, operators can:

* Verify with a small Go program using sigstore/sigstore `signature.LoadMLDSAVerifier`
  against the public key and the signed payload / DSSE PAE (same library Chains uses).
* Use private PQC-capable deployments (for example RHTAS PQC / RHCS ML-DSA CA paths)
  when those products are available in your environment.
* Keep classical ECDSA signing for workflows that must interoperate with today’s Cosign
  verify-attestation UX.

Do not enable ML-DSA in production until you have a tested verification path for your
consumers.

## Cosign

For cosign, Chains expects the encrypted private key to be stored in a secret called `signing-secrets` with the following structure:

* `cosign.key` (the cosign-generated private key)
* `cosign.password` (the password to decrypt the private key)

Chains also has the following requirements:

* The private key must be stored as an encrypted PEM file of type `ENCRYPTED COSIGN PRIVATE KEY`

Cosign-generated keys are typically RSA, ECDSA, or Ed25519. Ed25519 via this path remains
loadable for compatibility but is not post-quantum; see [Cryptographic policy](#cryptographic-policy).

### Generate cosign Keypair

To create a cosign keypair, `cosign.key` and `cosign.pub`, install [cosign](https://github.com/sigstore/cosign) and run the following:

```shell
cosign generate-key-pair k8s://tekton-chains/signing-secrets
```

Cosign will prompt you for a password, and create the Kubernetes secret for you.

## KMS

Chains uses a ["go-cloud"](https://github.com/google/go-cloud) URI like scheme for KMS references.
Chains supports GCP KMS and Hashicorp Vault today, but we would love to add support for more.

You can configure Chains to use a specific KMS key using the `signers.kms.kmsref` config key in `chains-config`.

For GCP, this should have the structure of `gcpkms://projects/<project>/locations/<location>/keyRings/<keyring>/cryptoKeys/<key>`
where `location`, `keyring`, and `key` are filled in appropriately.

For Vault, this should have the structure of `hashivault://<keyname>`, where the `keyname` is filled out appropriately.

For AWS, this should have the structure of `awskms://[ENDPOINT]/[ID/ALIAS/ARN]` (endpoint optional).

For Azure, this should have the structure of `azurekms://[VAULT_NAME][VAULT_URL]/[KEY_NAME]`.

KMS-backed **ML-DSA** signing is out of scope until cloud KMS providers expose ML-DSA and
Chains is updated to use it. See [Constrained paths](#constrained-paths).

### Authentication

Most likely, you will need to set up some additional authentication so that the `chains-controller` deployment has access to your KMS service for signing.

For Vault, if you use Token-based authentication, store the token as a secret. Mount this secret to a specific path within the tekton-chains-controller container. Specify the mounted path as the value for the `chains-config` config map key `signers.kms.auth.token-path`. This approach can also be applied to other KMS providers that support token-based authentication. Note that the existing configuration option `signers.kms.auth.token` will still work. If both values are set, `signers.kms.auth.token-path` will take precedence.

For GCP/GKE, we suggest enabling [Workload Identity](https://cloud.google.com/kubernetes-engine/docs/how-to/workload-identity), and giving your service account `Cloud KMS Admin` permissions.
Other Service Account techniques would work as well.

## Constrained paths

Paths that are not fully post-quantum yet. Chains still signs and stores artifacts when
using an ML-DSA-87 `x509.pem` key; the rows below describe what is deferred.

| Path | Interim control | Upgrade trigger |
|------|-----------------|-----------------|
| **Rekor / transparency upload** | ML-DSA uploads are **skipped**; annotation `chains.tekton.dev/transparency=skipped-mldsa-rekor-v1-unsupported`; signing/storage continue | Public or private PQC-capable Rekor (Sigstore PQC target ~mid-2027; RHTAS PQC private log) |
| **Cosign / sigstore-go verify** | Use Go `LoadMLDSAVerifier` or private PQC tooling; do not rely on classical Cosign verify for ML-DSA | Cosign / sigstore-go PQC releases |
| **Fulcio keyless** | Remains ECDSA P-256 ephemeral keys today | Fulcio PQC CA / Sigstore PQC stack or private ML-DSA CA (e.g. RHCS) |
| **KMS signers** | Classical algorithms per provider | Provider ML-DSA GA + Chains KMS wiring |
| **TLS to APIs / registries** | Not terminated by Chains; use platform TLS 1.3 / hybrid ML-KEM where available | RHEL / OpenShift PQC status pages |

Full inventory: [crypto-inventory.md](crypto-inventory.md).

## Troubleshooting

If your signing secrets is already populated, you may get the following error:

```shell
Error from server (AlreadyExists): secrets "signing-secrets" already exists
```

Simply delete the secret and then recreate as described above:

```shell
kubectl delete secret signing-secrets -n tekton-chains
```
