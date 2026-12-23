# Code generator (`codegen/cmd/generate`)

## What it is

Our generator: it loads a service with the
[ACK code-generator](ack-code-generator.md) and renders **our own templates**
(`codegen/templates`) for crossplane-runtime v2, namespaced managed
resources and AWS SDK v2. It lives in the separate Go module `codegen/`, so
its dependencies (ACK, the SDK v1 model loader) never reach the provider.

## Why

ACK's templates target the ACK runtime. Crossplane needs different types
(`spec.forProvider`, `status.atProvider`, `ManagedResourceSpec`), a
different controller (`managed.ExternalClient`) and extension points for
hand-written code. Owning the templates keeps that under our control while
ACK does the model work ([ADR 0003](../adr/0003-ack-code-generator-as-a-library.md)).

## Inputs and outputs

```mermaid
flowchart LR
    gc["apis/&lt;svc&gt;/generator-config.yaml"] --> g["cmd/generate"]
    cy["apis/&lt;svc&gt;/codegen.yaml"] --> g
    m["AWS API model<br/>(tag of go.mod version)"] --> g
    t["codegen/templates"] --> g
    g --> a["apis/&lt;svc&gt;/v1alpha1/<br/>zz_&lt;kind&gt;.go, zz_types.go, zz_enums.go,<br/>zz_doc.go, zz_groupversion_info.go"]
    g --> c["apis/&lt;svc&gt;/v1alpha1/custom_types.go<br/>(only if missing)"]
    g --> k["internal/controller/&lt;svc&gt;/&lt;kind&gt;/<br/>zz_controller.go, zz_conversions.go"]
    g --> s["internal/controller/&lt;svc&gt;/zz_setup.go"]
    g --> f["internal/clients/&lt;svc&gt;/fake/zz_fake.go<br/>(unless fake: false)"]
    g --> r["apis/zz_services.go<br/>internal/controller/zz_services.go"]
```

| Template | Output |
|----------|--------|
| `apis/crd.go.tpl` | `zz_<kind>.go`: `<Kind>Parameters` (embeds `Custom<Kind>Parameters`), `<Kind>Observation`, spec/status, kubebuilder markers |
| `apis/types.go.tpl`, `enums.go.tpl` | shared structs and enums of the service |
| `apis/doc.go.tpl`, `groupversion_info.go.tpl` | package doc, `<svc>.aws2.crossplane.io` group registration |
| `controller/controller.go.tpl` | `Setup`/`SetupGated`, `Client` interface, connector, `external` with hooks |
| `controller/conversions.go.tpl` | `Generate<Op>Input`, `Generate<Kind>`, `DiffUpdatableParameters`, `IsNotFound` |
| `controller/setup.go.tpl` | `SetupGated` of the service |
| `fake/fake.go.tpl` | `MockClient` for tests: implements the `Client` interfaces of all kinds of the service |

`apis/<svc>/codegen.yaml` holds what ACK's config can't express:

```yaml
clientOperations:          # extra SDK operations in the Client interface
  DBCluster:
    - RestoreDBClusterFromSnapshot
    - ListTagsForResource
fake: false                # don't generate internal/clients/<svc>/fake/zz_fake.go
```

The generated fake has a `Mock<Op>` function field per operation of the
`Client` interfaces (unset: empty output) and records every input in
`Calls[<operation>]`. rds and docdb set `fake: false`: their fakes were
ported from provider-aws in another style, which the imported tests use;
kms sets it as its tests check the order of the calls (`Ops`).
Mocks of other services' clients (servicecatalog `MockCloudFormationClient`)
are hand-written next to the generated file.

## The generated controller

A worked example of one kind, hook by hook:
[Anatomy of a kind](../anatomy-of-a-kind.md).

```mermaid
classDiagram
    class connector {
        Connect(ctx, cr) ExternalClient
    }
    class external {
        client Client
        kube client.Client
        Observe() Create() Update() Delete()
        preObserve postObserve lateInitialize isUpToDate filterList
        preCreate postCreate preUpdate postUpdate preDelete postDelete
    }
    class Client {
        <<interface>>
        Describe… Create… Modify… Delete…
        clientOperations…
    }
    connector --> external : newExternal(kube, svcsdk.NewFromConfig(cfg), opts)
    external --> Client
```

Each verb builds the SDK input with a generated `Generate<Op>Input`, calls
the hooks around the SDK call and maps the output back:

