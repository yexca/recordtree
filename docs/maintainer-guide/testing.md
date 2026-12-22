# Testing Guide

The `Makefile` is the entry point for validation; GitHub Actions runs the same targets. The validation targets and the pre-commit sensitive data check are described in [AGENTS.md](../../AGENTS.md#validation-commands).

Install runtime and test dependencies:

```bash
make python-install
```

Run the full suite:

```bash
make python-test
```

Run one file:

```bash
uv run pytest tests/test_import_service.py
```

Run focused tests:

```bash
uv run pytest tests/test_download.py -k par2
```

## Fixture Principles

Keep fixtures small and synthetic. Tests should use temporary SQLite databases and generated files under `tmp_path` rather than real private exports.

Recommended fixture sizes:

- Excel: 3 to 5 rows

Real personal exports or credentials should not be committed. If manual testing needs sensitive real data, place it under `real_test/` and keep it out of commits.

## MEGAcmd Tests

MEGAcmd tests must use mocks. Automated tests should not require:

- Real network access
- A real MEGA account
- Stored MEGA credentials
- Actual `mega-get` downloads

Mock `subprocess.run`, `recordtree.mega.check_login`, or `recordtree.mega.download_link` depending on the layer under test. Assert subprocess arguments are lists and `shell=False`. To test the Windows batch file rules on any system, set `recordtree.mega.IS_WINDOWS`.

## Backup Guidance

Before large real-data imports:

```bash
recordtree stats
```

Back up `config/recordtree.sqlite3`. If SQLite WAL mode files are present, include `config/recordtree.sqlite3-wal` and `config/recordtree.sqlite3-shm`, or use the SQLite backup API.

After imports, inspect:

```bash
recordtree stats
recordtree list-undownloaded --limit 20
```

If the import completed with errors, review:

```text
config/logs/import_<import_id>_errors.csv
```
