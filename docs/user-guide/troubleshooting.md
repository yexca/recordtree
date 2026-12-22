# Troubleshooting

## Useful Commands

```bash
recordtree doctor
recordtree stats
recordtree info <id>
recordtree list-undownloaded --limit 20
recordtree list-undownloaded --actor-id <actor-id>
```

## Common Issues

- Missing config or database: run `recordtree init` in the folder of your library. The program looks for `config/` in the current folder.
- Unsupported import extension: import the Excel export as `.xlsx` or `.xlsm`.
- Missing required Excel columns: the workbook does not have the [column headers of the current export](../maintainer-guide/data-contract.md#excel-workbook). Export the library again.
- Database uses an unsupported schema version: follow the [schema version rules](../maintainer-guide/data-contract.md#schema-version) to choose a compatible release or initialize a database for an unsupported older format.
- "The workbook leaves out … of the … records": the export may be incomplete. Compare it with an earlier one. If it is complete, [allow the removal](cli.md#import-data).
- Import row errors: check `config/logs/import_<import_id>_errors.csv`.
- MEGAcmd missing: install MEGAcmd and ensure `mega-get` and `mega-whoami` are on `PATH`, or configure executable paths in `config/config.toml`.
- MEGA link contains a double quote or a space, or is not a public link: the link in the workbook is damaged. Correct it and import the workbook again.
- Transfer quota used up, or no data for 15 minutes: the download is [interrupted](cli.md#interrupted-downloads) and can be resumed.
- "Could not stop the transfer, so it may continue in MEGAcmd": RecordTree could not run `mega-transfers`, which belongs in the folder of the configured `mega-get`. Pause or cancel the transfer yourself with `mega-transfers`, or let it finish; the next download of the link uses the file.
- Refused to run a batch file (Windows): the configured MEGAcmd command is a custom `.bat` or `.cmd` file, and the link, output folder, or password contains a character that `cmd.exe` interprets. In `config/config.toml`, use the commands in the MEGAcmd installation folder instead.
- "RecordTree does not accept changes from other websites": the reverse proxy in front of the WebUI replaces the `Host` header. [Pass the original one on](docker.md#remote-access).
- Not logged in: log in to MEGA [on this computer](cli.md#mega-login) or [in the container](docker.md#mega-login), then run `recordtree doctor`.
- Insufficient disk space: change `--output`, free space, or adjust the safety margin in `config/config.toml`.

## Backups

Make a backup before a large import. The Maintenance page of the WebUI creates one in `config/logs/backups/`, also while RecordTree is running.

To make a backup without the WebUI, stop RecordTree and copy `config/recordtree.sqlite3`. If `config/recordtree.sqlite3-wal` or `config/recordtree.sqlite3-shm` exists, copy it too.

To restore a backup:

1. Stop RecordTree, including `recordtree serve` and the Docker container. A running program keeps the database open, and replacing the file then can damage the library.
2. Move `config/recordtree.sqlite3`, and the files with `-wal` and `-shm` if they exist, to another folder.
3. Copy the backup to `config/recordtree.sqlite3`, with its own `-wal` and `-shm` files if it has them.
4. Start RecordTree and check the numbers with `recordtree stats`.