```mermaid
sequenceDiagram
    participant R as managed reconciler
    participant E as external (zz_controller.go)
    participant H as hooks (setup.go)
    participant A as AWS
    R->>E: Observe(cr)
    E->>H: preObserve(input)
    E->>A: Describe…
    E->>H: filterList(resp)  [ReadMany only]
    E->>H: lateInitialize(spec, resp)
    E->>E: Generate<Kind>(resp) → status.atProvider
    E->>H: isUpToDate(cr, resp) → upToDate, diff
    E->>H: postObserve(obs)
    E-->>R: ExternalObservation
```

Create, Update and Delete follow the same pattern
(`pre<Verb>` → SDK call → `post<Verb>`). `preDelete` can return `true` to
skip the delete call (e.g. already deleting). Like Observe, Create copies
only `status.atProvider` from the response, never the spec: the spec stays
what the user wrote.

**Status set in Create is not saved.** After a successful `Create`, the
managed reconciler saves the critical annotations with a full object update,
which replaces the in-memory object, status included, with the server's
copy. Anything set in `Create`/`postCreate` is lost; set it in `postObserve`
of the next reconcile instead (servicecatalog `ProvisionedProduct` records
`lastProvisioningParameters` there). Status set in `Update`/`postUpdate` is
saved.

### Hook defaults

| Hook | Default |
|------|---------|
| `preObserve`, `postObserve`, `filterList`, `lateInitialize` | no-op |
| `isUpToDate` | `isUpToDateUpdatable`, or always up to date if the kind has no update or read operation |
| `preCreate`/`postCreate`, `preUpdate`/`postUpdate`, `preDelete`/`postDelete` | no-op |

**Kinds whose create operation also updates** (cloudwatchlogs
`ResourcePolicy`: `PutResourcePolicy` with `operation_type: [Create, Update]`)
get one `Generate<Op>Input` and one `Client` method; `preCreate` and
`preUpdate` both run on that input.

**Kinds without an update operation** (e.g. ec2 `SecurityGroup`: AWS has
no "modify security group"): `Update` calls a single `update` hook (default:
do nothing) instead of `preUpdate` → SDK call → `postUpdate`, and
`isUpToDate` defaults to always up to date, since nothing could be
updated. Set both if something can change, e.g. tags via `CreateTags`.

The generated controller does **not** set the `Available` condition: that
needs knowledge of the resource's states and belongs in `postObserve`.

### Customizing: `configure` and `wrapExternal`

Hand-written code in `setup.go` sets two package variables in `init()`:

```go
func init() {
	// Hooks of the external client and extra reconciler options.
	configure = func(mgr ctrl.Manager, o controller.Options) ([]option, []managed.ReconcilerOption, error) {
		return []option{func(e *external) {
				e.postObserve = postObserve
				e.isUpToDate = isUpToDate
			}}, nil, nil // or reconciler options, e.g. a custom connector
	}
	// Optional: wrap the client to override a verb, e.g. Create for restores.
	wrapExternal = func(e *external) managed.TypedExternalClient[*svcapitypes.DBCluster] {
		return &customExternal{external: e}
	}
}
```

`configure` runs once in `Setup`, before any `Connect`; it is the only
hook that receives the manager. Code that needs the manager inside a
wrapped client (e.g. an event recorder) can set `wrapExternal` from
`configure` (ec2 `SecurityGroup`, `adoptingWrapper`).

Reconciler options from `configure` are appended after the defaults, so
they can override them (e.g. a custom connector). Logger, poll interval,
recorder, management policies, change logs and metrics are already wired by
the generated `Setup`.

If a hook you need doesn't exist, change `controller.go.tpl` and regenerate;
never edit `zz_` files.

### Drift detection: `DiffUpdatableParameters`

`zz_conversions.go` contains, for kinds with an update and a read operation:

```go
func DiffUpdatableParameters(desired, observed *svcapitypes.DBClusterParameters) []string
```

It returns the JSON names of fields that differ. A field is compared if

1. the **update** operation's input has it, and
2. the **read** operation's output has it (so `Generate<Kind>` fills it), and
3. it isn't excluded by `compare.is_ignored` or `resources.<Kind>.compare.ignore`.

The read output is the resource shape, found like ACK's `SetResource`: the
list element for ReadMany (`DescribeDBClustersOutput.DBClusters[]`), and for
ReadOne the only member when it is a structure
(`DescribeDomainOutput.DomainStatus`).

