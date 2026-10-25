from __future__ import annotations

import json
from pathlib import Path
import threading

import pytest

from recordtree.models import ActorDownloadResult, DownloadExecutionResult
from recordtree.web.jobs import MAX_FINISHED_JOBS, MAX_JOB_EVENTS, MAX_OUTPUT_TAIL_CHARS, JobManager
from recordtree.web.schemas import ActorDownloadRequest, DownloadRequest


def test_job_output_and_events_are_bounded_and_list_responses_are_summaries(tmp_path: Path) -> None:
    manager = JobManager()
    output_ready = threading.Event()
    finish = threading.Event()
    output = "x" * (4096 * 300) + "\nfinished output\n"

    class DownloadApp:
        def download(self, *, output_callback, **_kwargs):
            output_callback(output)
            output_ready.set()
            assert finish.wait(timeout=5)
            return DownloadExecutionResult(1, 1, "completed", 1, 0, tmp_path)

    try:
        created = manager.start_download(DownloadRequest(record_id_or_key="1"), app_factory=DownloadApp)
        assert output_ready.wait(timeout=5)
        job = manager.get(created.id)
        assert len(job.events) <= MAX_JOB_EVENTS
        indexes = [event.index for event in job.events]
        assert indexes == sorted(set(indexes))
        assert indexes[0] > 1
        assert job.output_tail == output[-MAX_OUTPUT_TAIL_CHARS:]
        assert len(manager.sse_payloads(job.id, after=indexes[-2])) == 1

        summary = manager.serialize(manager.list(active=True)[0])
        assert summary["events"] == []
        assert summary["output_tail"] == job.output_tail
        assert len(json.dumps(summary)) < 20 * 1024
    finally:
        finish.set()
        manager.shutdown()
    completed = manager.get(created.id)
    assert completed.status == "completed"
    assert completed.events[-1].index > indexes[-1]
    assert completed.events[-1].type == "completed"


def test_finished_job_retention_keeps_active_jobs(tmp_path: Path) -> None:
    manager = JobManager()
    finish = threading.Event()

    class ImportApp:
        def import_file(self, _source_path, progress_callback=None):
            return {"ok": True}

    class BlockingImportApp(ImportApp):
        def import_file(self, source_path, progress_callback=None):
            assert finish.wait(timeout=10)
            return super().import_file(source_path, progress_callback)

    source = tmp_path / "synthetic.xlsx"
    try:
        active = manager.start_import(source, app_factory=BlockingImportApp)
        completed_ids = []
        for _ in range(MAX_FINISHED_JOBS + 2):
            completed = manager.start_import(source, app_factory=ImportApp)
            # The second worker completes the import before processing this barrier.
            manager._executor.submit(lambda: None).result(timeout=5)
            completed_ids.append(completed.id)
        assert manager.get(active.id).status in {"queued", "running"}
        assert len(manager.list(active=False)) == MAX_FINISHED_JOBS
        assert manager.get(completed_ids[-1]).status == "completed"
        with pytest.raises(KeyError):
            manager.get(completed_ids[0])
    finally:
        finish.set()
        manager.shutdown()


class _BlockingDownloads:
    def __init__(self, output: Path, count: int, *, fail_first: bool = False) -> None:
        self.output = output
        self.started = [threading.Event() for _ in range(count)]
        self.finish = [threading.Event() for _ in range(count)]
        self.fail_first = fail_first

    def download(self, *, record_id_or_key, **_kwargs):
        index = int(record_id_or_key)
        self.started[index].set()
        assert self.finish[index].wait(timeout=15)
        if self.fail_first and index == 0:
            raise RuntimeError("Synthetic download failure.")
        return DownloadExecutionResult(index, index, "completed", 1, 0, self.output)

    def download_actor(self, *, actor_id, **_kwargs):
        result = self.download(record_id_or_key=str(actor_id))
        return ActorDownloadResult(actor_id, 1, [result])

    def release_all(self) -> None:
        for event in self.finish:
            event.set()


def _wait_for_status(manager: JobManager, job_id: str, status: str) -> None:
    with manager._condition:
        assert manager._condition.wait_for(lambda: manager.get(job_id).status == status, timeout=5)


