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

The Go tests start real processes: `internal/mega/megatest` builds a small fake MEGAcmd and installs it in a temporary folder, on Windows behind the same batch files as the real one. A test tells the fake what to print, how to exit, and when to wait. `Fake.Serve` adds a server that keeps transfers after their command ended, writes files, and can wait for quota or stall. Configure the absolute paths of the fake, so that a test never finds an installed MEGAcmd on `PATH`.

## Comparison of Both Implementations

`make go-parity` gives the Python and the Go code the same synthetic input and compares what they do:

- one download scenario against the fake MEGAcmd, by its recorded rows, results, logs, and jobs. The calls of MEGAcmd may differ only in the `--` before the values and in the [folder for each link](architecture.md#a-folder-for-each-link);
- one list of API requests, valid and invalid, by status and JSON (`internal/httpapi/parity_test.go`). The test fails when the list misses a route of the Python API;
- one list of command lines, by exit code and the words of the output (`internal/cli/parity_test.go`).

Times, random ids, and folder names are replaced before the comparison. Add a request or command line there when its behavior changes in both implementations. An intended difference belongs in a Go test instead.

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
