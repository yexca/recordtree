from __future__ import annotations

from dataclasses import dataclass, replace
import io
import json
from pathlib import Path
import threading
import time
from unittest.mock import Mock

import httpx2
from openpyxl import Workbook
import pytest

from recordtree.app import RecordTreeApp
from recordtree.db import connect
from recordtree.importer.service import ImportService
from recordtree.models import ActorDownloadResult, DownloadExecutionResult, ImportRecord, ImportStats, LinkItem, MegaCommandResult, MegaLoginStatus
from recordtree.repositories import ImportRepository, utc_now_sql
from recordtree.web.api import app
from recordtree.web.jobs import MAX_JOB_EVENTS, MAX_OUTPUT_TAIL_CHARS, JobManager
from recordtree.web.serializers import to_json_safe

pytestmark = pytest.mark.anyio
XLSX_MEDIA_TYPE = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"


@pytest.fixture
def anyio_backend() -> str:
    return "asyncio"


@dataclass(frozen=True)
class _NestedPathPayload:
    path: Path
    values: set[str]


def _record() -> ImportRecord:
    return ImportRecord(
        actor_raw="API Actor",
        delivery_date="2026-01-02",
        title="API ASMR title",
        entry_date="2026-01-03",
        note="api note",
        upload_title="API upload",
        duplicate_search_raw="API ASMR upload",
        source_name="niconico",
        size_raw=None,
        size_bytes=600,
        source_row_number=2,
        links=[
            LinkItem(1, "https://example.invalid/api/1", ".mp4", 100, "100 B"),
            LinkItem(2, "https://example.invalid/api/2", ".m4a", 200, "200 B"),
            LinkItem(3, "https://example.invalid/api/3", ".par2", 300, "300 B"),
        ],
    )


