# AGENTS.md

Instructions for AI coding agents (and humans) working in this repository.
Keep this file short and current — see "Keeping instructions current" below.

## What this is

`provider-aws-v2` ("provider-aws-v2-native") is a native Crossplane v2 AWS
provider: crossplane-runtime v2, **namespaced-only** managed resources, API
group `*.aws2.crossplane.io`, AWS SDK Go v2, code generated with the
aws-controllers-k8s (ACK) code-generator. Kinds are generated from AWS API
models and, where needed, imported from
[crossplane-contrib/provider-aws](https://github.com/crossplane-contrib/provider-aws)
with `codegen/cmd/import`.

Kinds live in `internal/controller/<svc>/<kind>/`. A kind is imported if it
is listed in `apis/<svc>/import.yaml` (with its source commit), otherwise it
is generated from scratch; the `Origin` section of its README says the same.

**Before changing a kind, read its `internal/controller/<svc>/<kind>/README.md`**
(origin, behavior, limitations, history).

## Layout

| Path | Content |
|------|---------|
| `apis/<svc>/generator-config.yaml` | ACK generator config of a service (hand-written) |
| `apis/<svc>/codegen.yaml` | Extra SDK operations per kind for the generated `Client` interface |
| `apis/<svc>/import.yaml` | Kinds imported from provider-aws and their source revisions (managed by the importer) |
| `apis/<svc>/v1alpha1/zz_*.go` | Generated API types — never edit |
| `apis/<svc>/v1alpha1/*.go` | Hand-written custom types, extra methods |
| `internal/controller/<svc>/<kind>/zz_*.go` | Generated controller — never edit |
| `internal/controller/<svc>/<kind>/setup.go` | Hand-written hooks, wired via `configure`/`wrapExternal` in `init()` |
| `internal/controller/<svc>/<kind>/README.md` | Kind documentation: origin, behavior, limitations, history |
| `internal/clients/aws` | ProviderConfig → `aws.Config`, usage tracker, AWS API call metrics, error helpers, connection secret keys |
| `internal/clients/<svc>`, `internal/utils/*` | Hand-written helpers (mostly imported) |
| `internal/clients/<svc>/fake/zz_fake.go` | Generated fake SDK client for tests (`fake: false` in `codegen.yaml` for rds, docdb, kms) |
| `codegen/` | Separate Go module: generator (`cmd/generate`), importer (`cmd/import`), templates |
| `package/crds` | Generated CRDs |
| `build/` | Crossplane build submodule (`make submodules`) — don't edit |
| `docs/` | `architecture.md` (overview, start here), `anatomy-of-a-kind.md` (one kind through its code), `components/` (one page per component), `adr/` (decisions), `development.md` (workflow, definition of done), `porting-notes.md` |
| `CHANGELOG.md` | User-visible changes (Keep a Changelog, "Unreleased") |

## Commands

```sh
make services SERVICES="rds"   # generate types + controllers from generator-config.yaml
make generate                  # deepcopy, managed methods, reference resolvers, CRDs
go build ./... && go vet ./... && go test ./...   # root module
make lint                      # golangci-lint (.golangci.yml) on both modules, as in CI
make test                      # unit tests of both modules (codegen: make codegen.test)
```

Order matters: `make services` → `make generate` → build. Hand-written code
that references generated methods (e.g. `var _ Iface = (*Kind)(nil)`) only
compiles after `make generate`.

## Conventions

- Managed resources are namespaced. Secret refs are `xpv2.LocalSecretKeySelector`
  / `LocalSecretReference` (no namespace field): always resolve them in
  `mg.GetNamespace()`. Never read secrets from other namespaces.
- References use `xpv2.NamespacedReference`/`NamespacedSelector` and the
  `+crossplane:generate:reference` markers; angryjet generates the resolvers.
  Don't hand-write `ResolveReferences` unless the marker can't express it.
- Customize controllers only through the hooks in `zz_controller.go`
  (`configure`, `wrapExternal`, `pre*/post*`, `isUpToDate`, `lateInitialize`).
  `isUpToDate` defaults to the generated `DiffUpdatableParameters`
  (`internal/utils/compare`); hand-written ones should build on it.
  If a hook is missing, change the template in `codegen/templates`, regenerate,
  don't edit `zz_` files.
- Validate spec values of managed resources in hooks (`preCreate`,
  `isUpToDate`), not with CEL (`x-kubernetes-validations`): CEL can't see
  AWS state or values filled in by references
  ([ADR 0009](docs/adr/0009-ec2-security-group-model.md)). Provider configs
  have neither and use CEL for required options (ADR 0011).
- Need another SDK operation in the controller? Add it to
  `apis/<svc>/codegen.yaml` and run `make services`.
- API types keep ACK's `*int64`/`[]*string`; the SDK v2 uses `*int32`/`[]string`.
  Convert with `internal/utils/pointer` (`Int32`, `Int64`) and
  `aws.ToStringSlice`/`aws.StringSlice`.
- Errors: wrap with `crossplane-runtime/v2/pkg/errors`; AWS errors with
  `awsclient.Wrap`.
- Tags: apply exactly the spec tags (never `resource.GetExternalTags`);
  skip `aws:` keys with `awsclient.IsAWSTag` (ADR 0012). Exception:
  servicecatalog/ProvisionedProduct adds a tag-set tag (ADR 0016).
- Files start with the Apache 2.0 license header (see `codegen/templates/boilerplate.go.tpl`).
- Commit subjects are scoped: `docdb/dbcluster: …`, `codegen: …`, `importer: …`,
  `docs: …`; sign off with `git commit -s`.
- No AI attribution in commits: no `Co-authored-by` (or similar) trailer
  for agents, even if your tool adds one by default
  ([Crossplane AI policy](https://github.com/crossplane/crossplane/blob/main/AI_POLICY.md)).
- Commit messages, docs and comments are for readers who only see the
  repository: say what changed and why. No references to the chat or
  conversation, review requests, internal tickets, repositories or teams;
  no rejected alternatives or "not included" notes unless users would
  expect it otherwise.
- Changes reach `main` through pull requests, not direct pushes, merged
  with a merge commit, never squashed: fold fixups into the commit they
  belong to before the merge
  ([ADR 0015](docs/adr/0015-merge-commits-keep-history.md)). Fixes for a
  released version are backported to `release-X.Y`; releases are tags
  ([docs/development.md#releasing](docs/development.md#releasing)).
- Definition of done: `docs/development.md#definition-of-done`.

## Don'ts

- Don't edit `zz_*` files, `package/crds`, or `build/`.
- Don't commit `*_importtodo.go` files — they are importer output that still
  needs porting (build tag `importtodo`, excluded from the build).
- Don't add cluster-scoped managed resources or the `publishConnectionDetailsTo`
  / external secret store API — both are gone in Crossplane v2.

## Skills

Task workflows live in `.agents/skills/` (Agent Skills format):

- `import-kind` — import a kind from provider-aws and port it.
- `add-service` — generate a new service/kind from scratch.

## Keeping instructions current

These files are part of the code. When your change makes any of them wrong or
incomplete, update them **in the same change** — don't leave it for later and
don't just mention it in the summary.

| If you change... | Update |
|------------------|--------|
| Layout, commands, Make targets, conventions, generation order | `AGENTS.md`, `docs/development.md` |
| Behavior of a kind | its `README.md` (behavior, limitations, history row), `CHANGELOG.md` |
| User-visible API (fields, defaults, examples) | `CHANGELOG.md`, `examples/` |
| Importer behavior, flags, output, or the porting workflow | `.agents/skills/import-kind/SKILL.md`, `docs/components/importer.md` |
| Generator, templates, hooks, `generator-config`/`codegen.yaml` handling | `.agents/skills/add-service/SKILL.md`, `docs/components/code-generator.md` |
| Use of another component (runtime, auth, controller-gen, angryjet, build, tests) | its page in `docs/components/` |
| A design decision (scoping, secrets, references, API group, dependencies, generation strategy) | a new ADR in `docs/adr/`, linked from its index |
| A new pitfall found while porting, or a pitfall the importer now fixes | `docs/porting-notes.md` |
| A new workflow that is repeated (≥ 2 times) and has steps | a new skill in `.agents/skills/<name>/SKILL.md`, listed under "Skills" |

Rules:

- Edit in `AGENTS.md` and `.agents/skills` only; `CLAUDE.md` files and `.claude/skills` are symlinks.
- Before finishing a task, check the table above against your diff.
- Prefer deleting outdated text over adding caveats.
- `docs/` is written for people first (what and why before how, diagrams,
  links); `AGENTS.md` and the skills stay short and link into `docs/`.
- Root `AGENTS.md` holds only what **every** task needs (map, commands,
  cross-cutting rules). If it grows past ~150 lines, move content down, never
  drop it: area-specific rules → nested `AGENTS.md` in that directory (e.g.
  `codegen/AGENTS.md`, plus a `CLAUDE.md` symlink next to it); step-by-step
  workflows → a skill; background and reference → `docs/`, linked from here.
- If instructions contradict the code, the code wins: fix the instructions and
  say so in the summary.
