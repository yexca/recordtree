# Architecture

RecordTree is a local application with a CLI and a WebUI in one executable. It reads a local workbook, keeps a local SQLite database, and runs MEGAcmd for the actual downloads.

## Layers

`cmd/recordtree` is the program and holds its version. The packages under `internal/` are its layers:

- CLI: `cli` defines the commands, formats tables, and turns errors into exit codes. `serve` runs the API and the WebUI until Ctrl+C or SIGTERM.
- WebUI API: `httpapi` answers the requests of the WebUI and starts background work. `web/embed.go` adds the files of `web/dist` with the build tag `webui`; a program built without the tag serves only the API.
- Application services: `app` coordinates initialization, import, search, checks, maintenance, and downloads. It is the only package that the CLI and the API call for work.
- Importer: `workbook` reads the rows of a sheet, and `importer` turns them into records and syncs the database to them.
- Downloads and background work: `transfer` plans and runs downloads, and `jobs` queues the work of the WebUI.
- Domain: `domain` holds the types and the pure rules for dates, text, sizes, source keys, folder templates, and download labels.
- Infrastructure: `store` holds the schema and every SQL statement, `config` the settings, and `mega` the calls of MEGAcmd.

Dependencies point inward, from the CLI and the API to `app` and from there to the other layers. New behavior belongs in `app` or below, so that the CLI and the API never use the database or start a program themselves. `TestLayers` in `internal/layers_test.go` checks who may import what.

One `app.App` keeps the database open for the whole process. The API answers a request with invalid input with 422 and a readable `detail`. It refuses changes that a browser sends from another website; [behind a reverse proxy](../user-guide/docker.md#remote-access) this check needs the original `Host` header.

`jobs` runs imports and downloads in separate queues. Download jobs start in the order of their submission while fewer than the configured number run. A new limit applies to waiting jobs and never interrupts running ones. [Downloads](../user-guide/webui.md#downloads) describes what the user sees of it.

`scripts/seed-demo` creates the [demo library](../development/local.md#demo-library). It is a program of its own and not part of the executable.

## Key Decisions

SQLite is used because the data set is local, relational, searchable, and large enough to benefit from indexes without requiring a server. The database is portable and easy to back up before large imports.

The Record Tree Excel export is the only data source. Each import syncs the database to the workbook, following [Import Synchronization](data-contract.md#import-synchronization).

Download status is authoritative at the link level. A record group can be `all`, `partial`, `none`, or `unknown` based on active link statuses, which preserves mixed states when a group has multiple files.

Default download output is built from the configured downloads root plus a relative folder template. The default template is `{actor_safe_name}/{record_group_id}`.

MEGA credentials are not stored by this application. It checks MEGAcmd's login state with `mega-whoami` and runs `mega-get` only after preflight checks pass.

## MEGAcmd

`internal/mega` runs the MEGAcmd commands, always with a list of arguments, and `internal/transfer` decides what to do with a transfer. The rules in this section come from MEGAcmd's source code at version 2.7.1.

### Links and Options

Links come from the workbook and are not trusted. `mega.CheckLink` refuses a link that MEGAcmd would not read as one public link:

- MEGAcmd joins its arguments into one line and splits it again at spaces and quotes, but not after a backslash. A link with a double quote could add arguments, such as another output folder. White space, backslashes, and control characters are refused for the same reason.
- MEGAcmd reads a value that it does not take for a public link as a path in the cloud drive of the signed-in account, so a wrong link could download from the account. A public link starts with `http` and contains `#`, `/file/`, or `/folder/`, which is MEGAcmd's own test.

A refused link fails its download item with the reason, and the other links of the download continue. The message never shows the link.

Links, folders, and the login come after `--`, so MEGAcmd does not read a value that starts with `-` as an option. Options such as `--auth-code` come before it.

On Windows, MEGAcmd's commands are batch files, and Windows runs a batch file through `cmd.exe`, which interprets some characters of the arguments. For `mega-get.bat`, `mega-login.bat`, `mega-logout.bat`, `mega-transfers.bat`, and `mega-whoami.bat` next to `MEGAclient.exe`, RecordTree runs `MEGAclient.exe` with the same command directly. Any other `.bat` or `.cmd` file gets only arguments without characters that `cmd.exe` interprets.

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
