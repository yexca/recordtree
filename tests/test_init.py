from __future__ import annotations

from pathlib import Path
import sqlite3

import pytest

from recordtree.app import RecordTreeApp
from recordtree.config import ensure_config, load_config, resolve_path, save_config
from recordtree.db import SCHEMA_VERSION, connect
from recordtree.exceptions import ConfigError


EXPECTED_TABLES = {
    "schema_meta",
    "record_groups",
    "actors",
    "record_group_actors",
    "sources",
    "record_group_sources",
    "download_links",
    "imports",
    "import_errors",
    "downloads",
    "download_items",
}

EXPECTED_INDEXES = {
    "idx_record_groups_source_key",
    "idx_record_groups_delivery_date",
    "idx_record_groups_entry_date",
    "idx_record_groups_deleted",
    "idx_actors_normalized",
    "idx_sources_normalized",
    "idx_links_group_active",
    "idx_links_file_type",
    "idx_download_items_link_status",
}


def test_init_creates_paths_and_is_idempotent(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.chdir(tmp_path)

    first = RecordTreeApp().init()
    config_text = first.config_path.read_text(encoding="utf-8")
    second = RecordTreeApp().init()

    assert first.config_path == tmp_path / "config" / "config.toml"
    assert first.database_path == tmp_path / "config" / "recordtree.sqlite3"
    assert first.downloads_dir == tmp_path / "downloads"
    assert first.logs_dir == tmp_path / "config" / "logs"
    assert first.cache_dir == tmp_path / "cache"
    assert first.schema_version == "3"
    assert second.schema_version == "3"
    assert first.config_path.read_text(encoding="utf-8") == config_text
    assert first.database_path.exists()
    assert first.downloads_dir.is_dir()
    assert first.logs_dir.is_dir()
    assert first.cache_dir.is_dir()


def test_init_schema_tables_indexes_and_foreign_keys(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.chdir(tmp_path)
    result = RecordTreeApp().init()

    conn = connect(result.database_path)
    try:
        tables = {
            row["name"]
            for row in conn.execute(
                "SELECT name FROM sqlite_master WHERE type = 'table'"
            ).fetchall()
        }
        indexes = {
            row["name"]
            for row in conn.execute(
                "SELECT name FROM sqlite_master WHERE type = 'index'"
            ).fetchall()
        }
        schema_version = conn.execute(
            "SELECT value FROM schema_meta WHERE key = 'schema_version'"
        ).fetchone()
        foreign_keys = conn.execute("PRAGMA foreign_keys").fetchone()[0]
    finally:
        conn.close()

    assert EXPECTED_TABLES <= tables
    assert EXPECTED_INDEXES <= indexes
    assert schema_version["value"] == "3"
    assert foreign_keys == 1


def test_database_from_an_unsupported_schema_is_rejected(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.chdir(tmp_path)
    database = tmp_path / "config" / "recordtree.sqlite3"
    database.parent.mkdir()
    conn = sqlite3.connect(database)
    conn.executescript(
        """
        CREATE TABLE schema_meta (key TEXT PRIMARY KEY, value TEXT NOT NULL, updated_at TEXT NOT NULL);
        INSERT INTO schema_meta VALUES ('schema_version', '2', '2026-01-01');
        CREATE TABLE record_groups (id INTEGER PRIMARY KEY, source_type TEXT NOT NULL);
        """
    )
    conn.close()

    with pytest.raises(ConfigError, match="schema version 2"):
        RecordTreeApp().init()
    with pytest.raises(ConfigError, match="schema version 2"):
        RecordTreeApp().stats()


def test_ensure_config_does_not_overwrite_existing_file(tmp_path: Path) -> None:
    config_path = tmp_path / "config" / "config.toml"
    config_path.parent.mkdir()
    config_path.write_text("[paths]\ndatabase = \"custom.sqlite3\"\n", encoding="utf-8")

    ensure_config(config_path)

    assert config_path.read_text(encoding="utf-8") == "[paths]\ndatabase = \"custom.sqlite3\"\n"


@pytest.mark.parametrize("has_record_groups", [True, False])
def test_newer_database_is_rejected_without_changing_its_version_or_data(tmp_path: Path, monkeypatch, has_record_groups) -> None:
    monkeypatch.chdir(tmp_path)
    result = RecordTreeApp().init()
    future_version = str(SCHEMA_VERSION + 1)
    conn = connect(result.database_path)
    try:
        conn.execute("UPDATE schema_meta SET value = ? WHERE key = 'schema_version'", (future_version,))
        conn.execute("INSERT INTO actors (name, name_normalized) VALUES ('Synthetic Actor', 'synthetic actor')")
        if not has_record_groups:
            conn.execute("DROP TABLE record_groups")
        conn.commit()
        for operation in (RecordTreeApp().init, RecordTreeApp().stats):
            with pytest.raises(ConfigError, match="newer than supported"):
                operation()
        assert conn.execute("SELECT value FROM schema_meta WHERE key = 'schema_version'").fetchone()[0] == future_version
        assert conn.execute("SELECT name FROM actors").fetchone()[0] == "Synthetic Actor"
    finally:
        conn.close()


def test_load_config_uses_defaults_for_missing_sections(tmp_path: Path, monkeypatch) -> None:
    monkeypatch.chdir(tmp_path)
    config_path = ensure_config(Path("config/config.toml"))

    loaded = load_config(config_path)

    assert loaded.database_path == tmp_path / "config" / "recordtree.sqlite3"
    assert loaded.downloads_dir == tmp_path / "downloads"
    assert loaded.logs_dir == tmp_path / "config" / "logs"
    assert loaded.cache_dir == tmp_path / "cache"
    assert loaded.safety_margin_percent == 5
    assert loaded.safety_margin_min_mb == 10240
    assert loaded.include_par2_by_default is False
    assert loaded.max_concurrent_downloads == 2
    assert loaded.folder_template == "{actor_safe_name}/{record_group_id}"


def test_resolve_path_keeps_absolute_paths(tmp_path: Path) -> None:
    absolute = tmp_path / "custom.sqlite3"

    assert resolve_path(Path.cwd(), str(absolute)) == absolute


def test_download_concurrency_defaults_when_missing_from_existing_config(tmp_path: Path) -> None:
    config_path = tmp_path / "existing.toml"
    contents = '[download]\nsafety_margin_percent = 7\nfolder_template = "{record_group_id}"\n'
    config_path.write_text(contents, encoding="utf-8")

    loaded = load_config(config_path)

    assert loaded.max_concurrent_downloads == 2
    assert loaded.safety_margin_percent == 7
    assert loaded.folder_template == "{record_group_id}"
    assert config_path.read_text(encoding="utf-8") == contents


@pytest.mark.parametrize("limit", [1, 8])
def test_download_concurrency_config_round_trip(tmp_path: Path, limit: int) -> None:
    config_path = tmp_path / "settings.toml"
    config_path.write_text(f"[download]\nmax_concurrent_downloads = {limit}\n", encoding="utf-8")

    loaded = load_config(config_path)
    save_config(config_path, loaded)

    assert load_config(config_path).max_concurrent_downloads == limit


@pytest.mark.parametrize("value", ["0", "9", "-1", "1.5", "true", '"2"'])
def test_download_concurrency_rejects_invalid_config_values(tmp_path: Path, value: str) -> None:
    config_path = tmp_path / "invalid.toml"
    config_path.write_text(f"[download]\nmax_concurrent_downloads = {value}\n", encoding="utf-8")

    with pytest.raises(ConfigError, match="integer from 1 to 8"):
        load_config(config_path)
