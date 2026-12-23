# 0014. Generated fake SDK clients for tests

- Status: Accepted
- Date: 2026-12-18

## Context

Controller tests drive the generated `external` with a fake of the
generated `Client` interface ([testing](../components/testing.md)). Every
service had a hand-written fake in `internal/clients/<svc>/fake`: a
`Mock<Op>` function field and a method per operation. Each new kind or
`clientOperations` entry meant extending it by hand, and the fakes written
for this provider (cloudwatchlogs, ec2, opensearch, servicecatalog) were
copies of one pattern with different type names. The rds and docdb fakes
were ported from provider-aws in another style (docdb records calls in
`Called` structs), and the imported tests depend on it.

gomock was not an option: provider-aws's gomock mocks aren't ported, and
the function-field fakes keep tests readable without a mock framework.

## Decision

`make services` generates `internal/clients/<svc>/fake/zz_fake.go` with
`MockClient`, which implements the `Client` interfaces of all kinds of the
service. Unset `Mock<Op>` fields return empty outputs; every input is
recorded in `Calls[<operation>]`. Services whose tests use a hand-written
fake set `fake: false` in `apis/<svc>/codegen.yaml` (rds, docdb, kms). Mocks of
other services' clients (servicecatalog `MockCloudFormationClient`) stay
hand-written next to the generated file.

## Consequences

- New kinds and `clientOperations` entries need no fake changes.
- All generated fakes have the same type name and behavior.
- rds and docdb fakes stay hand-written until their imported tests are
  moved to `MockClient`, kms until its tests no longer check the order of
  the calls (`Ops`); then remove `fake: false`.
