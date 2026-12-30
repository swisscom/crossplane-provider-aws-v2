# Changelog

User-visible changes of provider-aws-v2. Format:
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), provider versions
follow [Semantic Versioning](https://semver.org/). Kinds have their own API
version; `v1alpha1` kinds may change incompatibly in a minor release, with
migration notes here
([versioning](docs/development.md#releasing)). Per-kind details are in
`internal/controller/<service>/<kind>/README.md`.

## [Unreleased]

### Added

- Prometheus metrics of the AWS API requests:
  `provider_aws_api_calls_total` by service, operation and result, and,
  for the kinds listed in `--managed-resource-metrics` (off by default),
  `provider_aws_managed_resource_api_calls_total` and
  `provider_aws_managed_resource_reconciles_total` per managed resource;
  for ProvisionedProduct also the hits and misses of its Service Catalog
  caches (`provider_aws_servicecatalog_cache_lookups_total`)
  ([docs/components/metrics.md](docs/components/metrics.md)).
- iam: `Policy`, a customer managed policy with its document and tags,
  identified by its name (external name) and path. A changed document
  becomes a new default policy version; the oldest non-default version
  is deleted when IAM's limit of 5 is reached.
  Example: `examples/iam/policy.yaml`.
- kms: `Key` (key policy, enabled state, automatic rotation, tags;
  deletion schedules the key for deletion after `pendingWindowInDays`, and
  a deletion scheduled outside Crossplane is cancelled), `Alias` and
  `Grant`, both referencing a `Key` in the same namespace. Examples:
  `examples/kms/`.
- servicecatalog: `ProvisionedProduct`, with drift detection of the product,
  version, provisioning parameters (read from the CloudFormation stack) and
  tags, and the outputs in the status. Tags are managed exactly, removals
  included, with an added `aws2.crossplane.io/tag-set` tag;
  `tagsIgnore` lists tags that are neither compared nor changed. If a
  product doesn't allow tag updates, tags aren't updated and the
  `TagsSynced` condition is False. Parameters not set in the spec keep
  their value on update.
  Service Catalog responses that rarely change are cached to reduce paid
  API calls.
  Example:
  `examples/servicecatalog/provisionedproduct.yaml`.

### Fixed

- Credentials from `WebIdentity` and `assumeRole` are reused across
  reconciles until they expire. Before, every reconcile of every managed
  resource requested new credentials from STS.

## [0.2.0] - 2026-11-09

### Added

- opensearch: `Domain`, including its access policy (`accessPolicies`, also
  as multi-line JSON), tags, engine upgrades and the master user password
  from a Secret. Example:
  `examples/opensearch/domain.yaml`.
- cloudwatchlogs: `LogGroup` (retention, KMS key, deletion protection, tags)
  and the account-level `ResourcePolicy`. Examples:
  `examples/cloudwatchlogs/`.

### Changed

- ec2: `SecurityGroup`, `SecurityGroupIngressRule` and
  `SecurityGroupEgressRule` apply only the tags in the spec. They no
  longer add the `crossplane-kind`, `crossplane-name`,
  `crossplane-namespace` and `crossplane-providerconfig` tags, and remove
  them from existing resources on the next reconcile. Add them to
  `spec.forProvider.tags` to keep them
  ([ADR 0012](docs/adr/0012-only-spec-tags.md)).

### Fixed

- docdb: tags starting with `aws:`, which AWS sets and which can't be
  changed, are ignored. Before, the provider tried to remove them and the
  resource never became up to date.
- rds, docdb: creating a resource no longer replaces `spec.forProvider`
  with the values AWS returns. Set fields keep the user's value and are no
  longer cleared when the create response leaves them empty.
  AWS values are still in `status.atProvider` and, where the kind
  late-initializes, filled into unset fields on the next observe.

## [0.1.0] - 2026-10-27

First release (proof of concept). Details per kind are in its README.

### Added

- Native Crossplane v2 provider for AWS: AWS SDK for Go v2,
  namespaced managed resources only, API groups `*.aws2.crossplane.io`.
- Managed resources:
  - rds: `DBInstance`
  - docdb: `DBCluster`, `DBInstance`, `DBSubnetGroup`,
    `DBClusterParameterGroup`
  - ec2: `SecurityGroup`, `SecurityGroupIngressRule`,
    `SecurityGroupEgressRule`
- Drift detection and update of all updatable fields.
- `ProviderConfig` (namespaced) and `ClusterProviderConfig` with `Secret`,
  `IRSA`, `PodIdentity` and `WebIdentity` credentials and role assumption.
- Code generator and importer to add kinds from AWS API models or from
  crossplane-contrib/provider-aws.

[0.2.0]: https://github.com/swisscom/crossplane-provider-aws-v2/releases/tag/v0.2.0
[0.1.0]: https://github.com/swisscom/crossplane-provider-aws-v2/releases/tag/v0.1.0
