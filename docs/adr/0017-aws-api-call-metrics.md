# 0017. Count AWS API requests in an SDK middleware

- Status: Accepted
- Date: 2026-12-23

## Context

Some AWS APIs are billed per request, read calls included (e.g. Service
Catalog), and all are rate limited. Without metrics, a reconcile loop that
calls AWS more often than expected (a cache that doesn't work, an update
repeated on every poll) is only noticed on the bill or by throttling.

provider-aws counts requests per service and operation in an SDK
middleware, without the managed resource. Counting per resource by hand,
next to each call in a controller, needs code in every controller, misses
calls nobody counts, and tends to label the reconcile phase (observe,
update) instead of the AWS operation, which hides which operation causes
the cost.

## Decision

Every AWS request is counted in an SDK middleware that `internal/clients/aws`
adds to the `aws.Config` each connector builds per reconcile, after the
retry middleware, so every attempt counts:

- `provider_aws_api_calls_total{service, operation, result}`, always on.
- `provider_aws_managed_resource_api_calls_total{group, kind, mr_namespace,
  mr_name, service, operation}` and
  `provider_aws_managed_resource_reconciles_total{group, kind, mr_namespace,
  mr_name}`, only for the kinds listed in `--managed-resource-metrics`
  (`<Kind>.<service>` or `*`), off by default.

The managed resource is in `mr_namespace` and `mr_name`: a `namespace`
label would collide with the `namespace` target label that a Kubernetes
scrape adds for the provider pod.

The series of a managed resource are removed when it hasn't been reconciled
for three poll intervals (at least 30 minutes).

## Consequences

- All kinds are covered without code in the controllers, including calls
  added later and calls to other services (e.g. CloudFormation for
  ProvisionedProduct).
- The cardinality of the per-resource metrics is chosen by the operator,
  per kind.
- Counters of a resource that isn't reconciled for a long time restart
  from zero; queries use `rate()` or `increase()`.
- Clients that don't use the config of `GetConfig` aren't counted per
  resource.
