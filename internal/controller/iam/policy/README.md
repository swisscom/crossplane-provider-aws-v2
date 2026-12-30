# iam/Policy

Manages a customer managed IAM policy (`Policy.iam.aws2.crossplane.io`):
its policy document and tags.

## Origin

Generated from scratch on 2026-12-30 (`apis/iam/generator-config.yaml`,
`apis/iam/codegen.yaml`).

## Behavior

- **Region**: IAM is global; the kind has no `region` field and the
  provider calls IAM in `us-east-1`.
- **External name**: the policy name, by default `metadata.name`. Names
  that `metadata.name` can't hold (upper case, `_`, `+`, `=`, `,`, `@`)
  are set with the `crossplane.io/external-name` annotation. The ARN is
  built from the name, `path` (default `/`) and the account and partition
  of the credentials (`sts:GetCallerIdentity`, cached per access key). An
  existing policy is managed by giving its name and path; its document and
  tags are then overwritten with the spec.
- **Create**: `CreatePolicy` with the external name, `path`,
  `description`, `policyDocument` and the spec tags (no others are added).
  `policyDocument` is optional in the schema, so that Observe-only
  resources (`managementPolicies: [Observe]`) need only the name and
  `path`, but required to create a policy.
- **Observe**: `GetPolicy`, then `GetPolicyVersion` of the default
  version for the document (IAM returns it URL-encoded).
- **Drift**: unset fields aren't managed.
  - `policyDocument`, compared as JSON (AWS reformats policies).
  - tags, if `tags` is set (keys starting with `aws:` are ignored); an
    empty list removes all tags.
  - `path` and `description` can't be changed: a difference is reported
    as an error. The old path is taken from `status.atProvider.arn`; if
    the resource is deleted, the policy at the old path is deleted.
- **Update**: a changed document is a new version (`CreatePolicyVersion`
  with `SetAsDefault`). IAM keeps at most 5 versions: if there are 5, the
  oldest non-default version is deleted first (`ListPolicyVersions`,
  `DeletePolicyVersion`). A default version changed outside Crossplane is
  corrected the same way, with a new version. Tags: `UntagPolicy`,
  `TagPolicy`.
- **Delete**: the non-default versions are deleted, then `DeletePolicy`.
  A policy that is gone already counts as deleted.
- **Status**: `arn`, `policyName`, `policyID`, `defaultVersionID`,
  `policyDocument` (of the default version), `attachmentCount`,
  `permissionsBoundaryUsageCount`, `isAttachable`, `createDate`,
  `updateDate`. The document is not copied into the spec: an
  Observe-only resource shows it here, to be copied into
  `spec.forProvider` before switching to full management.
- **Conditions**: Available once the policy exists.
- **IAM**: `iam:CreatePolicy`, `iam:GetPolicy`, `iam:GetPolicyVersion`,
  `iam:ListPolicyVersions`, `iam:DeletePolicyVersion`, `iam:DeletePolicy`,
  `iam:CreatePolicyVersion`; `iam:TagPolicy` and `iam:UntagPolicy` for
  tags. `sts:GetCallerIdentity` needs no permission.

| Hook | Why |
|------|-----|
| connector | IAM and STS clients from the same config; ARN prefix cache |
| `preObserve` | policy ARN from the external name and path; error on a path change |
| `preCreate` | policy name from the external name; requires `policyDocument` |
| `postObserve` | Available condition |
| `isUpToDate` | IAM has no update operation; reads the default version's document into the status, compares it and the tags, checks immutable fields |
| `update` | new default version, version limit, tags |
| `preDelete` | policy ARN; deletes the non-default versions, which `DeletePolicy` requires |

## Limitations

- A policy that is attached to users, groups or roles can't be deleted:
  `DeletePolicy` fails with `DeleteConflict` until it is detached.
- Old versions are kept (up to 5, for rollback in AWS); the provider
  deletes only the oldest when it needs room for a new one.
- Moving a policy to another path needs a new policy: IAM can't change
  the path, and the name stays taken until the old policy is deleted.
- An existing policy at another path than `path` isn't found; creating
  it then fails with `EntityAlreadyExists` (IAM policy names are unique
  per account).
- Two resources with the same external name (e.g. in different
  namespaces) manage the same policy.

## Examples

[`examples/iam/policy.yaml`](../../../../examples/iam/policy.yaml).

## History

| Date | PR | Change |
|------|--------|--------|
| 2026-12-30 | | Generated from scratch |
