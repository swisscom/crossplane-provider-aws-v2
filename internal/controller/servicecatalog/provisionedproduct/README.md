# servicecatalog/ProvisionedProduct

Manages an AWS Service Catalog provisioned product
(`ProvisionedProduct.servicecatalog.aws2.crossplane.io`).

## Origin

Generated from scratch (`apis/servicecatalog/generator-config.yaml`,
`apis/servicecatalog/codegen.yaml`), not imported. Most of the behavior
below is hand-written in `setup.go` and `cache.go`.

## Behavior

- **External name**: the provisioned product name, by default `metadata.name`.
- **Clients**: a custom connector builds a Service Catalog and a
  CloudFormation client from the same AWS config. Service Catalog returns
  no provisioning parameters; they are read from the CloudFormation stack.
- **Observe**: `DescribeProvisionedProduct` by name, and
  `GetProvisionedProductOutputs` once the provisioned product was provisioned
  successfully.
- **Validation**: `productID` and `productName`, and
  `provisioningArtifactID` and `provisioningArtifactName`, are mutually
  exclusive; Observe and Create fail before calling AWS if both are set.
- **Create**: `ProvisionProduct` with a new idempotency token.
- **Drift** (unset fields aren't managed):
  - product and provisioning artifact: compared by ID. Names in the spec
    (`productName`, `provisioningArtifactName`) are resolved to IDs with
    `DescribeProduct` (cached for 15 minutes, see below), so a product that
    is replaced by one with the same name is followed. A cached result is
    only trusted if it agrees with what runs: if a name isn't in it or
    resolves to another ID, the product is described again, so a version
    published, recreated or removed, or a product shared, since then is
    seen right away. A name that doesn't exist, or that several products
    have, is an error. (`DescribeProvisioningArtifact` would be enough for the artifact,
    but returns nothing for products of imported portfolios.)
  - `provisioningParameters`: compared with
    `status.atProvider.lastProvisioningParameters` (the parameters of the
    last request) and, for CloudFormation stacks, with the stack
    parameters (`DescribeStacks` on the `CloudformationStackARN` output).
    Values are compared without surrounding spaces, as CloudFormation trims
    them; `NoEcho` parameters are skipped.
  - `tags`: every spec tag must be in the tags of the last provisioning
    request (`DescribeRecord` of `lastProvisioningRecordID`), except tags
    matching `tagsIgnore` (an exact key or a prefix with a trailing `*`).
    Tags only in AWS aren't compared, so removing a tag from the spec
    doesn't trigger an update.
  - While the status is `UNDER_CHANGE` or `PLAN_IN_PROGRESS`, AWS rejects
    updates, so the resource is up to date.
  - With status `ERROR` or `TAINTED`, the spec is compared with the last
    request (`DescribeRecord` of `lastProvisioningRecordID`) instead of what
    runs, so that a failed request isn't repeated until the spec changes.
- **Update**: `UpdateProvisionedProduct` with the spec, without tags
  matching `tagsIgnore`, and a new idempotency token. If all tags are
  ignored, no tags are sent, which leaves the tags in AWS unchanged. On
  success the parameters are recorded in
  `status.atProvider.lastProvisioningParameters`.
  - AWS resets parameters that an update omits to their defaults, so
    parameters of the CloudFormation stack that the spec doesn't set are
    sent with `UsePreviousValue`: unset parameters aren't managed, and
    removing one from the spec keeps its value (set the default explicitly
    to reset it). On a version change, only parameters the new version has
    are kept (`DescribeProvisioningParameters`). That operation, unlike
    `UpdateProvisionedProduct`, needs a launch path: `pathID`/`pathName`
    of the spec, else the path of the last provisioning request if it was
    for the same product, else the only launch path of the product
    (`ListLaunchPaths`). With several paths, set `pathID` or `pathName`.
- **Delete**: `TerminateProvisionedProduct`; skipped while the status is
  `UNDER_CHANGE`.
- **Status**: the provisioned product detail (`id`, `arn`, `status`,
  `statusMessage`, record IDs, ...), the current `productID` and
  `provisioningArtifactID`, `outputs` and `lastProvisioningParameters`.
  If Observe fails after `DescribeProvisionedProduct` (e.g. the product
  can't be described), the IDs are still set and the previous outputs and
  parameters are kept.
- **Conditions**: Available with status `AVAILABLE`; while `UNDER_CHANGE`,
  Creating, Deleting or Unavailable by the type of the last record
  (`DescribeRecord`); Unavailable with the status message otherwise.

| Hook | Why |
|------|-----|
| `configure` (custom connector) | CloudFormation client besides the Service Catalog one |
| `preObserve` | name from the external name; keeps `lastProvisioningParameters` and `outputs`, which Observe replaces |
| `isUpToDate` | restores the fields of the hooks in the status, then names, parameters, tags and the status-dependent comparison above |
| `postObserve` | outputs, current IDs, `lastProvisioningParameters`, conditions |
| `preCreate`, `preUpdate`, `preDelete` | name and idempotency tokens; mutually exclusive fields on create; `tagsIgnore` and `UsePreviousValue` on update; no terminate while changing |
| `postUpdate` | records the parameters of the request |

### AWS API calls

Service Catalog API calls aren't free, read calls included (see
[AWS Service Catalog pricing](https://aws.amazon.com/servicecatalog/pricing/));
CloudFormation `DescribeStacks` is free. Responses that rarely or never
change are cached in memory, shared by all provisioned products with the
same provider config, region and accept language.

The calls of a reconcile, by step; Service Catalog calls unless noted:

| Step | Call | Made when | Cached |
|------|------|-----------|--------|
| Observe | `DescribeProvisionedProduct` | every reconcile; not found leads to Create | no: detects drift |
| Observe | `DescribeRecord` of `lastProvisioningRecordID` | `tags` are set, or the status is `ERROR`/`TAINTED` (compared with the last request) | completed records (`SUCCEEDED`, `FAILED`), 24 hours |
| Observe | `DescribeProduct` | `productName` or `provisioningArtifactName` is set | 15 minutes, so that with a 10-minute poll interval every other poll reuses it; described again if a name isn't in the cached result or resolves to an ID other than the current one, so once per poll while such a change is pending (e.g. an update AWS rejects) |
| Observe | `GetProvisionedProductOutputs` | the provisioned product was provisioned successfully once, and isn't being deleted | per last successful provisioning record, 24 hours |
| Observe | CloudFormation `DescribeStacks` (free) | status `AVAILABLE`, the parameters equal those of the last request, and there is a `CloudformationStackARN` output | no: detects drift; reused by Update |
| Observe | `DescribeRecord` of `lastRecordID` | status `UNDER_CHANGE` (Creating or Deleting condition) | no: records in progress aren't cached |
| Create | `ProvisionProduct` | the provisioned product doesn't exist | |
| Update | `DescribeProvisioningParameters` | the version changes and the stack has parameters the spec doesn't set | no |
| Update | `ListLaunchPaths` | as above, without `pathID`/`pathName`, and the last provisioning request was for another product | no |
| Update | `UpdateProvisionedProduct` | the provisioned product isn't up to date | |
| Delete | `TerminateProvisionedProduct` | the resource is deleted and the status isn't `UNDER_CHANGE` | |

While the status is `UNDER_CHANGE` or `PLAN_IN_PROGRESS`, the resource is
up to date and the drift calls (`DescribeProduct`, `DescribeStacks`, the
tag check) are skipped.

The TTLs mean different things. A product can change under the same name;
most changes (a new, recreated or removed version) are noticed right away,
as a cached product is described again when it doesn't agree with what
runs, but a product replaced by one of the same name only after the TTL.
Records and outputs are keyed by record IDs, which `DescribeProvisionedProduct`
returns on every poll; a new create or update has a new record ID and so a
new key. Their TTL only removes entries that are no longer used.

So an available provisioned product costs one Service Catalog call
(`DescribeProvisionedProduct`) and one free `DescribeStacks` per poll, plus
a `DescribeProduct` whenever the cached product expires if the spec uses
names: with a 10-minute poll interval, about 1.5 Service Catalog calls per
poll with names and 1 without. The caches are lost when the provider
restarts.

## Limitations

- A product replaced by one with the same name is noticed up to 15 minutes
  later (product cache).
- A provisioning artifact name must be listed by `DescribeProduct`.
- Tags:
  - Changing tags requires a `RESOURCE_UPDATE` constraint with
    `TagUpdatesOnProvisionedProduct: ALLOWED`; otherwise AWS rejects the
    update with `Tag updates not permitted`. The resource is then
    `Synced=False` and retries until the spec changes or the tag is in
    `tagsIgnore`.
  - Tags are sent with every update, also when only parameters or the
    version change. Without the constraint, an update with `tags: []` is
    accepted, but removes the user tags from the CloudFormation stack and
    its resources while Service Catalog still lists them. Don't set
    `tags: []`; omit `tags` to leave them unchanged. Whether a shorter list
    behaves the same (e.g. with `tagsIgnore` matching only some tags) isn't
    known yet.
  - Drift is compared with Service Catalog's tags of the last record, which
    can differ from the stack's tags (see above).
  - Tags in `tagsIgnore` are still sent on create.
- `pathID`/`pathName`, `notificationARNs` and `provisioningPreferences`
  aren't compared: AWS doesn't return them.
- Parameters of other provisioned product types (stack sets, Terraform) are
  only compared with the last request.
- The reconciler doesn't keep status changes of Create, so the parameters
  of the create request are recorded at the first observation. Parameter
  changes made before it aren't detected while the status is `ERROR` or
  `TAINTED`.

## Examples

[`examples/servicecatalog/provisionedproduct.yaml`](../../../../examples/servicecatalog/provisionedproduct.yaml).

## History

| Date | PR | Change |
|------|--------|--------|
| 2026-12-17 | | Added: generated from scratch, with hand-written drift detection against the CloudFormation stack, `UsePreviousValue` for unset parameters, resolution of product and version names, and caching of Service Catalog reads |
