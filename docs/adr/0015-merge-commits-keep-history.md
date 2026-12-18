# 0015. Merge pull requests with merge commits; keep focused commits

- Status: Accepted
- Date: 2026-12-18

## Context

A pull request often contains several steps: a shared helper, a new kind,
generator changes, documentation. Each commit message explains what changed
and why, e.g. why a controller sends `UsePreviousValue` for parameters the
spec doesn't set. Squash merging turns them into one large commit: the
history of `main` gets shorter, but `git blame` then points to that commit,
and the reasons of the single steps are lost in a merged message.

A one-entry-per-pull-request view of `main` doesn't need squashing:
`git log --first-parent main` shows only the merge commits. Small, scoped,
signed-off commits are also what Crossplane projects expect from
contributions.
[ADR 0013](0013-kind-history-links-pull-requests.md) already links kind
history to pull requests, as commit hashes change on rebase and squash.

## Decision

Pull requests are merged with a merge commit, not squashed or rebased.
Before the merge, the author cleans up the branch: commits like "fix typo",
"review feedback" or "fix lint" are folded into the commit they belong to
(`git rebase -i`, `fixup`). Every remaining commit is one logical change
that builds and passes tests on its own, with a scoped subject and a body
that explains why ([commit conventions](../development.md#conventions)).

A pull request covers one topic. Changes that stand on their own, e.g.
generator changes found while adding a kind, go into their own pull
request.

## Consequences

- `git blame` and `git log -p` lead to the commit that explains a line.
- `git log --first-parent main` gives one entry per pull request.
- Authors spend some time on their branch history before the merge;
  reviewers can review commit by commit.
- ADR numbers are taken in order of creation; parallel pull requests may
  leave a gap until both are merged.
