# Go Agent Guide

This guide covers `internal/`, `cmd/`, and `testdata/`. The invariants of the
root [`AGENTS.md`](../AGENTS.md) apply here.

## Layering

```text
cli, httpapi -> app -> importer, transfer -> store, mega, workbook -> config, domain
```

- New behavior belongs in `app` or below, so that the CLI and the WebUI share
  it. A command or a route reads its input, calls `app`, and formats the
  result.
- `TestLayers` in `layers_test.go` checks who may import what, that only
  `store` runs SQL, and that only `mega` starts programs. When it fails, move
  the code. Extend its table only for an intended change of the
  [layers](../docs/maintainer-guide/architecture.md#layers), and update that
  section with it.
- An error that the user can act on has a type of `domain/errors.go`, and its
  message is written for the user. The API hides the message of any other
  error. A new type that a request can return needs its status in `describe`
  of `httpapi/output.go`.

## Schema Changes

1. Extend `store/schema.sql` for fresh databases.
2. Add an idempotent step to `migrateSchema` in `store/schema.go` for existing
   ones.
3. Raise `SchemaVersion` and leave `OldestSupportedSchemaVersion` alone; see
   [Schema Version](../docs/maintainer-guide/data-contract.md#schema-version).
4. Test the upgrade of a database of the previous version that holds data.
   `TestInitializeSchemaKeepsExistingData` shows how to compare the tables.

## MEGAcmd

- A link passes `mega.CheckLink` before MEGAcmd gets it. Links, folders, and
  the login come after `--`. The attacks behind both rules are in
  [Links and Options](../docs/maintainer-guide/architecture.md#links-and-options).
- CI runs on Linux. After a change to `mega` or to file handling, run
  `make go-test` on Windows too.

## Tests

- Build small synthetic fixtures in `t.TempDir()`: a working folder with
  `app/apptest`, a workbook with `workbook/workbooktest`.
- MEGAcmd tests use the fake of `mega/megatest`. No test needs network access,
  a MEGA account, or a real `mega-get`.
- The golden files in `testdata/` record results that stored data depends on.
  Change one only together with an intended change of the behavior.

## Which Section To Open

| Change | Section |
| --- | --- |
| Packages, jobs, API errors | [Layers](../docs/maintainer-guide/architecture.md#layers) |
| Workbook columns, dates, sizes, `mega_json` | [Excel Workbook](../docs/maintainer-guide/data-contract.md#excel-workbook), [MEGA JSON](../docs/maintainer-guide/data-contract.md#mega-json) |
| Matching rows to groups and links | [Import Synchronization](../docs/maintainer-guide/data-contract.md#import-synchronization) |
| Download and record status | [Download Status Values](../docs/maintainer-guide/data-contract.md#download-status-values) |
| Transfers: folders, resume, quota | [MEGAcmd](../docs/maintainer-guide/architecture.md#megacmd) |
| Commands and their output | [CLI guide](../docs/user-guide/cli.md) |
| Tests and the MEGAcmd fake | [Testing guide](../docs/maintainer-guide/testing.md) |
| Go modules | [Dependencies](../docs/development/local.md#dependencies) |
