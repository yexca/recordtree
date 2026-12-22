# Testing Guide

The `Makefile` is the entry point for validation; GitHub Actions runs the same targets. [Validation](../../AGENTS.md#validation) lists the target for each kind of change.

Run all tests:

```bash
make go-test
```

`make go-race` runs the same tests with the race detector, which needs a C compiler. CI uses this target.

Run one package, or some tests of it:

```bash
go test ./internal/importer
go test ./internal/transfer -run Resume
```

## Fixture Principles

Keep fixtures small and synthetic. Tests create their databases, workbooks, and downloads in temporary folders and never use real private exports.

- `internal/app/apptest` prepares a working folder with a configuration, the fake MEGAcmd, and a small library, for tests of the whole program.
- `internal/workbook/workbooktest` writes workbooks from rows or from their XML parts.
- `testdata/` holds golden files: inputs with the results that the program must give for them. Stored data depends on many of these results. A source key, for example, decides which record a row updates, so a change to the normalization of text would separate existing libraries from their workbooks. Change a golden file only together with an intended change of the behavior.

Never commit real personal exports or credentials. If manual testing needs sensitive real data, place it under `real_test/` and keep it out of commits.

## MEGAcmd Tests

Automated tests must not require:

- Real network access
- A real MEGA account
- Stored MEGA credentials
- An installed MEGAcmd

The tests start real processes: `internal/mega/megatest` builds a small fake MEGAcmd and installs it in a temporary folder, on Windows behind the same batch files as the real one. A test tells the fake what to print, how to exit, and when to wait. `Fake.Serve` adds a server that keeps transfers after their command ended, writes files, and can wait for quota or stall. Configure the absolute paths of the fake, so that a test never finds an installed MEGAcmd on `PATH`.

The step that keeps arguments away from `cmd.exe` runs only on Windows. CI runs on Linux, so run `make go-test` on Windows after a change to `internal/mega`.

## Sensitive Data Check

Run this before every commit and review each finding:

```bash
make sensitive-check
```

It scans the working-tree diff against `HEAD` plus untracked files, so it finds nothing after the commit. It is deliberately not part of CI, because it must run before the data is committed. It looks for:

- MEGA links with a real node id or decryption key, in any link form
- Credentials, tokens, and literal values assigned to sensitive keys
- Private local paths under a Windows user profile or a home directory
- Non-reserved service URLs and non-loopback IPv4 addresses
- Files that `.gitignore` matches, such as databases, `config/`, `downloads/`, and `cache/`, and binary files such as Excel exports

A public URL that the code or the images really need goes in `scripts/privacy-allowlist.json` with its owner files and a reason. Review every change to that list.

## Manual Acceptance

The [demo library](../development/local.md#demo-library) is enough to try the WebUI. For an import of real data, use a copy of the library:

1. Copy a [backup](../user-guide/troubleshooting.md#backups) to `config/recordtree.sqlite3` in a folder of its own, and run the program there.
2. Compare `recordtree stats` before and after the import.
3. If the import completed with errors, review `config/logs/import_<import_id>_errors.csv`.