@pytest.mark.parametrize("configured_limit", [None, 1, 8])
def test_download_concurrency_caps_jobs_and_keeps_imports_independent(tmp_path: Path, configured_limit: int | None) -> None:
    limit = configured_limit or 2
    manager = JobManager() if configured_limit is None else JobManager(configured_limit)
    downloads = _BlockingDownloads(tmp_path, limit + 2)

    class ImportApp:
        def import_file(self, _source_path, progress_callback=None):
            return {"ok": True}

    try:
        jobs = [manager.start_download(DownloadRequest(record_id_or_key=str(index)), lambda: downloads) for index in range(limit)]
        actor = manager.start_actor_download(ActorDownloadRequest(actor_id=limit), lambda: downloads)
        last = manager.start_download(DownloadRequest(record_id_or_key=str(limit + 1)), lambda: downloads)
        for event in downloads.started[:limit]:
            assert event.wait(timeout=5)
        assert all(manager.get(job.id).status == "running" for job in jobs)
        assert manager.get(actor.id).status == "queued"
        assert manager.get(last.id).status == "queued"

        imported = manager.start_import(tmp_path / "synthetic.xlsx", ImportApp)
        _wait_for_status(manager, imported.id, "completed")
        assert manager.get(actor.id).status == "queued"

        downloads.finish[0].set()
        assert downloads.started[limit].wait(timeout=5)
        assert manager.get(actor.id).status == "running"
        assert manager.get(last.id).status == "queued"
    finally:
        downloads.release_all()
        manager.shutdown()
    assert manager.get(last.id).status == "completed"


def test_download_concurrency_changes_apply_to_waiting_jobs_without_interrupting_running_jobs(tmp_path: Path) -> None:
    manager = JobManager()
    downloads = _BlockingDownloads(tmp_path, 10)
    try:
        jobs = [manager.start_download(DownloadRequest(record_id_or_key=str(index)), lambda: downloads) for index in range(10)]
        assert downloads.started[0].wait(timeout=5)
        assert downloads.started[1].wait(timeout=5)
        assert all(manager.get(job.id).status == "queued" for job in jobs[2:])

        manager.set_download_concurrency(8)
        for event in downloads.started[:8]:
            assert event.wait(timeout=5)
        assert all(manager.get(job.id).status == "queued" for job in jobs[8:])

        manager.set_download_concurrency(1)
        assert all(manager.get(job.id).status == "running" for job in jobs[:8])
        for index in range(7):
            downloads.finish[index].set()
            _wait_for_status(manager, jobs[index].id, "completed")
        assert manager.get(jobs[7].id).status == "running"
        assert all(manager.get(job.id).status == "queued" for job in jobs[8:])

        downloads.finish[7].set()
        assert downloads.started[8].wait(timeout=5)
        assert manager.get(jobs[9].id).status == "queued"
        downloads.finish[8].set()
        assert downloads.started[9].wait(timeout=5)
    finally:
        downloads.release_all()
        manager.shutdown()
    assert all(manager.get(job.id).status == "completed" for job in jobs)


def test_failed_download_releases_its_slot_for_record_and_actor_jobs(tmp_path: Path) -> None:
    manager = JobManager(1)
    downloads = _BlockingDownloads(tmp_path, 3, fail_first=True)
    try:
        failed = manager.start_download(DownloadRequest(record_id_or_key="0"), lambda: downloads)
        record = manager.start_download(DownloadRequest(record_id_or_key="1"), lambda: downloads)
        actor = manager.start_actor_download(ActorDownloadRequest(actor_id=2), lambda: downloads)
        assert downloads.started[0].wait(timeout=5)
        downloads.finish[0].set()
        assert downloads.started[1].wait(timeout=5)
        assert manager.get(failed.id).status == "failed"
        assert manager.get(failed.id).error == "Synthetic download failure."
        assert manager.get(actor.id).status == "queued"
        downloads.finish[1].set()
        assert downloads.started[2].wait(timeout=5)
        assert manager.get(record.id).status == "completed"
    finally:
        downloads.release_all()
        manager.shutdown()
    assert manager.get(actor.id).status == "completed"
