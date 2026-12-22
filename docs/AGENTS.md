# Documentation Agent Guide

These rules cover every Markdown file: `docs/`, the root `README.md` and its
translation, and the agent guides. The [index](README.md) shows where a topic
belongs.

## Writing Rules

Docs describe the current system, not how it got there.

- Write in present tense. Do not narrate change ("previously", "no longer",
  "now", "was removed") or reference PRs, issues, or commits.
- When behavior changes, rewrite the affected section as if it had always been
  this way, and remove every statement the change contradicts, also in the
  user guides.
- State each rule in one place and link to it instead of restating it.
- `README.md` and `README.zh-CN.md` change together. If a passage cannot be
  translated, remove it from the translation rather than leave it stale.
- Release notes in `docs/releases/` follow
  [Release Notes](maintainer-guide/releases.md#release-notes).
- `docs/development/cli-design/` is the original design record. Do not update
  it to match later behavior, and do not use it as a source for the current
  one.

## Agent Guides

Every session loads the root `AGENTS.md`, and a guide in a subdirectory loads
only for work there.

- Keep the root guide below 5,000 characters and an area guide below 4,000. A
  rule for one area belongs in the guide of that area, and an explanation in
  the doc page that the guide links to.
- Before you add a rule, try to make it a check: a test, a type, or a script
  that CI runs, with a message that says what to do instead. A guide holds the
  rules that need judgment.
- Do not add a `CLAUDE.md`. Claude Code ignores `AGENTS.md` where one exists.
- After renaming a heading, search the repository for links to its anchor. No
  check finds a broken one.
