"""Run download scenarios with the Python code for a comparison with the Go code.

    python scripts/go_download_parity.py SCENARIO

The Go test ``TestDownloadsMatchPython`` in ``internal/transfer`` writes SCENARIO, a JSON file:

- ``directory``: folder with ``config/config.toml`` and the library, used as the working directory.
- ``script_file``: file that tells the fake MEGAcmd what to do.
- ``steps``: what to do in order. Each step has the content of the script file (``script``), the
  content of the configuration file (``config``), the free disk space (``free``), and one action
  (``action``) with its arguments (``request``).

It prints a JSON object with the outcome of each step (``outcomes``) and with the resume request and
the log of every recorded download (``history``). The rows stay in the library for the Go test to
read.
"""

from __future__ import annotations

from collections.abc import Callable
import json
import os
from pathlib import Path
import sys
from types import SimpleNamespace

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

from recordtree import search  # noqa: E402
from recordtree.app import RecordTreeApp  # noqa: E402
from recordtree.exceptions import RecordTreeError  # noqa: E402
from recordtree.web.jobs import JobManager  # noqa: E402
from recordtree.web.schemas import ActorDownloadRequest, DownloadRequest  # noqa: E402
from recordtree.web.serializers import to_json_safe  # noqa: E402


def _download(request: dict[str, object], confirm: bool) -> object:
    output = request.pop("output")
    return RecordTreeApp().download(
        **request, output=Path(output) if output else None, confirm_callback=lambda _plan: confirm
    )


def _job(submit: str, request: DownloadRequest | ActorDownloadRequest) -> dict[str, object]:
    manager = JobManager(1)
    job = getattr(manager, submit)(request)
    manager.shutdown()
    return manager.serialize(manager.get(job.id))


def _run(action: str, request: object) -> object:
    match action:
        case "download":
            return _download(request, True)
        case "decline":
            return _download(request, False)
        case "resume":
            return _download(RecordTreeApp().get_download_resume_request(request), True)
        case "job":
            return _job("start_download", DownloadRequest(**request))
        case "actor job":
            return _job("start_actor_download", ActorDownloadRequest(**request))
        case "recover":
            return RecordTreeApp().mark_interrupted_downloads()
        case "account":
            return RecordTreeApp().mega_status()
        case "login":
            return RecordTreeApp().mega_login(**request)
        case "logout":
            return RecordTreeApp().mega_logout()
    raise ValueError(f"Unknown action: {action}")


def _outcome(call: Callable[[], object]) -> dict[str, object]:
    try:
        return {"result": to_json_safe(call())}
    except RecordTreeError as error:
        return {"error": f"{type(error).__name__}: {error}"}


def main() -> None:
    scenario = json.loads(Path(sys.argv[1]).read_text(encoding="utf-8"))
    os.chdir(scenario["directory"])
    outcomes = []
    for step in scenario["steps"]:
        Path(scenario["script_file"]).write_text(json.dumps(step["script"]), encoding="utf-8")
        Path("config/config.toml").write_text(step["config"], encoding="utf-8")
        search.shutil = SimpleNamespace(disk_usage=lambda _path, free=step["free"]: SimpleNamespace(free=free))
        outcomes.append(_outcome(lambda step=step: _run(step["action"], step["request"])))
    app = RecordTreeApp()
    history = {
        download.id: {
            "resume": _outcome(lambda id=download.id: app.get_download_resume_request(id)),
            "log": _outcome(lambda id=download.id: app.get_download_log(id)),
        }
        for download in app.list_downloads(page_size=500).items
    }
    print(json.dumps({"outcomes": outcomes, "history": history}))


if __name__ == "__main__":
    main()
