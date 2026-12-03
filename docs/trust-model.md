<!--
---
linkTitle: "Trust Model"
weight: 15
---
-->

# Trust Model

This doc describes what Tekton Chains trusts, what a signed attestation from
Chains therefore proves, and which permissions an operator has to keep tight for
that statement to stay true.

## Chains is a post-execution observer

Chains does not run the build and does not observe it while it happens. It
watches `TaskRun` and `PipelineRun` objects, and when one is complete it reads
the object and signs what it finds: the results and the timings from its status,
the run spec, and the resolved task or pipeline definition. It has no independent
source of truth about what the build actually executed.

So the object is the boundary, not the process behind it. The status is one of the
inputs, and not the whole of it: the SLSA external parameters also carry the run
spec — the parameters, the task or pipeline reference, the resolved definition —
and, when the run was resolved remotely, the resolver's own provenance. Read the
trust set as four parts:

- whatever wrote the status: the results that become the subjects, the timings,
  the resolved spec snapshot;
- whoever created the run and set its spec;
- the Task and Pipeline definitions, from the cluster or from a remote resolver;
- the Chains configuration that decides what is signed, with which key, and
  where the result goes.

In a standard installation the first of those is the Tekton Pipelines controller,
which is why Chains can be described as trusting the Pipelines controller, and
through it the cluster's own RBAC.

## Anyone who can write the status can change what is signed

Anyone who can update `taskruns/status` (or `pipelineruns/status`) can change
what Chains signs: the results that become provenance subjects, the task spec
that becomes the build definition, the start and completion times.

Chains' own controller is granted that permission, to the
`tekton-chains-controller` service account through the
`tekton-chains-controller-cluster-access` ClusterRole in
[`config/100-rolebinding.yaml`](../config/100-rolebinding.yaml). What the role
grants and what the controller does are not the same thing: Chains reads the
status and never writes it, and what it does write are its own annotations under
`chains.tekton.dev/` — the signing state, and the payload, signature, certificate
and chain when the `tekton` storage backend is enabled — plus finalizers on the
objects it reconciles. So the status verbs in that role are wider than the
signing path needs; they are a candidate for a least-privilege tightening rather
than a requirement of it.

That distinction does not soften the boundary, because anyone who can assume that
service account can write the status verb itself, whether or not Chains does:

```yaml
- apiGroups: ["tekton.dev"]
  resources: ["tasks/status", "clustertasks/status", "taskruns/status", "pipelines/status", "pipelineruns/status", "pipelineresources/status", "runs/status"]
  verbs: ["get", "list", "create", "update", "delete", "patch", "watch"]
```

In a standard Tekton Pipelines install the Pipelines controller holds the same
permission.
Any principal you add to that set — a custom controller, an operator's own
reconciler, a `ClusterRoleBinding` written for an integration — becomes part of
the trust boundary as well. Review it the way you would review write access to
the signing key, because that is what it is in practice.

On a cluster where several teams share the control plane, prefer:

- no role other than the Pipelines and Chains controllers with `update` on
  `taskruns/status` and `pipelineruns/status`;
- Task and Pipeline definitions owned by the platform team, or a curated catalog,
  rather than accepted from tenants one at a time;
- a reviewed list of who may create `TaskRun`s in the namespaces Chains watches
  (see [Namespaces Restrictions](config.md#namespaces-restrictions-in-chains-controller)).

## Results are user-controlled

Task results such as `IMAGE_URL` and `IMAGE_DIGEST` are whatever the Task wrote
them to be. Chains uses them to decide which artifact the attestation is about,
so a Task that reports the wrong digest produces a correctly signed attestation
about the wrong image.

If Task authorship is untrusted, the provenance is only as good as the catalog it
came from. That is why the type-hinting tasks in the Tekton catalog report the
url and revision they actually resolved at build time
(see [SLSA Provenance](slsa-provenance.md)).

## Where the signed output goes

`storage.oci.repository` decides where attestations are stored (see
[Chains Configuration](config.md#oci-configuration)); with it unset, they go
alongside the image they refer to, in the repository the build pushed to, which
is the artifact's own repository and not something the credentials choose.

Chains has no credential of its own. It authenticates to the registry as the
`ServiceAccount` the `TaskRun` runs as, from the secrets mounted into that
ServiceAccount; `imagePullSecrets` are deliberately ignored, because Chains only
ever pushes. That is also the identity the build runs as, so a push credential
Chains can read is a credential the build can read. The separation this section
recommends therefore cannot be made with credentials alone today: what an
operator can enforce is the destination — a repository the pipeline never pushes
images to, a registry grant for that ServiceAccount limited to the attestation
path, and a verification policy that names the repository it accepts. A signing
identity distinct from the build's is a gap in the OCI backend, not a setting.

One exception: with `storage.oci.encoding-format: sigstore-bundle` the override is
ignored, because a referrer has to live in the repository of the image it points
at. In that mode the tenant's own image repository is where the attestation
lands, whatever `storage.oci.repository` says. See
[Things to keep in mind in `sigstore-bundle` mode](oci-encoding-format.md#things-to-keep-in-mind-in-sigstore-bundle-mode).

## What the provenance proves

Chains produces SLSA provenance describing what the build platform observed: who
ran which Task or Pipeline, with which inputs, producing which outputs, at what
time, and it signs that statement with a key the platform controls.

That is evidence toward the [SLSA Build track](https://slsa.dev/spec/v1.2/build-track-basics),
not a level a build holds. Build L1 is provenance that exists; L2 asks for more
than a signature — a hosted build platform that generates and signs the
provenance, and consumers that verify its authenticity instead of trusting the
artifact's origin. Chains can supply the signed statement and the verification
side of that, but the platform properties are the operator's, and an attestation
nobody verifies establishes nothing. So the honest reading is that Chains
produces evidence an auditor or a policy can weigh; it does not certify a level
by itself.

It is also not end-to-end content verification. Provenance does not prove that the build was
hermetic, that its dependencies were the ones the lockfile names, that no
compromised step ran inside the build, or that the image is safe to deploy.
Those are properties of the pipeline, not of the attestation, and the verifier
has to establish them separately — for example with a policy that pins the
allowed builders, source repositories and entry points.

## Checklist for a multi-tenant deployment

- `taskruns/status` and `pipelineruns/status` write access limited to the
  Pipelines and Chains controllers.
- Task and Pipeline definitions from a trusted catalog, not from tenants.
- `storage.oci.repository` set, with a registry grant for the build's
  ServiceAccount limited to the attestation path.
- Verification policy pinning the builder identity, the source repository and
  the expected entry point, in addition to the signature itself.
- Whoever consumes the attestations must know which key they trust, and where
  that key is kept.
