# WebUI Guide

The WebUI provides a browser interface for the same local workflows as the CLI.

## Start With Docker

Follow [Docker deployment](docker.md#start), which also explains who can reach the WebUI. Then open:

```text
http://127.0.0.1:7647
```

## Start Without Docker

[Install the program](cli.md#install) and run this in its folder:

```bash
recordtree serve
```

The WebUI has the same address and only this computer can reach it. Ctrl+C stops the server and running downloads, which can be resumed later. `--port` chooses another port.

The WebUI has no login. With `--host`, it listens on another address, and everyone who can reach that address controls the library and the MEGA account. The rules for [remote access](docker.md#remote-access) apply here too.

## Main Areas

The sidebar groups pages into Overview, Library, Transfers, and System. Running download and import jobs show a live count next to their page. The sidebar also has a light/dark/system theme switch and an **Open record** box: type a record ID or source key and press Enter (press `/` anywhere to focus it).

- Dashboard: database totals, download coverage, recent downloads and imports, and a banner while background jobs run.
- Records: one search page. The search box filters titles as you type (type `#123` to find a record by ID); **Filters** adds actor, platform, delivery date range, and file type, shown as removable chips. Status tabs (all, pending, complete, partial, not downloaded, no links) show how many records match each. Click a column header to sort. Selecting a row opens the record in a side drawer next to the list (an overlay on narrower screens), where clicking the actor or platform filters the list. The filters, sort, page, and open record are kept in the URL, so Back/Forward, reloads, and shared links return to the same view.
- Actors: a paged card grid you can search by name (or `#ID`), sort, and narrow to favorites. The heart on a card adds the actor to favorites; with **Favorites first** on, favorites are listed ahead of everyone else. Opening a card shows all of the actor's records, using the full window width, with the same search, status tabs, filters and detail drawer as Records, and **Queue downloads** starts one background job for the actor's newest records that still have undownloaded links. Records whose undownloaded links are all excluded by the file types or the `.par2` option are skipped and do not count toward the number of records.
- Platforms: a searchable directory (by name or ID) with a workspace for the selected entry: coverage, a filterable record list, and inline record detail. Records without a platform are not listed here; find them through Records or Actors.
- Record detail: metadata, active links with checkboxes, file names and copy buttons, and the download panel. It opens as a drawer from Records; the drawer's expand button opens the full page.
- Downloads: live MEGAcmd output for active jobs, plus history filtered by status. Select a row to open its files, output log, and resume action.
- Import: upload the Excel export, follow background progress, and open any past import to see its row errors. Each import syncs the library to the workbook, as described in [Import Data](cli.md#import-data). An import that would remove more than 10% of the records changes nothing until you agree to it in a dialog that shows the number.
- Settings: download concurrency, folder template (with a live example path), disk-space safety limits, `.par2` default, and the MEGAcmd account.
- Maintenance: local health checks, database tools (backup, integrity, orphans, analyze, vacuum), backups, and an on-demand MEGAcmd check.

## Downloads

A record downloads the links you check in its links table. Quick filters above the table check links for you:

- **Not downloaded**: only links that do not have a completed download.
- One chip per file type in the record, such as `.mp4` or `.par2`, with its link count: turn a type off to leave its links unchecked.

The filters start from the not-downloaded links, without `.par2` unless Settings includes it by default. Changing a filter checks the matching links again; after that, check or uncheck single links, or use the header checkbox to select all or none. A checked link that is already downloaded is downloaded again.

**Download** starts a background job for the checked links right away, into the output folder if you enter one or the folder template otherwise. The job checks the MEGA login and free disk space before MEGAcmd starts; a download that fails a check ends as blocked, and the download panel shows the reason. Resuming a download of checked links downloads the ones that are still not downloaded.

Settings > Downloads controls the default downloads root, the folder template, the `.par2` default used by the quick filters, and the disk-space safety limits. The default folder template is `{actor_safe_name}/{record_group_id}`, which produces actor folders under the downloads root.

**Concurrent download jobs** sets the number of WebUI download jobs that run at once, from 1 to 8, with a default of 2. Extra jobs wait in submission order. Saving a higher limit starts waiting jobs immediately; a lower limit lets running jobs finish before more jobs start. A record download, a resumed download, or an actor batch each occupies one slot. Links within a job and records within an actor batch run sequentially. Imports use a separate queue, and CLI downloads are independent of this WebUI limit.

The setting is stored as `max_concurrent_downloads` under `[download]` in `config/config.toml`. Configurations without this key use the default. Manual edits take effect on server startup or when a download is submitted; use Settings to apply a change immediately to waiting jobs.

A download that stops before it is finished is **interrupted**, and [resuming it](cli.md#interrupted-downloads) continues the partial file.

Downloads run as background jobs. The UI streams output and polls job status, showing the last 16,384 characters of live MEGAcmd output. Each job keeps up to 256 recent events, and the server retains the 32 most recently finished jobs alongside active jobs. Download and import history remain available in the database. Completed download details expose the full persisted MEGAcmd output when a log file is available.

Download output logs are written under:

```text
config/logs/downloads/download_<download_id>.log
```
