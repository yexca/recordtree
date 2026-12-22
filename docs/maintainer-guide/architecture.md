# Architecture

RecordTree is a local application with a CLI and a WebUI. It reads local source files, writes a local SQLite database, and delegates actual downloads to MEGAcmd through subprocess calls.

## Layers

- CLI: `recordtree/cli.py` defines Typer commands, formats Rich tables, and maps user-facing errors to exit codes.
- WebUI API: `recordtree/web/api.py` calls application services and submits background work through `recordtree/web/jobs.py`.
- Application services: `recordtree/app.py` coordinates init, import, search, doctor, and download workflows.
- Importers: `recordtree/importer/` parses the Excel workbook into normalized import records and syncs the database to them.
- Domain helpers: `recordtree/normalizers.py`, `recordtree/sizes.py`, and `recordtree/search.py` implement pure rules for dates, text, sizes, hashes, search, and download planning.
- Repositories: `recordtree/repositories.py` contains SQLite persistence operations.
- Infrastructure: `recordtree/db.py`, `recordtree/config.py`, and `recordtree/mega.py` handle schema setup, config loading, and MEGAcmd process wrapping.

Dependencies point inward from the CLI and WebUI API toward application services, helpers, and repositories. New behavior should prefer the application service layer instead of making the CLI or API call persistence or subprocess code directly.

The WebUI job manager uses separate import and download thread pools. A condition variable admits download jobs in submission order against the configured limit. Settings update that limit without replacing executors or interrupting running work. User-facing scheduling rules are described in [Downloads](../user-guide/webui.md#downloads).

## Go Program

`cmd/recordtree` is the same application as one executable. Its packages under `internal/` keep the layers above:

- CLI: `cli`, including `serve`, which runs the API and the WebUI until Ctrl+C or SIGTERM.
- WebUI API: `httpapi`. `web/embed.go` adds the files of `web/dist` with the build tag `webui`; a program built without the tag serves only the API.
- Application services: `app`, the only package that the CLI and the API call for work.
- Importers and background work: `workbook`, `importer`, `transfer`, and `jobs`.
- Domain helpers: `domain`.
- Repositories and infrastructure: `store`, `config`, and `mega`.

One `app.App` keeps the database open for the whole process. The API answers a request with invalid input with 422 and a readable `detail`, and refuses changes that a browser sends from another website.

Build it with the WebUI after `make web-build`:

```bash
go build -tags webui -o recordtree ./cmd/recordtree
```

## Key Decisions

SQLite is used because the data set is local, relational, searchable, and large enough to benefit from indexes without requiring a server. The database is portable and easy to back up before large imports.

The Record Tree Excel export is the only data source. Each import syncs the database to the workbook, following [Import Synchronization](data-contract.md#import-synchronization).

Download status is authoritative at the link level. A record group can be `all`, `partial`, `none`, or `unknown` based on active link statuses, which preserves mixed states when a group has multiple files.

Default download output is built from the configured downloads root plus a relative folder template. The default template is `{actor_safe_name}/{record_group_id}`.

Links come from the workbook and are not trusted, so `recordtree/mega.py` keeps a link from adding commands or arguments of its own:

- On Windows, MEGAcmd's commands are batch files, and Windows runs a batch file through `cmd.exe` even with `shell=False`. For `mega-get.bat`, `mega-login.bat`, `mega-logout.bat`, and `mega-whoami.bat` next to `MEGAclient.exe`, RecordTree runs `MEGAclient.exe` with the same command directly. Any other `.bat` or `.cmd` file gets only arguments without characters that `cmd.exe` interprets.
- On every platform, a link that contains a double quote is refused. MEGAcmd joins its arguments into one line and splits it again at quotes, so such a link could choose another output folder.

A refused link fails its download item with the reason, and the other links of the download continue.

MEGA credentials are not stored by this application. The tool checks MEGAcmd login state with `mega-whoami` and runs `mega-get` only after preflight checks pass.

## MEGAcmd in the Go Code

`internal/mega` runs the MEGAcmd commands, and `internal/transfer` decides what to do with a transfer. They follow the rules for links above and the rules in this section. The rules come from MEGAcmd's source code at version 2.7.1.

### Links and Options

MEGAcmd reads a value that it does not take for a public link as a path in the cloud drive of the signed-in account, so a wrong link could download from the account. `mega.CheckLink` applies MEGAcmd's own test: a public link starts with `http` and contains `#`, `/file/`, or `/folder/`. It also refuses white space, backslashes, and control characters, because MEGAcmd splits its joined arguments at spaces and does not split them after a backslash. The message of a refused link never shows the link.

Links, folders, and the login come after `--`, so MEGAcmd does not read a value that starts with `-` as an option. Options such as `--auth-code` come before it.

### A Folder for Each Link

MEGAcmd's server does the download. A transfer goes on when its `mega-get` ends, and only its destination tells which link it belongs to. Each link therefore downloads into a folder of its own, `.recordtree-<hash>` inside the output folder. The hash of the output folder and the link gives every attempt the same folder.

- When `mega-get` ends, the complete files move to the output folder, and the empty folder is removed. A move never replaces a file. As in MEGAcmd, a file with the same time and content does not come twice, and one with other content gets a number, such as `name (1).mp4`.
- Files of the output folder that have the size of the link are hard links in the folder during the download, so MEGAcmd skips a file that is already there. On a file system without hard links, MEGAcmd downloads it again. A folder link always downloads all its files.
- The live output, the log, and the messages show the output folder instead of this one.

### Stopping and Resuming

When a download is cancelled or RecordTree shuts down, the transfers of the running link are paused with `mega-transfers`, and no others. Pausing keeps the partial file; MEGAcmd deletes it when a transfer is cancelled. The next attempt finds the folder of the link, resumes these transfers, waits for their end, and then runs `mega-get`, which skips the complete file and decides the result.

`mega-transfers` has no setting. It is the command in the folder of the configured `mega-get`. Without it, or when it fails, the download works, and the live output says that the transfer may continue in MEGAcmd.

Stopping can take ten seconds. A process that ends earlier leaves the transfer running, and the next attempt continues it.

### Quota and Stalls

MEGAcmd waits for hours when the transfer quota is used up. `internal/transfer` looks at the size of the partial files and at MEGAcmd's progress every ten seconds and stops the transfer in these cases:

- MEGAcmd said that the quota is used up, and no data arrived for one minute. The message alone is not enough, because MEGAcmd sends it to every running command, whichever transfer it is about.
- `mega-get` refused to start because of the quota. It ends with exit code 17.
- No data arrived for 15 minutes.

The unfinished links and the download become `interrupted` with a message that names the reason, and an actor batch ends. Waiting jobs still start and end the same way.
