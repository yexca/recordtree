# Data Contract

This document describes the workbook RecordTree imports and the rules that keep the database in step with it.

## Excel Workbook

RecordTree imports one source: the Record Tree Excel export (`.xlsx` or `.xlsm`). Every row of the active sheet is read, even beyond the size that the sheet declares, because an unread row would remove its record. The sheet has one header row with these columns, matched by header without regard to case or order:

| Export header | Field | Row value |
| --- | --- | --- |
| `Stream_Cv` | `actor_raw` | Required |
| `Stream_Date` | `delivery_date` | Optional date |
| `Stream_title` | `title` | Required |
| `Stream_EnterDate` | `entry_date` | Optional date |
| `Stream_Remark` | `note` | Optional |
| `Stream_Alltitle` | `upload_title` | Required |
| `Stream_CVSign` | `duplicate_search_raw` | Optional |
| `Stream_Planform` | `source_name` | Optional |
| `Stream_MEGALinks` | `mega_json` | Required, see [MEGA JSON](#mega-json) |
| `Stream_MovieSize` | video size | Optional size |
| `Stream_m4aSize` | audio size | Optional size |

Every column must be present, also when all of its cells are empty. `Stream_telegram_Link` is a known column that is not imported and may be missing. Any other column is ignored and reported in import notes. A row without a value in a required column is a row-level import error.

Dates are text such as `2026-01-02`, `2026/1/2`, or `2026年1月2日`; typed Excel date cells also work. Blank dates become null. A date that does not exist or has no four-digit year is a row-level import error.

Sizes are text such as `1.23 GB` or `456.7 MB`, with 1024-based units. `size_bytes` is the sum of the video and audio sizes, and `size_raw` keeps both texts as `video 1.23 GB, audio 456.7 MB`. An empty size is left out of both. A size that cannot be read stays in `size_raw` and makes `size_bytes` null.

A row without a platform is stored with an empty `source_name` and no `record_group_sources` row. It belongs to no platform in search and in the platform list, the CLI and WebUI show `-` in its record details, and the download folder template renders its `{source}` as `Unknown Source`.

## MEGA JSON

Each row's `mega_json` is a JSON object whose `MEGALinks` field is a list of link items:

```json
{"MEGALinks": [{"MEGALinks": "<url>", "Size": 1024, "FileNames": "[actor][date][title][date].mp4"}]}
```

An empty list is a valid row whose files have no MEGA links yet. It imports as a record group without links, which search reports as `unknown`.

Each item is an object with:

- `MEGALinks`: required MEGA URL
- `Size`: required non-negative integer byte count or numeric string
- `FileNames`: optional full file name. The text after its last dot becomes the link's file type, lower-case with a leading dot; a name without a dot has no file type.

Surrounding whitespace in string values is trimmed, and other fields are ignored. Malformed JSON, a root that is not an object, a `MEGALinks` field that is missing or not a list, an item that is not an object, a missing URL, or an invalid `Size` produce row-level import errors.

## Import Synchronization

An import treats the workbook as the complete library and makes the database match it in one transaction:

- Every valid row is a live record group. Rows with the same `source_key` merge into one group that lists the links of all of them in row order.
- A MEGA URL has one link row for the life of the database, so download status follows the URL. A URL that appears in more than one row stays on the first row, and each repeat is a `duplicate_url` import error.
- A row updates the existing group that owns the most of its URLs. A row whose URLs are all unknown updates an unclaimed group with the same `source_key`, and otherwise creates a group. Editing a row's metadata, such as its source, keeps the group id and its download history.
- Group metadata and each listed link's order, file name, file type, and sizes are updated in place. A link listed under another row moves to that row's group.
- Groups and links the workbook no longer lists are marked deleted (`is_deleted = 1`) and keep their download history. A later workbook that lists them again restores them.
- An import that would remove more than 10% of the live record groups fails and changes nothing, because its workbook may be incomplete. The user can allow the removal: the CLI asks, and the API reports the numbers as `large_removal` of the job and repeats the import with `POST /api/jobs/{job_id}/allow-removal`.
- Actors and sources without live record groups are removed, except actors marked as favorites.

Row-level errors do not stop an import, and a row that fails to parse counts as absent. A workbook without any valid row fails the import and leaves the database unchanged.

`source_key` is a hash of the normalized actor, delivery date, title, entry date, upload title, and source name.

## Schema Version

`schema_meta` stores the schema version. RecordTree supports versions from `OldestSupportedSchemaVersion` through `SchemaVersion` in `internal/store/schema.go`, inclusive, and upgrades supported older databases in place during initialization. It rejects versions outside this range. Open a newer database with a newer RecordTree release. For a database below the oldest supported version, move that file aside and import the workbook into a new database.

## Download Status Values

Download rows and items use these status values:

- `planned`
- `running`
- `completed`
- `failed`
- `blocked`
- `cancelled`
- `interrupted`

Search and stats derive record-level labels from active links:

- `all`: every active link has a `completed` download item
- `partial`: some active links are completed
- `none`: no active links are completed
- `unknown`: no active links exist

Download attempts and all planned items are saved before transfers start. Each item's running and final states are committed separately, so MEGAcmd runs without holding a database write transaction. Initialization marks unfinished attempts and items as `interrupted`, preserving completed items for resume.
