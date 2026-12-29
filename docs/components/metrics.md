# AWS API call metrics

## What it is

Prometheus metrics of the AWS API requests the provider makes, exported
with the controller-runtime metrics of the provider (`:8080/metrics`). They
complement the metrics of crossplane-runtime
(`crossplane_managed_resource_*`, which describe resources, not AWS calls;
[below](#metrics-of-crossplane-runtime)).

## Why

Some AWS APIs are billed per request, read calls included (e.g. Service
Catalog), and all are rate limited. A reconcile loop that calls AWS more
often than expected, or repeats an update, costs money and can throttle
other clients of the account. The metrics show how many requests the
provider makes, for which operation, with which result, and optionally for
which managed resource.

## Metrics

| Metric | Labels | Enabled |
|--------|--------|---------|
| `provider_aws_api_calls_total` | `service`, `operation`, `result` | always |
| `provider_aws_managed_resource_api_calls_total` | `group`, `kind`, `mr_namespace`, `mr_name`, `service`, `operation` | for the kinds in `--managed-resource-metrics` |
| `provider_aws_managed_resource_reconciles_total` | `group`, `kind`, `mr_namespace`, `mr_name` | for the kinds in `--managed-resource-metrics` |
| `provider_aws_servicecatalog_cache_lookups_total` | `cache`, `result` | if `ProvisionedProduct.servicecatalog` (or `*`) is in `--managed-resource-metrics` |

- `mr_namespace` and `mr_name` are the namespace and name of the managed
  resource. They aren't called `namespace` and `name`, because a
  Kubernetes scrape (e.g. a `PodMonitor`) adds a `namespace` label with
  the namespace of the provider pod and, without `honorLabels`, renames a
  `namespace` label of the metric to `exported_namespace`.
- `service` is the AWS service called, as the name of its SDK package
  (`servicecatalog`, `cloudformation`, `rds`, `sts`); a kind can call
  several services. `operation` is the AWS operation (`DescribeStacks`).
- `result` is `success`, the AWS error code (`ThrottlingException`,
  `ValidationException`), or `error` for errors without one (e.g. network
  errors).
- Every attempt counts, retries of the SDK included, as AWS bills and
  throttles attempts.
- A reconcile counts when the controller connects to AWS, so
  `provider_aws_managed_resource_api_calls_total / provider_aws_managed_resource_reconciles_total`
  is the number of requests per reconcile.
- `provider_aws_servicecatalog_cache_lookups_total` counts the lookups of
  the ProvisionedProduct caches of Service Catalog responses: `cache` is
  `product`, `record`, `outputs` or `tag_updates`, `result` is `hit` or
  `miss`. A miss is followed by a request; a hit saves one. It is counted
  in the controller, as a hit sends no request the middleware could see.

### Enabling the managed resource metrics

Every managed resource adds a series per operation it calls, so they are
off by default. `--managed-resource-metrics` (environment variable
`MANAGED_RESOURCE_METRICS`) lists the kinds as `<Kind>.<service>`, the
service being the API group without `.aws2.crossplane.io`, or `*` for all:

```yaml
apiVersion: pkg.crossplane.io/v1beta1
kind: DeploymentRuntimeConfig
metadata:
  name: provider-aws-v2
spec:
  deploymentTemplate:
    spec:
      selector: {}
      template:
        spec:
          containers:
            - name: package-runtime
              env:
                - name: MANAGED_RESOURCE_METRICS
                  value: ProvisionedProduct.servicecatalog,DBInstance.rds
```

The series of a resource are removed when it hasn't been reconciled for
three poll intervals, at least 30 minutes, i.e. after it was deleted.
If it is reconciled again later, e.g. after a long pause, its counters
start from zero, which `rate()` and `increase()` handle.

### Example queries

```promql
# Requests per reconcile, per resource
sum by (mr_namespace, mr_name) (rate(provider_aws_managed_resource_api_calls_total{kind="ProvisionedProduct", service="servicecatalog"}[1h]))
  / sum by (mr_namespace, mr_name) (rate(provider_aws_managed_resource_reconciles_total{kind="ProvisionedProduct"}[1h]))

# Updates per resource in the last hour (a loop repeats them)
sum by (mr_namespace, mr_name) (increase(provider_aws_managed_resource_api_calls_total{operation="UpdateProvisionedProduct"}[1h]))

# Share of ProvisionedProduct cache lookups answered from the cache
sum by (cache) (rate(provider_aws_servicecatalog_cache_lookups_total{result="hit"}[1h]))
  / sum by (cache) (rate(provider_aws_servicecatalog_cache_lookups_total[1h]))

# Throttled requests by operation
sum by (service, operation) (rate(provider_aws_api_calls_total{result="ThrottlingException"}[5m]))
```

## Metrics of crossplane-runtime

The managed reconciler of crossplane-runtime adds metrics per kind (label
`gvk`), always on:

| Metric | Type | Meaning |
|--------|------|---------|
| `crossplane_managed_resource_exists` | gauge | number of managed resources of the kind |
| `crossplane_managed_resource_ready` | gauge | number with `Ready=True` |
| `crossplane_managed_resource_synced` | gauge | number with `Synced=True` |
| `crossplane_managed_resource_first_time_to_reconcile_seconds` | histogram | time from creation until the controller first saw the resource |
| `crossplane_managed_resource_first_time_to_readiness_seconds` | histogram | time from creation until the resource was first ready |
| `crossplane_managed_resource_deletion_seconds` | histogram | time a deletion took |
| `crossplane_managed_resource_drift_seconds` | histogram | time since the previous successful reconcile when drift was found |

The three gauges are recomputed every `--poll-state-metric` (default 5s)
by each activated kind's controller, from the informer cache: no requests
to the API server or to AWS. Values below the Prometheus scrape interval
don't make them more current. The flag must be positive; the gauges can't
be switched off.

Resources out of sync per kind, e.g. next to the AWS requests of that
kind:

```promql
crossplane_managed_resource_exists - crossplane_managed_resource_synced
```

## How it works

`awsclient.NewConfig` and `awsclient.GetConfig` (`internal/clients/aws`)
add middlewares to the `aws.Config` that every connector builds per
reconcile, so all kinds are covered without code in the controllers:

- The base configs of `NewConfig` (`config.LoadDefaultConfig` for the
  `Secret` source and the SDK default chain) are loaded with the middleware
  of `provider_aws_api_calls_total`. The SDK applies it before it resolves
  credentials, so the STS requests that get credentials are counted too:
  the default chain's for `IRSA`, and those of the `WebIdentity` and
  `assumeRole` providers, which are built from these configs. `PodIdentity`
  gets credentials from the EKS Pod Identity agent, which isn't an AWS API
  request.
- `GetConfig` adds, for an enabled kind, a middleware with the identity of
  the managed resource, and counts the reconcile.

The middlewares are added at the end of the finalize step of the SDK
stack, after its retry middleware, so they run once per attempt.
[ADR 0017](../adr/0017-aws-api-call-metrics.md) records the decision.

## Pitfalls

- `aws.Config.Copy` is shallow: configs can share the array of their
  `APIOptions`. Append to a copy (`appendAPIOption`), never to
  `cfg.APIOptions` directly, or concurrent reconciles overwrite each
  other's middlewares.
- Add the middleware of `provider_aws_api_calls_total` only when a base
  config is loaded (`withRecordRequests`). Configs derived from it already
  have it; adding it again counts every request twice.
- STS requests for credentials are counted in `provider_aws_api_calls_total`
  only, not per managed resource: the credential providers are built before
  `GetConfig` adds the resource's middleware, and their credentials are
  shared by all resources of a provider config.
