# 0016. A tag-set tag lets ProvisionedProduct remove tags

- Status: Accepted
- Date: 2026-12-22

## Context

Service Catalog applies the `Tags` of `UpdateProvisionedProduct` in two
places, and differently (tested; AWS doesn't document it):

- If the request adds a tag or changes a value, Service Catalog replaces
  its tags of the provisioned product with the request's tags.
- If the request only removes tags (a shorter list or `[]`), Service
  Catalog keeps its tags, but the CloudFormation stack and its resources
  get the request's tags, so they lose the removed ones.

There is no other API to change the tags of a provisioned product. With
exact tag management as in [ADR 0012](0012-only-spec-tags.md), removing a
tag from the spec would remove it from the resources only, and Service
Catalog would keep listing it, so the resource would never be up to date.
Comparing with the stack instead would make removals visible, but leaves
Service Catalog and the stack apart.

## Decision

The `ProvisionedProduct` kind adds a tag `aws2.crossplane.io/tag-set` whose
value is a hash of the managed tags (the spec's tags without those matching
`tagsIgnore`). It changes with every change of the managed tags, so every
update that changes them is a change for AWS, which then replaces the tags
in Service Catalog and on the stack alike. This is an exception to ADR 0012,
which otherwise applies: tags are compared exactly with Service Catalog's
tags, and `aws:` tags are ignored.

The tag is sent on create, and on update only if Service Catalog has it or
the managed tags change. A provisioned product without it gets it with its
first tag change, so that updates of parameters or versions don't become
tag changes, which AWS rejects without a `RESOURCE_UPDATE` constraint that
allows tag updates.

## Consequences

- Removing tags works, and Service Catalog and the stack keep the same
  tags as long as only the controller changes them.
- Every tag change, removals included, needs the constraint. AWS would
  reject an update with tag changes without it, also its parameter and
  version changes. So the controller reads whether the product allows tag
  updates (`DescribeProvisioningParameters`, only if the tags differ) and
  otherwise doesn't update the tags, which it reports with a `TagsSynced`
  condition. This also keeps products usable whose Service Catalog tags
  list tags that earlier removals left behind.
- The tag is on the stack's resources too and counts against tag limits.
- As AWS replaces all tags, tags matching `tagsIgnore` are sent with their
  current values.
