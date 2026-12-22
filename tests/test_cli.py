from __future__ import annotations

from pathlib import Path

from typer.testing import CliRunner

from recordtree.cli import app
from recordtree.app import RecordTreeApp
from recordtree.db import connect
from recordtree.importer.service import ImportService
from recordtree.models import ActorDownloadResult, ImportRecord, ImportStats, LinkItem
from recordtree.repositories import ImportRepository


def _record(actor: str = "CLI Actor", source: str = "Source") -> ImportRecord:
    return ImportRecord(
        actor_raw=actor,
        delivery_date="2026-01-02",
        title="CLI title",
        entry_date="2026-01-03",
        note=None,
        upload_title="CLI upload",
        duplicate_search_raw=None,
        source_name=source,
        size_raw=None,
        size_bytes=100,
        source_row_number=2,
        links=[LinkItem(1, "https://example.invalid/cli/1", ".mp4", 100, "100 B")],
    )


def _setup_record(tmp_path: Path, monkeypatch, record: ImportRecord | None = None) -> int:
    monkeypatch.chdir(tmp_path)
    RecordTreeApp().init()
    conn = connect(tmp_path / "config" / "recordtree.sqlite3")
    try:
        source = tmp_path / "fixture.xlsx"
        source.write_bytes(b"xlsx placeholder")
        import_id = ImportRepository(conn).create_import(source)
        ImportService(conn).sync(import_id, [record or _record()], ImportStats())
        actor_id = int(conn.execute("SELECT id FROM actors WHERE name = ?", ("CLI Actor",)).fetchone()[0])
        conn.commit()
        return actor_id
    finally:
        conn.close()


def test_cli_init_is_idempotent(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.chdir(tmp_path)
    runner = CliRunner()

    first = runner.invoke(app, ["init"])
    second = runner.invoke(app, ["init"])

    assert first.exit_code == 0
    assert second.exit_code == 0
    assert "RecordTree initialized" in first.output
    assert (tmp_path / "config" / "recordtree.sqlite3").exists()


def test_cli_unsupported_import_extension_returns_exit_code_2(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.chdir(tmp_path)
    source = tmp_path / "fixture.txt"
    source.write_text("not importable", encoding="utf-8")

    result = CliRunner().invoke(app, ["import", str(source)])

    assert result.exit_code == 2
    assert "Unsupported import file extension" in result.output


def test_cli_import_without_path_uses_file_picker(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.chdir(tmp_path)
    source = tmp_path / "picked.txt"
    source.write_text("not importable", encoding="utf-8")
    monkeypatch.setattr("recordtree.cli._open_file_dialog", lambda: str(source))

    result = CliRunner().invoke(app, ["import"])

    assert result.exit_code == 2
    assert "Unsupported import file extension: .txt" in result.output


def test_cli_import_without_picker_prompts_for_full_path(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.chdir(tmp_path)
    source = tmp_path / "typed.txt"
    source.write_text("not importable", encoding="utf-8")
    monkeypatch.setattr("recordtree.cli._open_file_dialog", lambda: None)

    result = CliRunner().invoke(app, ["import"], input=f'"{source}"\n')

    assert result.exit_code == 2
    assert "Full path of the file to import" in result.output
    assert "Unsupported import file extension: .txt" in result.output


def test_cli_import_cancelled_picker_returns_exit_code_2(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.chdir(tmp_path)
    monkeypatch.setattr("recordtree.cli._open_file_dialog", lambda: "")

    result = CliRunner().invoke(app, ["import"])

    assert result.exit_code == 2
    assert "No import file selected" in result.output


def test_cli_missing_info_target_returns_exit_code_3(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.chdir(tmp_path)
    runner = CliRunner()
    assert runner.invoke(app, ["init"]).exit_code == 0

    result = runner.invoke(app, ["info", "999999"])

    assert result.exit_code == 3
    assert "Record not found" in result.output


def test_cli_search_limit_below_one_returns_exit_code_2(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.chdir(tmp_path)
    runner = CliRunner()
    assert runner.invoke(app, ["init"]).exit_code == 0

    result = runner.invoke(app, ["search-actor", "actor", "--limit", "0"])

    assert result.exit_code == 2
    assert "Limit must be at least 1" in result.output


def test_cli_search_actor_lists_actor_ids(tmp_path: Path, monkeypatch) -> None:
    actor_id = _setup_record(tmp_path, monkeypatch)

    result = CliRunner().invoke(app, ["search-actor", "cli"])

    assert result.exit_code == 0
    assert "Actor search" in result.output
    assert str(actor_id) in result.output
    assert "CLI Actor" in result.output
    assert "CLI title" not in result.output


def test_cli_actor_records_lists_records_by_actor_id(tmp_path: Path, monkeypatch) -> None:
    actor_id = _setup_record(tmp_path, monkeypatch)

    result = CliRunner().invoke(app, ["actor-records", str(actor_id)])

    assert result.exit_code == 0
    assert "Actor records" in result.output


def test_cli_download_requires_record_or_actor(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.chdir(tmp_path)
    runner = CliRunner()
    assert runner.invoke(app, ["init"]).exit_code == 0

    result = runner.invoke(app, ["download"])

    assert result.exit_code == 2
    assert "download requires a record id or --actor" in result.output


def test_cli_list_undownload_alias_accepts_actor_id(tmp_path: Path, monkeypatch) -> None:
    actor_id = _setup_record(tmp_path, monkeypatch)

    result = CliRunner().invoke(app, ["list-undownload", "--actor-id", str(actor_id)])

    assert result.exit_code == 0
    assert "Undownloaded records" in result.output


def test_cli_shows_a_dash_for_a_missing_source(tmp_path: Path, monkeypatch) -> None:
    _setup_record(tmp_path, monkeypatch, _record(source=""))

    result = CliRunner().invoke(app, ["info", "1"])

    assert result.exit_code == 0
    source_row = next(line for line in result.output.splitlines() if " source " in line)
    assert source_row.strip("│ ").split("│")[-1].strip() == "-"


def test_cli_download_accepts_single_dash_actor(monkeypatch) -> None:
    monkeypatch.setattr(
        RecordTreeApp,
        "download_actor",
        lambda self, actor_id, **_kwargs: ActorDownloadResult(
            actor_id=actor_id,
            selected_count=0,
            results=[],
            message=f"No undownloaded records found for actor id {actor_id}.",
        ),
    )

    result = CliRunner().invoke(app, ["download", "-actor", "7", "--yes"])

    assert result.exit_code == 0
    assert "No undownloaded records found for actor id 7" in result.output


def test_cli_download_record_and_actor_are_mutually_exclusive(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.chdir(tmp_path)
    runner = CliRunner()
    assert runner.invoke(app, ["init"]).exit_code == 0

    result = runner.invoke(app, ["download", "123", "--actor", "7"])

    assert result.exit_code == 2
    assert "Use either a record id or --actor, not both" in result.output