The field list is computed at generation time
(`codegen/internal/generator/compare.go`). Comparison uses
`internal/utils/compare.IsSubset`: unset desired fields are unmanaged,
slices are order-insensitive, structs compare only set fields.

Not covered, by design, so hand-written `isUpToDate` hooks add them:

- fields named or shaped differently in the read output
  (`vpcSecurityGroupIDs` ↔ `VpcSecurityGroups[].VpcSecurityGroupId`);
- fields that aren't returned (passwords) and tags (separate API);
- semantics such as "no downgrades" or "key ID equals key ARN"
  (`compare.KMSKeyIDEqual`).

A hand-written hook builds on the generated diff:

```go
diff := compare.Without(DiffUpdatableParameters(p, &GenerateDBCluster(resp).Spec.ForProvider), "engineVersion")
if !isEngineVersionUpToDate(p, cluster) {
	diff = append(diff, "engineVersion")
}
return len(diff) == 0, compare.Message(diff), nil
```

See [ADR 0007](../adr/0007-generated-drift-detection.md).

## Generation order

```mermaid
flowchart LR
    a["make services SERVICES=…<br/>(codegen: types, controllers)"] --> b["make generate<br/>(controller-gen, angryjet, CRDs)"] --> c["go build / go test"]
```

Hand-written code that needs generated methods (e.g.
`var _ resource.Managed = (*DBCluster)(nil)`) compiles only after
`make generate`.

## Warnings

`make services` prints warnings for generator configs that compile but
generate code that silently does nothing (`Warnings` in
`codegen/internal/generator/warnings.go`):

| Warning | Cause | Fix |
|---------|-------|-----|
| `Generate<Kind> sets no field from <Op>` | ACK finds no resource shape in the read output, e.g. a ReadOne output with several members; observe fills neither status nor the fields `DiffUpdatableParameters` compares | ignore the other output members in `ignore.field_paths` |
| `fields.<F> is never set from <Op>.<path>` | ACK fills a field from the output member of the same name, so a key that differs from the AWS member name (`ID` for `Id`) creates the field but never sets it | use the member name as key, or `renames.operations.<Op>.output_fields` |

They don't fail the run. `TestNoWarnings` generates every service of the
repository and fails on any warning, so `make test` catches them.

## Commands

```sh
make services SERVICES="rds docdb"   # regenerate services
make generate                        # deepcopy, managed methods, resolvers, CRDs
make codegen.test                    # generator and importer tests
cd codegen && go run ./cmd/generate --list-kinds --service ec2   # kinds (not ignored) and their model names
cd codegen && go run ./cmd/generate --registries-only --output ..   # after removing a service
```

## Pitfalls

- `custom_types.go` is only created if missing; after that it's yours.
- A field in `Custom<Kind>Parameters` with the same name as a generated
  field is shadowed by the generated one (Go and JSON pick the shallower
  field), so the custom field is dead. Happens when a newer model adds a
  field that provider-aws had added by hand (docdb
  `DBInstance.CACertificateIdentifier`); remove the custom one.
- Adding a `clientOperations` entry changes the `Client` interface; the
  generated fake follows, but the hand-written fakes of rds, docdb and kms
  (`fake: false`) need the new operation by hand.
- `ignore.resource_names` takes AWS model names (`Vpc`, `DhcpOptions`), not
  the kind names the generator derives (`VPC`, `DHCPOptions`). `--list-kinds`
  prints both for the kinds the config does not ignore.
- Generated fields can't carry `+crossplane:generate:reference` markers.
  For a reference, ignore the field in the generator config and add it,
  with `Ref`/`Selector`, to `Custom<Kind>Parameters` (ec2 rule kinds), or
  write `ResolveReferences` by hand.
- Generated controllers set the external name only for kinds whose name is
  an input field. If AWS assigns the ID (`sg-…`), set it in `postCreate`
  with `meta.SetExternalName` and disable the default initializer
  (`managed.WithInitializers()`), which would use `metadata.name`.
- Generated conversions send JSON policy strings as they are. If the AWS
  model validates the field with `pattern: ".*"` (opensearch
  `PolicyDocument`), AWS rejects multi-line policies, as users write them
  in YAML; compact them in `preCreate`/`preUpdate` with
  `compare.CompactPolicy` (opensearch `Domain`).