def _setup_record(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> int:
    monkeypatch.chdir(tmp_path)
    RecordTreeApp().init()
    conn = connect(tmp_path / "config" / "recordtree.sqlite3")
    try:
        source = tmp_path / "fixture.xlsx"
        source.write_bytes(b"xlsx placeholder")
        import_id = ImportRepository(conn).create_import(source)
        ImportService(conn).sync(import_id, [_record()], ImportStats())
        group_id = int(conn.execute("SELECT id FROM record_groups").fetchone()[0])
        first_link_id = int(
            conn.execute(
                "SELECT id FROM download_links WHERE mega_url = ?",
                ("https://example.invalid/api/1",),
            ).fetchone()[0]
        )
        _insert_download(conn, group_id, first_link_id, "completed")
        conn.commit()
        return group_id
    finally:
        conn.close()


def _insert_download(conn, group_id: int, link_id: int, status: str) -> None:
    cursor = conn.execute(
        f"""
        INSERT INTO downloads (
            record_group_id, requested_at, output_dir, selected_bytes,
            free_bytes_before, status, mega_exit_code, message
        )
        VALUES (?, {utc_now_sql()}, '', 0, NULL, ?, NULL, NULL)
        """,
        (group_id, status),
    )
    conn.execute(
        f"""
        INSERT INTO download_items (
            download_id, link_id, status, started_at, finished_at, mega_exit_code, message
        )
        VALUES (?, ?, ?, {utc_now_sql()}, {utc_now_sql()}, 0, NULL)
        """,
        (int(cursor.lastrowid), link_id, status),
    )


async def test_health_and_init_endpoints(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.chdir(tmp_path)
    async with _test_client() as client:
        response = await client.get("/api/health")
        assert response.json() == {"status": "ok"}

        response = await client.post("/api/init")

    assert response.status_code == 200
    payload = response.json()
    assert payload["schema_version"] == "3"
    assert Path(payload["database_path"]) == tmp_path / "config" / "recordtree.sqlite3"
    assert (tmp_path / "config" / "recordtree.sqlite3").exists()


async def test_web_lifespan_initializes_database(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.chdir(tmp_path)

    async with app.router.lifespan_context(app):
        assert (tmp_path / "config" / "recordtree.sqlite3").exists()


async def test_actor_favorites_filter_and_pin_actor_page(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    _setup_record(tmp_path, monkeypatch)
    conn = connect(tmp_path / "config" / "recordtree.sqlite3")
    try:
        import_id = ImportRepository(conn).create_import(tmp_path / "fixture.xlsx")
        others = [
            replace(
                _record(),
                actor_raw=name,
                title=f"Other title {index}",
                links=[LinkItem(1, f"https://example.invalid/other/{index}", ".mp4", 100, "100 B")],
            )
            for index, name in enumerate(["Alpha Actor", "Zeta Actor"], start=1)
        ]
        ImportService(conn).sync(import_id, [_record(), *others], ImportStats())
        conn.commit()
    finally:
        conn.close()

    async with _test_client() as client:
        page = (await client.get("/api/actors/page")).json()
        names = [item["name"] for item in page["items"]]
        assert names == ["Alpha Actor", "API Actor", "Zeta Actor"]
        assert page["favorite_total"] == 0
        zeta_id = page["items"][2]["id"]

        liked = (await client.put(f"/api/actors/{zeta_id}/favorite")).json()
        assert liked["is_favorite"] is True
        assert (await client.put(f"/api/actors/{zeta_id}/favorite")).status_code == 200

        pinned = (await client.get("/api/actors/page", params={"favorites_first": True})).json()
        assert [item["name"] for item in pinned["items"]] == ["Zeta Actor", "Alpha Actor", "API Actor"]
        assert pinned["favorite_total"] == 1

        only = (await client.get("/api/actors/page", params={"favorites_only": True})).json()
        assert only["total"] == 1
        assert [item["name"] for item in only["items"]] == ["Zeta Actor"]

        by_name_desc = (await client.get("/api/actors/page", params={"sort": "name_desc"})).json()
        assert [item["name"] for item in by_name_desc["items"]] == ["Zeta Actor", "API Actor", "Alpha Actor"]
        assert (await client.get("/api/actors/page", params={"sort": "bogus"})).status_code == 400

        assert (await client.get(f"/api/actors/{zeta_id}")).json()["is_favorite"] is True
        unliked = (await client.delete(f"/api/actors/{zeta_id}/favorite")).json()
        assert unliked["is_favorite"] is False
        assert (await client.get("/api/actors/page", params={"favorites_only": True})).json()["total"] == 0
        assert (await client.put("/api/actors/9999/favorite")).status_code == 404


async def test_search_detail_stats_and_download_plan_endpoints(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    group_id = _setup_record(tmp_path, monkeypatch)
    async with _test_client() as client:
        actors = (await client.get("/api/actors", params={"query": "api"})).json()
        assert actors[0]["name"] == "API Actor"
        assert actors[0]["record_count"] == 1

        actor_page = (await client.get("/api/actors/page", params={"query": "api", "page": 1, "page_size": 10})).json()
        assert actor_page["total"] == 1
        assert actor_page["items"][0]["name"] == "API Actor"
        assert actor_page["items"][0]["undownloaded_count"] == 0

        actor_counts = (
            await client.get(
                "/api/actors/undownloaded-counts",
                params={"ids": str(actor_page["items"][0]["id"])},
            )
        ).json()
        assert actor_counts[str(actor_page["items"][0]["id"])] == 1

        actor_detail = (await client.get(f"/api/actors/{actors[0]['id']}")).json()
        assert actor_detail == actors[0]

        actor_records = (await client.get(f"/api/actors/{actors[0]['id']}/records")).json()
        assert actor_records[0]["id"] == group_id

        actor_record_page = (await client.get("/api/records", params={"actor_id": actors[0]["id"]})).json()
        assert [item["id"] for item in actor_record_page["items"]] == [group_id]
        actor_status_counts = (await client.get("/api/records/status-counts", params={"actor_id": actors[0]["id"]})).json()
        assert actor_status_counts["total"] == 1

        platforms = (await client.get("/api/platforms", params={"query": "nico"})).json()
        assert platforms[0]["name"] == "niconico"
        assert platforms[0]["record_count"] == 1

        platform_page = (await client.get("/api/platforms/page", params={"query": "nico", "page": 1, "page_size": 10})).json()
        assert platform_page["total"] == 1
        assert platform_page["items"][0]["name"] == "niconico"
        assert platform_page["items"][0]["undownloaded_count"] == 0

        platform_counts = (
            await client.get(
                "/api/platforms/undownloaded-counts",
                params={"ids": str(platform_page["items"][0]["id"])},
            )
        ).json()
        assert platform_counts[str(platform_page["items"][0]["id"])] == 1

        platform_detail = (await client.get(f"/api/platforms/{platforms[0]['id']}")).json()
        assert platform_detail == platforms[0]

        platform_records = (await client.get(f"/api/platforms/{platforms[0]['id']}/records")).json()
        assert platform_records[0]["id"] == group_id

        assert (await client.get("/api/records/search/title", params={"query": "asmr"})).json()[0]["id"] == group_id
        assert (await client.get("/api/records/search/source", params={"query": "nico"})).json()[0]["id"] == group_id
        assert (
            await client.get(
                "/api/records/search/date",
                params={"from": "2026-01-01", "to": "2026-01-31"},
            )
        ).json()[0]["id"] == group_id
        assert (await client.get("/api/records/undownloaded")).json()[0]["id"] == group_id

        record_page = (
            await client.get(
                "/api/records",
                params={
                    "title": "asmr",
                    "actor": "api",
                    "source": "nico",
                    "date_from": "2026-01-01",
                    "date_to": "2026-01-31",
                    "downloaded": "partial",
                    "file_type": "m4a",
                    "only_undownloaded": True,
                    "page": 1,
                    "page_size": 25,
                },
            )
        ).json()
        assert record_page["total"] == 1
        assert record_page["total_pages"] == 1
        assert record_page["page"] == 1
        assert record_page["page_size"] == 25
        assert record_page["items"][0]["id"] == group_id

        id_page = (await client.get("/api/records", params={"record_id": group_id})).json()
        assert id_page["total"] == 1
        assert id_page["items"][0]["id"] == group_id

        for sort in ("delivered_asc", "size_desc", "id_asc", "title_desc"):
            sorted_page = (await client.get("/api/records", params={"sort": sort})).json()
            assert sorted_page["items"][0]["id"] == group_id

        counts = (await client.get("/api/records/status-counts", params={"title": "asmr"})).json()
        assert counts == {"total": 1, "all": 0, "partial": 1, "none": 0, "unknown": 0, "pending": 1}
        empty_counts = (await client.get("/api/records/status-counts", params={"title": "missing"})).json()
        assert empty_counts["total"] == 0
        assert empty_counts["pending"] == 0

        detail = (await client.get(f"/api/records/{group_id}")).json()
        assert detail["downloaded"] == "partial"
        assert len(detail["links"]) == 3

        stats = (await client.get("/api/stats")).json()
        assert stats["total_record_groups"] == 1
        assert stats["downloaded_partial"] == 1

        plan = (
            await client.post(
                f"/api/records/{group_id}/download-plan",
                json={"types": ["mp4", "m4a"], "only_undownloaded": True},
            )
        ).json()
    assert plan["record_group_id"] == group_id
    assert plan["output_dir"].endswith(f"downloads\\API Actor\\{group_id}") or plan["output_dir"].endswith(
        f"downloads/API Actor/{group_id}"
    )
    assert [link["file_type"] for link in plan["selected_links"]] == [".m4a"]
    assert plan["type_filter"] == [".m4a", ".mp4"]


async def test_settings_endpoints_read_and_update_download_defaults(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    _setup_record(tmp_path, monkeypatch)

    async with _test_client() as client:
        current = (await client.get("/api/settings")).json()
        assert current["download"]["folder_template"] == "{actor_safe_name}/{record_group_id}"
        assert current["download"]["minimum_free_space_mb"] == 10240
        assert current["download"]["max_concurrent_downloads"] == 2
        assert "title_safe" in current["variables"]

        updated = (
            await client.put(
                "/api/settings",
                json={
                    "download": {
                        "folder_template": "/{source}//{actor_safe_name}/{record_group_id}/",
                        "safety_margin_percent": 7,
                        "minimum_free_space_mb": 2048,
                        "include_par2_by_default": True,
                        "max_concurrent_downloads": 8,
                    },
                },
            )
        ).json()
        assert updated["download"]["folder_template"] == "{source}/{actor_safe_name}/{record_group_id}"
        assert updated["download"]["safety_margin_percent"] == 7
        assert updated["download"]["minimum_free_space_mb"] == 2048
        assert updated["download"]["include_par2_by_default"] is True
        assert updated["download"]["max_concurrent_downloads"] == 8
        assert RecordTreeApp().download_concurrency() == 8
        assert (await client.get("/api/settings")).json()["download"]["max_concurrent_downloads"] == 8


@pytest.mark.parametrize("limit", [0, 9, -1, 1.5, True, "2", None])
async def test_settings_reject_invalid_download_concurrency_without_saving(tmp_path: Path, monkeypatch, limit) -> None:
    _setup_record(tmp_path, monkeypatch)
    config_path = tmp_path / "config" / "config.toml"
    contents = config_path.read_text(encoding="utf-8")
    async with _test_client() as client:
        current = (await client.get("/api/settings")).json()
        current["download"]["max_concurrent_downloads"] = limit
        response = await client.put("/api/settings", json={"download": current["download"]})
    assert response.status_code == 422
    assert config_path.read_text(encoding="utf-8") == contents


@pytest.mark.parametrize("kind", ["record", "actor", "resume"])
async def test_download_endpoints_use_configured_limit_and_settings_start_waiting_jobs(tmp_path: Path, monkeypatch, kind: str) -> None:
    _setup_record(tmp_path, monkeypatch)
    service = RecordTreeApp()
    download_settings = service.web_settings()["download"]
    download_settings["max_concurrent_downloads"] = 1
    service.update_web_settings(**download_settings)

    manager = JobManager()
    monkeypatch.setattr("recordtree.web.api.job_manager", manager)
    configure = Mock(wraps=manager.set_download_concurrency)
    monkeypatch.setattr(manager, "set_download_concurrency", configure)
    started = [threading.Event(), threading.Event()]
    finish = threading.Event()
    counter_lock = threading.Lock()
    calls = 0

    def download(_self, **_kwargs):
        nonlocal calls
        with counter_lock:
            index = calls
            calls += 1
        started[index].set()
        assert finish.wait(timeout=15)
        return DownloadExecutionResult(index, 1, "completed", 1, 0, tmp_path)

    def download_actor(self, **kwargs):
        return ActorDownloadResult(1, 1, [download(self, **kwargs)])

    monkeypatch.setattr(RecordTreeApp, "download", download)
    monkeypatch.setattr(RecordTreeApp, "download_actor", download_actor)
    monkeypatch.setattr(RecordTreeApp, "get_download_resume_request", lambda _self, _id: {"record_id_or_key": "1"})
    endpoint, body = {
        "record": ("/api/downloads", {"record_id_or_key": "1"}),
        "actor": ("/api/downloads/actor", {"actor_id": 1}),
        "resume": ("/api/downloads/1/resume", None),
    }[kind]
    try:
        async with _test_client() as client:
            first = await client.post(endpoint, json=body)
            assert first.status_code == 200
            assert started[0].wait(timeout=5)
            second = await client.post(endpoint, json=body)
            assert second.status_code == 200
            configure.assert_called_with(1)
            assert manager.get(second.json()["job_id"]).status == "queued"

            download_settings["max_concurrent_downloads"] = 8
            response = await client.put("/api/settings", json={"download": download_settings})
            assert response.status_code == 200
            assert response.json()["download"]["max_concurrent_downloads"] == 8
            configure.assert_called_with(8)
            assert started[1].wait(timeout=5)
            assert manager.get(first.json()["job_id"]).status == "running"
    finally:
        finish.set()
        manager.shutdown()


async def test_maintenance_endpoints_report_and_run_safe_actions(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    _setup_record(tmp_path, monkeypatch)
    monkeypatch.setattr("recordtree.mega.resolve_executable", lambda configured: configured)
    monkeypatch.setattr(
        "recordtree.mega.check_login",
        lambda _whoami: MegaLoginStatus(True, 0, "Account: test"),
    )

    async with _test_client() as client:
        summary = (await client.get("/api/maintenance/summary")).json()
        assert summary["ok"] is True
        assert {check["name"] for check in summary["checks"]} >= {"config", "database", "schema", "downloads_dir", "logs_dir", "cache_dir"}
        assert summary["stats"]["total_record_groups"] == 1
        assert summary["database_size_bytes"] > 0
        assert summary["latest_backup"] is None

        backup = (await client.post("/api/maintenance/backup")).json()
        assert Path(backup["path"]).exists()
        assert backup["size_bytes"] > 0
        backup_name = Path(backup["path"]).name

        backups = (await client.get("/api/maintenance/backups")).json()
        assert backups[0]["path"] == backup["path"]

        downloaded = await client.get(f"/api/maintenance/backups/{backup_name}")
        assert downloaded.status_code == 200
        assert downloaded.content.startswith(b"SQLite format 3")

        integrity = (await client.post("/api/maintenance/integrity-check")).json()
        assert integrity["ok"] is True
        assert integrity["quick_check"] == "ok"
        assert integrity["foreign_key_violations"] == 0

        orphans = (await client.get("/api/maintenance/orphans")).json()
        assert orphans["ok"] is True
        assert orphans["links_without_record"] == 0

        analyze = (await client.post("/api/maintenance/analyze")).json()
        assert analyze["ok"] is True
        assert "refreshed" in analyze["message"]

        vacuum = (await client.post("/api/maintenance/vacuum")).json()
        assert vacuum["ok"] is True
        assert "vacuum" in vacuum["message"].casefold()

        bad_backup = await client.get("/api/maintenance/backups/../config/recordtree.sqlite3")
        assert bad_backup.status_code in {400, 404}


async def test_api_maps_project_errors_to_http_responses(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    _setup_record(tmp_path, monkeypatch)
    async with _test_client() as client:
        bad_limit = await client.get("/api/actors", params={"query": "api", "limit": 0})
        assert bad_limit.status_code == 400
        assert bad_limit.json()["error"] == "ValidationError"

        missing = await client.get("/api/records/999999")
        assert missing.status_code == 404
        assert missing.json()["error"] == "NotFoundError"

        bad_date = await client.get("/api/records/search/date")
        assert bad_date.status_code == 400
        assert bad_date.json()["error"] == "ValidationError"

        bad_page = await client.get("/api/records", params={"page": 0})
        assert bad_page.status_code == 400
        assert bad_page.json()["error"] == "ValidationError"

        bad_sort = await client.get("/api/records", params={"sort": "rg.id; DROP TABLE"})
        assert bad_sort.status_code == 400
        assert bad_sort.json()["error"] == "ValidationError"


async def test_import_upload_creates_background_job_and_reports_result(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.chdir(tmp_path)
    RecordTreeApp().init()

    async with _test_client() as client:
        response = await client.post(
            "/api/imports",
            files={"file": ("../unsafe fixture.xlsx", _workbook_bytes(), XLSX_MEDIA_TYPE)},
        )

        assert response.status_code == 200
        created = response.json()
        assert created["status"] in {"queued", "running", "completed"}
        job_id = created["job_id"]

        job = await _wait_for_job(client, job_id)
        assert job["status"] == "completed"
        assert job["progress"]["phase"] == "Writing"
        assert job["progress"]["completed_rows"] == job["progress"]["total_rows"] == 2
        assert job["result"]["import_id"] >= 1
        assert job["result"]["status"] == "completed"
        assert job["result"]["stats"]["inserted_groups"] == 1
        assert (await client.get("/api/records/1")).json()["source"] == ""
        assert Path(job["result"]["source_path"]).parent == (tmp_path / "cache" / "uploads").resolve()
        assert ".." not in Path(job["result"]["source_path"]).name

        events = await client.get(f"/api/jobs/{job_id}/events")
        assert events.status_code == 200
        assert "event: completed" in events.text


async def test_import_upload_rejects_unsupported_extension_before_saving(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.chdir(tmp_path)
    async with _test_client() as client:
        response = await client.post(
            "/api/imports",
            files={"file": ("notes.txt", b"not importable", "text/plain")},
        )

    assert response.status_code == 400
    assert response.json()["error"] == "ValidationError"
    assert "Unsupported import file extension" in response.json()["detail"]
    assert not (tmp_path / "cache" / "uploads").exists()


async def test_import_history_detail_and_errors_endpoints(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.chdir(tmp_path)
    RecordTreeApp().init()
    conn = connect(tmp_path / "config" / "recordtree.sqlite3")
    try:
        source = tmp_path / "history.xlsx"
        source.write_bytes(b"xlsx")
        repo = ImportRepository(conn)
        import_id = repo.create_import(source)
        repo.add_import_error(import_id, 7, "source-key", "BadRow", "broken row", "{bad}")
        repo.fail_import(import_id, "failed for test")
        conn.commit()
    finally:
        conn.close()

    async with _test_client() as client:
        page = (await client.get("/api/imports", params={"status": "failed"})).json()
        assert page["total"] == 1
        assert page["items"][0]["id"] == import_id
        assert page["items"][0]["source_file_name"] == "history.xlsx"
        assert page["items"][0]["status"] == "failed"

        detail = (await client.get(f"/api/imports/{import_id}")).json()
        assert detail["id"] == import_id
        assert detail["notes"] == "failed for test"

        errors = (await client.get(f"/api/imports/{import_id}/errors")).json()
        assert errors["total"] == 1
        assert errors["items"][0]["row_number"] == 7
        assert errors["items"][0]["error_type"] == "BadRow"

        missing = await client.get("/api/imports/999/errors")
        assert missing.status_code == 404


async def test_import_job_reports_failed_status_for_bad_source(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.chdir(tmp_path)
    RecordTreeApp().init()
    async with _test_client() as client:
        response = await client.post(
            "/api/imports",
            files={"file": ("broken.xlsx", b"not a workbook", XLSX_MEDIA_TYPE)},
        )

        assert response.status_code == 200
        job = await _wait_for_job(client, response.json()["job_id"])
    assert job["status"] == "failed"
    assert job["finished_at"] is not None
    assert job["error"]
    assert any(event["type"] == "failed" for event in job["events"])


async def test_download_job_records_output_chunks(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    group_id = _setup_record(tmp_path, monkeypatch)
    monkeypatch.setattr("recordtree.mega.resolve_executable", lambda configured: configured)
    monkeypatch.setattr(
        "recordtree.mega.check_login",
        lambda _whoami: MegaLoginStatus(True, 0, "Account: test"),
    )

    def fake_download(
        _mega_get: str,
        _url: str,
        _output_dir: Path,
        output_callback=None,
    ) -> MegaCommandResult:
        assert output_callback is not None
        output_callback("downloading ")
        output_callback("100%\n")
        return MegaCommandResult(0, "downloading 100%\n", "")

    monkeypatch.setattr("recordtree.mega.download_link", fake_download)

    async with _test_client() as client:
        response = await client.post(
            "/api/downloads",
            json={
                "record_id_or_key": str(group_id),
                "types": "m4a",
                "include_par2": False,
                "only_undownloaded": True,
            },
        )

        assert response.status_code == 200
        job = await _wait_for_job(client, response.json()["job_id"])
        assert job["kind"] == "download"
        assert job["status"] == "completed"
        assert job["target"] == {"record_id_or_key": str(group_id)}
        assert job["result"]["status"] == "completed"
        assert job["result"]["completed"] == 1
        assert [
            event["data"]["chunk"]
            for event in job["events"]
            if event["type"] == "output"
        ] == ["downloading ", "100%\n"]
        assert job["output_tail"] == "downloading 100%\n"
        summaries = (await client.get("/api/jobs")).json()
        summary = next(item for item in summaries if item["id"] == job["id"])
        assert summary["events"] == []
        assert summary["output_tail"] == job["output_tail"]
        detail = (await client.get(f"/api/downloads/{job['result']['download_id']}")).json()
        assert detail["log_path"]
        log = (await client.get(f"/api/downloads/{job['result']['download_id']}/log")).json()
        assert log["text"] == "downloading 100%\n"

        events = await client.get(f"/api/jobs/{response.json()['job_id']}/events")
        assert "event: output" in events.text
        assert "100%" in events.text


async def test_large_download_output_keeps_full_disk_log_and_bounded_live_history(tmp_path: Path, monkeypatch) -> None:
    group_id = _setup_record(tmp_path, monkeypatch)
    monkeypatch.setattr("recordtree.mega.resolve_executable", lambda configured: configured)
    monkeypatch.setattr("recordtree.mega.check_login", lambda _whoami: MegaLoginStatus(True, 0, "Synthetic account"))
    output = "start\n" + "x" * (4096 * 300) + "\nfinished\n"

    def fake_download(_mega_get, _url, _output_dir, output_callback=None):
        output_callback(output)
        return MegaCommandResult(0, "ok", "")

    monkeypatch.setattr("recordtree.mega.download_link", fake_download)
    async with _test_client() as client:
        response = await client.post("/api/downloads", json={"record_id_or_key": str(group_id), "types": "m4a"})
        job = await _wait_for_job(client, response.json()["job_id"])
        assert job["status"] == "completed"
        assert len(job["events"]) <= MAX_JOB_EVENTS
        assert job["output_tail"] == output[-MAX_OUTPUT_TAIL_CHARS:]
        log = (await client.get(f"/api/downloads/{job['result']['download_id']}/log")).json()
        assert log["text"] == output


async def test_missing_job_event_stream_returns_not_found() -> None:
    async with _test_client() as client:
        response = await client.get("/api/jobs/missing-synthetic-job/events")
        assert response.status_code == 404


async def test_download_history_detail_items_and_job_list_endpoints(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    group_id = _setup_record(tmp_path, monkeypatch)
    conn = connect(tmp_path / "config" / "recordtree.sqlite3")
    try:
        link_id = int(
            conn.execute(
                "SELECT id FROM download_links WHERE mega_url = ?",
                ("https://example.invalid/api/2",),
            ).fetchone()[0]
        )
        _insert_download(conn, group_id, link_id, "failed")
        download_id = int(conn.execute("SELECT MAX(id) FROM downloads").fetchone()[0])
        conn.commit()
    finally:
        conn.close()

    async with _test_client() as client:
        page = (await client.get("/api/downloads", params={"status": "failed"})).json()
        assert page["total"] == 1
        assert page["items"][0]["id"] == download_id
        assert page["items"][0]["record_group_id"] == group_id
        assert page["items"][0]["record_title"] == "API ASMR title"
        assert page["items"][0]["failed_count"] == 1

        detail = (await client.get(f"/api/downloads/{download_id}")).json()
        assert detail["id"] == download_id
        assert detail["actor"] == "API Actor"
        assert "request_json" in detail
        assert "log_path" in detail

        items = (await client.get(f"/api/downloads/{download_id}/items")).json()
        assert len(items) == 1
        assert items[0]["link_id"] == link_id
        assert items[0]["status"] == "failed"

        jobs = (await client.get("/api/jobs", params={"kind": "download", "active": True})).json()
        assert isinstance(jobs, list)

        missing = await client.get("/api/downloads/999/items")
        assert missing.status_code == 404


async def test_resume_download_reuses_persisted_request(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    group_id = _setup_record(tmp_path, monkeypatch)
    monkeypatch.setattr("recordtree.mega.resolve_executable", lambda configured: configured)
    monkeypatch.setattr(
        "recordtree.mega.check_login",
        lambda _whoami: MegaLoginStatus(True, 0, "Account: test"),
    )
    calls: list[Path] = []

    def fake_download(
        _mega_get: str,
        _url: str,
        output_dir: Path,
        output_callback=None,
    ) -> MegaCommandResult:
        calls.append(output_dir)
        return MegaCommandResult(1, "partial", "failed")

    monkeypatch.setattr("recordtree.mega.download_link", fake_download)

    async with _test_client() as client:
        first = await client.post(
            "/api/downloads",
            json={
                "record_id_or_key": str(group_id),
                "types": "m4a",
                "include_par2": False,
                "only_undownloaded": True,
                "output": str(tmp_path / "custom-download"),
            },
        )
        first_job = await _wait_for_job(client, first.json()["job_id"])
        assert first_job["status"] == "failed"
        first_download_id = first_job["result"]["download_id"]
        first_output = Path(first_job["result"]["output_dir"])

        resumed = await client.post(f"/api/downloads/{first_download_id}/resume")
        resumed_job = await _wait_for_job(client, resumed.json()["job_id"])

    assert resumed_job["status"] == "failed"
    assert Path(resumed_job["result"]["output_dir"]) == first_output
    assert calls == [first_output, first_output]


async def test_selected_links_download_and_resume_unfinished_ones(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    group_id = _setup_record(tmp_path, monkeypatch)
    conn = connect(tmp_path / "config" / "recordtree.sqlite3")
    try:
        link_ids = [int(row["id"]) for row in conn.execute("SELECT id FROM download_links ORDER BY link_order")]
    finally:
        conn.close()
    monkeypatch.setattr("recordtree.mega.resolve_executable", lambda configured: configured)
    monkeypatch.setattr(
        "recordtree.mega.check_login",
        lambda _whoami: MegaLoginStatus(True, 0, "Account: test"),
    )
    calls: list[str] = []

    def fake_download(_mega_get: str, url: str, _output_dir: Path, output_callback=None) -> MegaCommandResult:
        calls.append(url.rsplit("/", 1)[-1])
        return MegaCommandResult(1, "", "failed") if url.endswith("/2") else MegaCommandResult(0, "ok", "")

    monkeypatch.setattr("recordtree.mega.download_link", fake_download)

    async with _test_client() as client:
        plan = (
            await client.post(f"/api/records/{group_id}/download-plan", json={"link_ids": [link_ids[2], link_ids[0]]})
        ).json()
        assert [link["file_type"] for link in plan["selected_links"]] == [".mp4", ".par2"]

        # Link 1 is already downloaded; choosing it downloads it again.
        first = await client.post(
            "/api/downloads",
            json={"record_id_or_key": str(group_id), "link_ids": link_ids},
        )
        first_job = await _wait_for_job(client, first.json()["job_id"])
        assert first_job["status"] == "failed"
        assert first_job["options"]["link_ids"] == link_ids
        assert calls == ["1", "2", "3"]

        calls.clear()
        resumed = await client.post(f"/api/downloads/{first_job['result']['download_id']}/resume")
        await _wait_for_job(client, resumed.json()["job_id"])

    assert calls == ["2"]


async def test_init_marks_stale_downloads_interrupted(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    group_id = _setup_record(tmp_path, monkeypatch)
    conn = connect(tmp_path / "config" / "recordtree.sqlite3")
    try:
        link_id = int(conn.execute("SELECT id FROM download_links LIMIT 1").fetchone()[0])
        cursor = conn.execute(
            f"""
            INSERT INTO downloads (
                record_group_id, requested_at, output_dir, selected_bytes,
                free_bytes_before, status, mega_exit_code, message
            )
            VALUES (?, {utc_now_sql()}, ?, 100, NULL, 'planned', NULL, NULL)
            """,
            (group_id, str(tmp_path / "downloads" / str(group_id))),
        )
        conn.execute(
            f"""
            INSERT INTO download_items (
                download_id, link_id, status, started_at, finished_at, mega_exit_code, message
            )
            VALUES (?, ?, 'running', {utc_now_sql()}, NULL, NULL, NULL)
            """,
            (int(cursor.lastrowid), link_id),
        )
        conn.commit()
    finally:
        conn.close()

    RecordTreeApp().init()

    conn = connect(tmp_path / "config" / "recordtree.sqlite3")
    try:
        assert conn.execute("SELECT status FROM downloads ORDER BY id DESC LIMIT 1").fetchone()[0] == "interrupted"
        assert conn.execute("SELECT status FROM download_items ORDER BY id DESC LIMIT 1").fetchone()[0] == "interrupted"
    finally:
        conn.close()


async def test_actor_download_job_runs_selected_undownloaded_records(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    group_id = _setup_record(tmp_path, monkeypatch)
    monkeypatch.setattr("recordtree.mega.resolve_executable", lambda configured: configured)
    monkeypatch.setattr(
        "recordtree.mega.check_login",
        lambda _whoami: MegaLoginStatus(True, 0, "Account: test"),
    )
    monkeypatch.setattr(
        "recordtree.mega.download_link",
        lambda *_args, **_kwargs: MegaCommandResult(0, "ok", ""),
    )

    async with _test_client() as client:
        actor_id = (await client.get("/api/actors", params={"query": "api"})).json()[0]["id"]
        response = await client.post(
            "/api/downloads/actor",
            json={
                "actor_id": actor_id,
                "count": 1,
                "types": "m4a",
                "include_par2": False,
            },
        )

        assert response.status_code == 200
        job = await _wait_for_job(client, response.json()["job_id"])
        assert job["kind"] == "download"
        assert job["status"] == "completed"
        assert job["target"] == {"actor_id": actor_id}
        assert job["result"]["actor_id"] == actor_id
        assert job["result"]["selected_count"] == 1
        assert job["result"]["results"][0]["record_group_id"] == group_id
        assert job["result"]["results"][0]["status"] == "completed"


async def test_blocked_download_job_reports_failed_status_and_result(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    group_id = _setup_record(tmp_path, monkeypatch)
    monkeypatch.setattr("recordtree.mega.resolve_executable", lambda configured: configured)
    monkeypatch.setattr(
        "recordtree.mega.check_login",
        lambda _whoami: MegaLoginStatus(False, 1, "not logged in"),
    )
    monkeypatch.setattr(
        "recordtree.mega.download_link",
        lambda *_args, **_kwargs: MegaCommandResult(0, "ok", ""),
    )

    async with _test_client() as client:
        response = await client.post(
            "/api/downloads",
            json={
                "record_id_or_key": str(group_id),
                "types": "m4a",
                "include_par2": False,
                "only_undownloaded": True,
            },
        )

        assert response.status_code == 200
        job = await _wait_for_job(client, response.json()["job_id"])
        assert job["status"] == "failed"
        assert job["result"]["status"] == "blocked"
        assert "MEGA is not logged in" in job["error"]
        assert any(event["type"] == "failed" for event in job["events"])


async def test_mega_status_and_login_logout_endpoints(
    tmp_path: Path,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.chdir(tmp_path)
    RecordTreeApp().init()
    monkeypatch.setattr("recordtree.mega.resolve_executable", lambda configured: configured)
    login_states = [MegaLoginStatus(False, 1, "not logged in")]
    login_calls = []
    logout_calls = []

    def fake_check_login(_whoami: str) -> MegaLoginStatus:
        return login_states[-1]

    def fake_login(mega_login: str, email: str, password: str, auth_code: str | None = None):
        login_calls.append((mega_login, email, password, auth_code))
        login_states.append(MegaLoginStatus(True, 0, "Account: user@example.com"))
        return MegaCommandResult(0, "ok", "")

    def fake_logout(mega_logout: str):
        logout_calls.append(mega_logout)
        login_states.append(MegaLoginStatus(False, 1, "not logged in"))
        return MegaCommandResult(0, "ok", "")

    monkeypatch.setattr("recordtree.mega.check_login", fake_check_login)
    monkeypatch.setattr("recordtree.mega.login_account", fake_login)
    monkeypatch.setattr("recordtree.mega.logout_account", fake_logout)

    async with _test_client() as client:
        status = (await client.get("/api/mega/status")).json()
        assert status["login"]["logged_in"] is False
        assert status["mega_login"]["available"] is True

        logged_in = (
            await client.post(
                "/api/mega/login",
                json={
                    "email": " user@example.com ",
                    "password": "secret",
                    "auth_code": "123456",
                },
            )
        ).json()
        assert logged_in["login"]["logged_in"] is True
        assert "secret" not in json.dumps(logged_in)
        assert login_calls == [("mega-login", "user@example.com", "secret", "123456")]

        logged_out = (await client.post("/api/mega/logout")).json()
        assert logged_out["login"]["logged_in"] is False
        assert logout_calls == ["mega-logout"]


async def test_missing_job_returns_404() -> None:
    async with _test_client() as client:
        response = await client.get("/api/jobs/not-a-real-job")

        assert response.status_code == 404
        assert response.json()["error"] == "NotFoundError"


def test_to_json_safe_serializes_dataclasses_paths_and_sets(tmp_path: Path) -> None:
    payload = {
        "nested": _NestedPathPayload(path=tmp_path / "data.sqlite3", values={"beta", "alpha"}),
        Path("path-key"): [tmp_path / "download"],
    }

    assert to_json_safe(payload) == {
        "nested": {
            "path": str(tmp_path / "data.sqlite3"),
            "values": ["alpha", "beta"],
        },
        "path-key": [str(tmp_path / "download")],
    }


def test_job_event_stream_waits_for_new_events(tmp_path: Path) -> None:
    manager = JobManager()
    source = tmp_path / "stream.xlsx"
    source.write_bytes(b"xlsx placeholder")
    job = manager.start_import(source, app_factory=lambda: _BlockingImportApp())
    stream = manager.stream_events(job.id, after=0, keepalive_seconds=1)

    assert "event: queued" in next(stream)
    assert "event: running" in next(stream)
    assert "event: progress" in next(stream)
    assert "event: completed" in next(stream)


def _workbook_bytes() -> bytes:
    link = {"MEGALinks": "https://example.invalid/upload/1", "Size": 123, "FileNames": "Upload bundle.mp4"}
    cells = {
        "Stream_Cv": "Upload Actor",
        "Stream_Date": "2026-01-02",
        "Stream_title": "Upload title",
        "Stream_EnterDate": "2026-01-03",
        "Stream_Remark": None,
        "Stream_Alltitle": "Upload bundle",
        "Stream_CVSign": None,
        "Stream_Planform": None,
        "Stream_MEGALinks": json.dumps({"MEGALinks": [link]}),
        "Stream_telegram_Link": None,
        "Stream_MovieSize": "123 B",
        "Stream_m4aSize": "0 MB",
    }
    workbook = Workbook()
    workbook.active.append(list(cells))
    workbook.active.append(list(cells.values()))
    buffer = io.BytesIO()
    workbook.save(buffer)
    return buffer.getvalue()


def _test_client() -> httpx2.AsyncClient:
    transport = httpx2.ASGITransport(app=app)
    return httpx2.AsyncClient(transport=transport, base_url="http://recordtree.test")


async def _wait_for_job(client: httpx2.AsyncClient, job_id: str) -> dict[str, object]:
    deadline = time.monotonic() + 5
    last_payload: dict[str, object] | None = None
    while time.monotonic() < deadline:
        response = await client.get(f"/api/jobs/{job_id}")
        assert response.status_code == 200
        last_payload = response.json()
        if last_payload["status"] in {"completed", "failed"}:
            return last_payload
        time.sleep(0.05)
    raise AssertionError(f"Job did not finish: {last_payload}")


class _BlockingImportApp:
    def import_file(self, _source_path: Path, progress_callback=None):
        if progress_callback is not None:
            progress_callback(
                type(
                    "Progress",
                    (),
                    {
                        "phase": "Streaming",
                        "source_path": _source_path,
                        "completed_rows": 1,
                        "total_rows": 1,
                    },
                )()
            )
        return {"ok": True}
