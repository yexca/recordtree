from __future__ import annotations

import json
from pathlib import Path
import re
import zipfile

from openpyxl import Workbook
import pytest

from recordtree.app import RecordTreeApp
from recordtree.db import connect
from recordtree.exceptions import ValidationError


HEADERS = [
    "Stream_Cv",
    "Stream_Date",
    "Stream_title",
    "Stream_EnterDate",
    "Stream_Remark",
    "Stream_Alltitle",
    "Stream_CVSign",
    "Stream_Planform",
    "Stream_MEGALinks",
    "Stream_telegram_Link",
    "Stream_MovieSize",
    "Stream_m4aSize",
]


def _mega(*links: tuple[str, int, str]) -> str:
    return json.dumps(
        {"MEGALinks": [{"MEGALinks": url, "Size": size, "FileNames": name} for url, size, name in links]},
        ensure_ascii=False,
    )


def _row(**values: object) -> list[object]:
    """A valid export row without links; pass export headers to override its cells."""
    row: dict[str, object] = {
        "Stream_Cv": "Actor A",
        "Stream_Date": "2026-01-02",
        "Stream_title": "Title",
        "Stream_EnterDate": "2026-01-03",
        "Stream_Alltitle": "Upload",
        "Stream_CVSign": "46024 - Actor A",
        "Stream_Planform": "Source A",
        "Stream_MEGALinks": _mega(),
        "Stream_telegram_Link": '{"telegram": []}',
        "Stream_MovieSize": "1.5 GB",
        "Stream_m4aSize": "512 MB",
    }
    assert values.keys() <= set(HEADERS)
    row.update(values)
    return [row.get(header) for header in HEADERS]


def _save_workbook(path: Path, *rows: list[object], headers: list[str] = HEADERS) -> None:
    workbook = Workbook()
    sheet = workbook.active
    sheet.append(headers)
    for row in rows:
        sheet.append(row)
    workbook.save(path)


def _write_workbook(path: Path) -> None:
    """Three valid rows with four links, and one row with malformed MEGA JSON."""
    _save_workbook(
        path,
        _row(
            Stream_title="Single link",
            Stream_MEGALinks=_mega(("https://example.invalid/excel/1", 1024, "[Actor A][Single link].mp4")),
        ),
        _row(
            Stream_title="Multi link",
            Stream_MEGALinks=_mega(
                ("https://example.invalid/excel/2", 2048, "[Actor A][Multi link].mp4"),
                ("https://example.invalid/excel/3", 512, "[Actor A][Multi link].m4a"),
            ),
        ),
        _row(
            Stream_title="Blank dates",
            Stream_Date=None,
            Stream_EnterDate=None,
            Stream_MEGALinks=_mega(("https://example.invalid/excel/4", 4096, "[Actor A][Blank dates].mp4")),
        ),
        _row(Stream_title="Bad mega", Stream_MEGALinks="{not json"),
    )


def _write_duplicate_workbook(path: Path) -> None:
    _save_workbook(
        path,
        _row(Stream_MEGALinks=_mega(("https://example.invalid/duplicate/1", 1024, "[Actor A][Title].mp4"))),
        _row(Stream_MEGALinks=_mega(("https://example.invalid/duplicate/2", 2048, "[Actor A][Title].m4a"))),
    )


