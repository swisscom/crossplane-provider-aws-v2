# servicecatalog/ProvisionedProduct

Manages an AWS Service Catalog provisioned product
(`ProvisionedProduct.servicecatalog.aws2.crossplane.io`).

## Origin

Generated from scratch on 2026-12-17 (`apis/servicecatalog/generator-config.yaml`,
`apis/servicecatalog/codegen.yaml`).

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
    is replaced by one with the same name is followed. A name that doesn't exist is an
    error. (`DescribeProvisioningArtifact` would be enough for the artifact,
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
    are kept (`DescribeProvisioningParameters`).
- **Delete**: `TerminateProvisionedProduct`; skipped while the status is
  `UNDER_CHANGE`.
- **Status**: the provisioned product detail (`id`, `arn`, `status`,
  `statusMessage`, record IDs, ...), the current `productID` and
  `provisioningArtifactID`, `outputs` and `lastProvisioningParameters`.
- **Conditions**: Available with status `AVAILABLE`; while `UNDER_CHANGE`,
  Creating, Deleting or Unavailable by the type of the last record
  (`DescribeRecord`); Unavailable with the status message otherwise.

| Hook | Why |
|------|-----|
| `configure` (custom connector) | CloudFormation client besides the Service Catalog one |
| `preObserve` | name from the external name; keeps `lastProvisioningParameters`, which Observe would replace |
| `isUpToDate` | names, parameters, tags and the status-dependent comparison above |
| `postObserve` | outputs, current IDs, `lastProvisioningParameters`, conditions |
| `preCreate`, `preUpdate`, `preDelete` | name and idempotency tokens; mutually exclusive fields on create; `tagsIgnore` and `UsePreviousValue` on update; no terminate while changing |
| `postUpdate` | records the parameters of the request |

### AWS API calls

Service Catalog charges per API call ($0.0007 after 1,000 free calls per
account and month, read calls included); CloudFormation `DescribeStacks` is
free. Responses that rarely or never change are cached in memory, shared by
all provisioned products with the same provider config, region and accept
language:

| Call | Cached |
|------|--------|
| `DescribeProduct` (names in the spec) | 15 minutes, so that with a 10-minute poll interval every other poll reuses it |
| `DescribeRecord` | completed records (`SUCCEEDED`, `FAILED`), 1 hour |
| `GetProvisionedProductOutputs` | per last successful provisioning record, 1 hour |
| `DescribeProvisionedProduct`, `DescribeStacks` | not cached: they detect drift |

So an available provisioned product costs about one Service Catalog call
per poll. The caches are lost when the provider restarts.

## Limitations

- A product replaced by one with the same name is noticed up to 15 minutes
  later (product cache).

- A provisioning artifact name must be listed by `DescribeProduct`.
- Changing tags requires a `RESOURCE_UPDATE` constraint with
  `TagUpdatesOnProvisionedProduct: ALLOWED`; otherwise AWS rejects the
  update. Tags in `tagsIgnore` are still sent on create.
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
| 2026-12-17 | | Generated from scratch |
