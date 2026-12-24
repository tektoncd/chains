<!--
---
linkTitle: "Crypto inventory"
weight: 31
---
-->

# Cryptographic inventory

NSA Action 1 style inventory of where Tekton Chains uses cryptography.
Operators can fold this into their own crypto inventories. Algorithms and
status reflect the ML-DSA-87 opt-in work on the x509 signer path.

Related: [Signing](signing.md) (policy, keygen, constrained paths).

## Signing and keys

| Use | Location | Algorithm(s) | PQ status |
|-----|----------|--------------|-----------|
| x509 signer (`signing-secrets` / `x509.pem`) | `pkg/chains/signing/x509` | PKCS#8 **ECDSA**; **ML-DSA-87** (opt-in). Rejects ML-DSA-44/65, Ed25519, RSA on this path | Classical default; ML-DSA-87 available |
| Cosign key (`cosign.key` + password) | `pkg/chains/signing/x509` → `cosign.LoadPrivateKey` | RSA / ECDSA / Ed25519 (encrypted cosign PEM) | Classical; Ed25519 not CNSA 2.0 |
| Keyless / Fulcio ephemeral key | `pkg/chains/signing/x509` Fulcio path | ECDSA P-256 (cosign default) | Classical; gated on Fulcio PQC CA |
| KMS signers (AWS / Azure / GCP / Vault) | `pkg/chains/signing/kms` | Provider-dependent (typically ECDSA/RSA) | ML-DSA blocked on provider + Chains wiring |

## Attestation packaging and transparency

| Use | Location | Algorithm(s) / format | PQ status |
|-----|----------|----------------------|-----------|
| DSSE wrap + key ID | `pkg/chains/signing/wrap.go` | Signer-dependent; key ID = SSH SHA256 fingerprint when possible, else SHA256(SPKI DER) | Works with ML-DSA (SSH supports ML-DSA; SPKI fallback for other types) |
| Transparency log upload | `pkg/chains/rekor.go` | Rekor **v1** via cosign `TLogUpload*` | Classical only; **ML-DSA upload skipped** with annotation `skipped-mldsa-rekor-v1-unsupported` |
| Fulcio / TUF roots | Fulcio signer init | Classical TUF / Fulcio roots today | PQC roots with Sigstore PQC stack (~mid-2027) |

## Transport (not Chains-terminated)

| Use | Notes | PQ status |
|-----|-------|-----------|
| Kubernetes API, OCI registries, Rekor/Fulcio HTTP, KMS, GCS/DocDB/Archivista | Platform / client TLS | Configure TLS 1.3 and hybrid ML-KEM on the platform (RHEL/OpenShift); Chains does not terminate these connections |
| OIDC tokens (Fulcio) | IdP JOSE algorithms | Server-side; track with IdP / Sigstore PQC design |

## Size notes (ML-DSA-87 vs ECDSA P-256)

| | ECDSA P-256 (typical) | ML-DSA-87 |
|--|----------------------|-----------|
| Signature | ~64–72 B | ~4,627 B |
| Public key (SPKI) | ~91 B | ~2,592 B |
| Per-artifact storage impact | Small | ~7–10 KiB class — fine for OCI / DocDB; within K8s annotation limits for tekton backend |

## Out of scope / tracked elsewhere

* Trusted Resources signing (Pipelines / `tkn`) — separate from Chains
* Dual classical + ML-DSA simultaneous signing — future product choice
* Claiming FIPS or CNSA **validation** for a cluster — deployment-specific; see signing cryptographic policy