def test_excel_import_records_errors_and_is_idempotent(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.chdir(tmp_path)
    RecordTreeApp().init()
    workbook_path = tmp_path / "fixture.xlsx"
    _write_workbook(workbook_path)

    first = RecordTreeApp().import_file(workbook_path)
    second = RecordTreeApp().import_file(workbook_path)

    assert first.status == "completed_with_errors"
    assert first.stats.total_rows == 4
    assert first.stats.inserted_groups == 3
    assert first.stats.inserted_links == 4
    assert first.stats.error_count == 1
    assert first.error_csv_path is not None
    assert first.error_csv_path.exists()
    assert first.extra_columns == ()
    assert first.notes is None

    assert second.status == "completed_with_errors"
    assert second.stats.inserted_groups == 0
    assert second.stats.updated_groups == 0
    assert second.stats.unchanged_groups == 3
    assert second.stats.removed_groups == 0
    assert second.stats.error_count == 1

    conn = connect(tmp_path / "config" / "recordtree.sqlite3")
    try:
        assert conn.execute("SELECT COUNT(*) FROM record_groups").fetchone()[0] == 3
        assert conn.execute("SELECT COUNT(*) FROM download_links WHERE is_deleted = 0").fetchone()[0] == 4
        assert conn.execute("SELECT COUNT(*) FROM import_errors").fetchone()[0] == 2
        assert (
            conn.execute("SELECT status FROM imports WHERE id = ?", (first.import_id,)).fetchone()[0]
            == "completed_with_errors"
        )
    finally:
        conn.close()


def test_excel_import_reports_unknown_columns_but_not_the_telegram_column(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.chdir(tmp_path)
    RecordTreeApp().init()
    workbook_path = tmp_path / "fixture.xlsx"
    _save_workbook(workbook_path, [*_row(), "extra"], headers=[*HEADERS, "Stream_New"])

    result = RecordTreeApp().import_file(workbook_path)

    assert result.status == "completed"
    assert result.extra_columns == ("Stream_New",)
    assert result.notes == "Extra Excel columns ignored: Stream_New"


def test_excel_import_does_not_need_the_telegram_column(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.chdir(tmp_path)
    RecordTreeApp().init()
    workbook_path = tmp_path / "fixture.xlsx"
    index = HEADERS.index("Stream_telegram_Link")
    row = _row()
    _save_workbook(workbook_path, row[:index] + row[index + 1 :], headers=HEADERS[:index] + HEADERS[index + 1 :])

    assert RecordTreeApp().import_file(workbook_path).status == "completed"


def test_excel_import_names_the_missing_columns(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.chdir(tmp_path)
    RecordTreeApp().init()
    workbook_path = tmp_path / "fixture.xlsx"
    headers = ["声优" if header == "Stream_Cv" else header for header in HEADERS if header != "Stream_m4aSize"]
    _save_workbook(workbook_path, headers=headers)

    with pytest.raises(ValidationError, match="Missing required Excel columns: Stream_Cv, Stream_m4aSize$"):
        RecordTreeApp().import_file(workbook_path)


def test_import_file_reports_progress(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.chdir(tmp_path)
    RecordTreeApp().init()
    workbook_path = tmp_path / "fixture.xlsx"
    _write_workbook(workbook_path)
    events: list[tuple[str, int, int | None]] = []

    RecordTreeApp().import_file(
        workbook_path,
        progress_callback=lambda event: events.append((event.phase, event.completed_rows, event.total_rows)),
    )

    assert events == [
        ("Importing", 0, 4),
        ("Reading", 1, 4),
        ("Reading", 2, 4),
        ("Reading", 3, 4),
        ("Reading", 4, 4),
        ("Writing", 5, 7),
        ("Writing", 6, 7),
        ("Writing", 7, 7),
    ]


def test_excel_duplicate_source_keys_merge_links_and_reimport_is_idempotent(
    tmp_path: Path,
    monkeypatch,
) -> None:
    monkeypatch.chdir(tmp_path)
    RecordTreeApp().init()
    workbook_path = tmp_path / "duplicates.xlsx"
    _write_duplicate_workbook(workbook_path)

    first = RecordTreeApp().import_file(workbook_path)
    second = RecordTreeApp().import_file(workbook_path)

    assert first.stats.total_rows == 2
    assert first.stats.inserted_groups == 1
    assert first.stats.inserted_links == 2
    assert first.stats.link_sets_changed == 0

    assert second.stats.total_rows == 2
    assert second.stats.inserted_groups == 0
    assert second.stats.unchanged_groups == 1
    assert second.stats.link_sets_changed == 0
    assert second.stats.inserted_links == 0

    conn = connect(tmp_path / "config" / "recordtree.sqlite3")
    try:
        assert conn.execute("SELECT COUNT(*) FROM record_groups").fetchone()[0] == 1
        assert conn.execute("SELECT COUNT(*) FROM download_links WHERE is_deleted = 0").fetchone()[0] == 2
        assert conn.execute("SELECT COUNT(*) FROM download_links WHERE is_deleted = 1").fetchone()[0] == 0
        notes = conn.execute("SELECT notes FROM imports WHERE id = ?", (first.import_id,)).fetchone()[0]
        assert "Duplicate Excel records merged: 1 source keys, 1 extra rows" in notes
    finally:
        conn.close()


def test_excel_import_maps_every_column_of_the_export(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.chdir(tmp_path)
    RecordTreeApp().init()
    workbook_path = tmp_path / "current.xlsx"
    name = "[Actor A][2026-01-02][Title][2026-01-03]"
    _save_workbook(
        workbook_path,
        _row(
            Stream_EnterDate="2026年1月3日",
            Stream_Remark="remark",
            Stream_Alltitle=name,
            Stream_MEGALinks=_mega(
                ("https://example.invalid/current/1", 2048, f"{name}.mp4"),
                ("https://example.invalid/current/2", 64, f"{name}.M4A\r\n"),
            ),
        ),
    )

    result = RecordTreeApp().import_file(workbook_path)

    assert result.status == "completed"
    detail = RecordTreeApp().info("1")
    assert (detail.actor, detail.title, detail.upload_title, detail.source) == ("Actor A", "Title", name, "Source A")
    assert (detail.delivery_date, detail.entry_date, detail.note) == ("2026-01-02", "2026-01-03", "remark")
    assert detail.size_raw == "video 1.5 GB, audio 512 MB"
    assert detail.size_bytes == 2 * 1024**3
    assert [(link.mega_url, link.size_bytes, link.file_name, link.file_type) for link in detail.links] == [
        ("https://example.invalid/current/1", 2048, f"{name}.mp4", ".mp4"),
        ("https://example.invalid/current/2", 64, f"{name}.M4A", ".m4a"),
    ]
    assert [row.id for row in RecordTreeApp().search_title("46024")] == [1]


@pytest.mark.parametrize(
    ("video", "audio", "size_raw", "size_bytes"),
    [
        ("1.5 KB", "0 MB", "video 1.5 KB, audio 0 MB", 1536),
        ("1.5 KB", None, "video 1.5 KB", 1536),
        (None, "2 KB", "audio 2 KB", 2048),
        ("1.5 KB", "unreadable", "video 1.5 KB, audio unreadable", None),
        (None, None, None, None),
    ],
)
def test_excel_import_combines_video_and_audio_sizes(
    tmp_path: Path,
    monkeypatch,
    video: str | None,
    audio: str | None,
    size_raw: str | None,
    size_bytes: int | None,
) -> None:
    monkeypatch.chdir(tmp_path)
    RecordTreeApp().init()
    workbook_path = tmp_path / "sizes.xlsx"
    _save_workbook(workbook_path, _row(Stream_MovieSize=video, Stream_m4aSize=audio))

    RecordTreeApp().import_file(workbook_path)

    detail = RecordTreeApp().info("1")
    assert (detail.size_raw, detail.size_bytes) == (size_raw, size_bytes)


def test_excel_row_without_a_platform_imports_without_a_source(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.chdir(tmp_path)
    RecordTreeApp().init()
    workbook_path = tmp_path / "platforms.xlsx"
    _save_workbook(
        workbook_path,
        _row(
            Stream_title="No platform",
            Stream_Planform=None,
            Stream_MEGALinks=_mega(("https://example.invalid/platform/1", 1024, "[Actor A][No platform].mp4")),
        ),
    )

    result = RecordTreeApp().import_file(workbook_path)

    assert result.status == "completed"
    app = RecordTreeApp()
    assert app.info("1").source == ""
    assert [(row.title, row.source) for row in app.search_title("No platform")] == [("No platform", "")]
    assert app.search_source("") == []
    assert app.stats().source_count == 0
    config_path = tmp_path / "config" / "config.toml"
    config = config_path.read_text(encoding="utf-8")
    config_path.write_text(config.replace("{actor_safe_name}/", "{source}/"), encoding="utf-8")
    assert app.build_download_plan("1").output_dir == tmp_path / "downloads" / "Unknown Source" / "1"


@pytest.mark.parametrize("field", ["Stream_Cv", "Stream_title", "Stream_Alltitle", "Stream_MEGALinks"])
def test_excel_row_without_a_required_value_is_a_row_error(tmp_path: Path, monkeypatch, field: str) -> None:
    monkeypatch.chdir(tmp_path)
    RecordTreeApp().init()
    workbook_path = tmp_path / "required.xlsx"
    _save_workbook(workbook_path, _row(Stream_title="Kept"), _row(**{field: "  "}))

    result = RecordTreeApp().import_file(workbook_path)

    errors = RecordTreeApp().list_import_errors(result.import_id).items
    assert [(error.row_number, error.error_type) for error in errors] == [(3, "required_field_missing")]
    assert result.stats.inserted_groups == 1


@pytest.mark.parametrize("field", ["Stream_Date", "Stream_EnterDate"])
def test_excel_row_with_an_invalid_date_reports_that_date(tmp_path: Path, monkeypatch, field: str) -> None:
    monkeypatch.chdir(tmp_path)
    RecordTreeApp().init()
    workbook_path = tmp_path / "dates.xlsx"
    _save_workbook(workbook_path, _row(Stream_title="Kept"), _row(**{field: "2026-02-30"}))

    result = RecordTreeApp().import_file(workbook_path)

    errors = RecordTreeApp().list_import_errors(result.import_id).items
    assert [(error.row_number, error.error_type, error.raw_value) for error in errors] == [
        (3, "date_invalid", "2026-02-30")
    ]


def test_workbook_without_valid_rows_leaves_the_library_unchanged(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.chdir(tmp_path)
    RecordTreeApp().init()
    full = tmp_path / "full.xlsx"
    _write_workbook(full)
    RecordTreeApp().import_file(full)
    empty = tmp_path / "empty.xlsx"
    _save_workbook(empty)

    with pytest.raises(ValidationError, match="no valid rows"):
        RecordTreeApp().import_file(empty)

    conn = connect(tmp_path / "config" / "recordtree.sqlite3")
    try:
        assert conn.execute("SELECT COUNT(*) FROM record_groups WHERE is_deleted = 0").fetchone()[0] == 3
        assert conn.execute("SELECT status FROM imports ORDER BY id DESC").fetchone()[0] == "failed"
    finally:
        conn.close()


def test_excel_row_with_an_empty_link_list_imports_without_links(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.chdir(tmp_path)
    RecordTreeApp().init()
    workbook_path = tmp_path / "pending.xlsx"
    _save_workbook(workbook_path, _row(Stream_title="Pending upload", Stream_MEGALinks='{"MEGALinks": []}'))

    result = RecordTreeApp().import_file(workbook_path)

    assert result.status == "completed"
    assert result.stats.error_count == 0
    assert result.stats.inserted_groups == 1
    assert result.stats.inserted_links == 0
    detail = RecordTreeApp().info("1")
    assert detail.title == "Pending upload"
    assert detail.links == []
    assert detail.downloaded == "unknown"


@pytest.mark.parametrize("dimension", ["A1", "A1:L5", "A1:C21"])
def test_rows_outside_the_declared_size_are_imported(tmp_path: Path, monkeypatch, dimension: str) -> None:
    monkeypatch.chdir(tmp_path)
    app = RecordTreeApp()
    app.init()
    rows = [_row(Stream_title=f"Title {index}") for index in range(20)]
    complete, short = tmp_path / "complete.xlsx", tmp_path / "short.xlsx"
    _save_workbook(complete, *rows)
    with zipfile.ZipFile(complete) as source, zipfile.ZipFile(short, "w") as target:
        for name in source.namelist():
            data = source.read(name)
            if name == "xl/worksheets/sheet1.xml":
                data, count = re.subn(rb'<dimension ref="[^"]*"', f'<dimension ref="{dimension}"'.encode(), data)
                assert count == 1
            target.writestr(name, data)
    app.import_file(complete)

    stats = app.import_file(short).stats

    assert (stats.total_rows, stats.unchanged_groups, stats.removed_groups) == (20, 20, 0)
