# Agent Guide

RecordTree imports the Record Tree Excel export into a local SQLite library
and downloads its MEGA links through MEGAcmd. One Go program holds the CLI,
the API, and a React WebUI.

## Where To Read Next

Before changing files under a path, read its guide, then open only the doc
sections that the change needs.

| Path or task | Read |
| --- | --- |
| `internal/`, `cmd/`, `testdata/` | [`internal/AGENTS.md`](internal/AGENTS.md) |
| `web/` | [`web/AGENTS.md`](web/AGENTS.md) |
| `docs/`, `README*`, any Markdown | [`docs/AGENTS.md`](docs/AGENTS.md) |
| `Dockerfile*`, `docker-compose*` | [Docker image](docs/development/docker.md), [Docker deployment](docs/user-guide/docker.md) |
| Building, dev servers, demo library | [Local development](docs/development/local.md) |
| A merge | [Merging Into Main](docs/maintainer-guide/commits.md#merging-into-main) |
| A release | [Release guide](docs/maintainer-guide/releases.md) |

## Product Invariants

- The Record Tree Excel export is the only import source, and each import
  syncs the database to it. How an import matches rows to record groups and
  links (URL ownership, `source_key` composition) decides whether a re-import
  keeps group ids and download status: discuss a change to it first.
- Download status is authoritative at the link level. The record labels `all`,
  `partial`, `none`, and `unknown` are derived from active links and never
  stored.
- Users keep a real library in `config/recordtree.sqlite3`. A schema change
  upgrades it in place and never requires a re-import or a fresh database
  ([Schema Changes](internal/AGENTS.md#schema-changes)).
- The application never stores MEGA credentials. Login state comes from
  `mega-whoami`, and `mega-get` runs only after the preflight checks pass.
- Workbook data is untrusted. Every MEGAcmd call goes through `internal/mega`
  with a list of arguments; never build a command string from record data,
  paths, or links.

## Validation

The `Makefile` is canonical, and GitHub Actions runs the same targets. Run the
smallest sufficient target for the change.

| Change | Target |
| --- | --- |
| Go code | `make go-lint go-test`; `make go-race` for concurrent code |
| WebUI | `make web-lint web-build` |
| `scripts/` or `.github/` | `make ci-style` |
| `Dockerfile`, `.dockerignore`, runtime layout | `make docker-build` |
| Everything Actions runs | `make ci` |

- Redirect a slow target to a log file outside tracked paths and read it; do
  not re-run the target to see another part.
- Tests protect a user-visible behavior, a contract, a state transition, or a
  regression, at the lowest sufficient layer.
- Fix the code when a check fails. Loosen a check, a golden file, or an
  allowlist only when that is the intended change, and say so.

## Commits and Handoff

- The repository is public, and its data is a personal library. Before every
  commit and handoff, run `make sensitive-check` and review each finding; CI
  does not run it. Never bypass it with comments
  ([Sensitive Data Check](docs/maintainer-guide/testing.md#sensitive-data-check)).
- Tracked files use synthetic names and reserved domains (`example.com`,
  `.test`, `.invalid`). Write a MEGA link only with placeholder parts, such as
  `https://mega.nz/file/<id>#<key>`.
- A commit subject is `<type>(scope): <description>`, such as
  `fix(import): keep link order`
  ([Commit Format](docs/maintainer-guide/commits.md#commit-format)).
- Commits are signed through the configured SSH signer. If signing needs
  approval or fails, stop and ask; never disable it.
- Merge into `main` only when the user asks, and say first whether you squash
  or keep the history, and why.
- Do not push, tag, open or update a pull request, or post on issues without
  the user's explicit approval for that action. Draft the text first.
- Never invent identifiers: versions, tags, and issue and PR numbers come from
  the repository or the user. Name functions, files, and make targets, never
  line numbers.
