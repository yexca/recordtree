# Commits And Merges

The signing and approval rules are in [Commits and Handoff](../../AGENTS.md#commits-and-handoff).

## Commit Format

```text
<type>(scope): <description>
```

| Type | For |
| --- | --- |
| `feat`, `fix`, `perf` | A change in behavior: new, corrected, or faster |
| `refactor` | Code that behaves as before |
| `docs`, `test`, `ci`, `build` | Only documentation, tests, workflows, or the build |
| `chore` | Dependencies, release preparation, and other upkeep |
| `revert` | Undoing an earlier commit |
| `merge` | A merge commit, and only that |

The scope is the area in lower case, such as `import`, `webui`, `mega`, `deps`, or `release`. A `!` before the colon marks a breaking change. The description says what the commit does, and the body says why.

```text
feat(webui): add download filters
fix(import): keep link order
merge(transfer): integrate pausing and quota handling
```

## Merging Into Main

A branch reaches `main` as one squash commit, or through a merge commit when its history is worth keeping. Judge the branch as a whole:

- **Keep the history** when every commit is a self-contained step that passes validation alone, and the steps are worth reading, reverting, or bisecting apart, such as a schema change and then the behavior that needs it. Use `git merge --no-ff` with the subject `merge(<scope>): integrate <summary>`.
- **Squash** everything else: a single commit, one logical change, or commits that record how the work went, such as work in progress, review fixes, and reverts of the branch's own attempts. Use `git merge --squash`. The one commit describes the whole change and sums up its parts in the body.

Merges from `main` into the branch are no reason to keep its history. When only some commits are steps of their own and the rest cannot be folded into them, squash.

Before either merge, bring the branch up to date with `main` and validate it. A squashed branch is not an ancestor of `main`, so check that `git diff main <branch>` is empty before you delete it. On GitHub, the title of a squash or merge commit follows the same format.
