"""Run the Python API and CLI for a comparison with the Go code.

    python scripts/go_app_parity.py serve DIRECTORY
    python scripts/go_app_parity.py commands SCENARIO

``serve`` answers API requests on a free loopback port with DIRECTORY as the working directory. It
first prints a line of JSON with the port (``port``) and the method and path of every API route
(``routes``), and ends when its standard input closes. ``TestAPIInBothImplementations`` in
``internal/httpapi`` uses it.

``commands`` runs command lines one after the other. SCENARIO is a JSON file with the working
directory (``directory``) and the command lines (``commands``), each with its arguments (``args``)
and the text that the user types (``input``). It prints a JSON list with the ``code``, ``stdout``,
and ``stderr`` of each. ``TestCommandsInBothImplementations`` in ``internal/cli`` uses it.
"""

from __future__ import annotations

import json
import os
from pathlib import Path
import socket
import sys
import threading

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
os.environ["COLUMNS"] = "1000"  # Rich shortens the texts of a narrower table.


def _serve(directory: str) -> None:
    from fastapi.routing import APIRoute
    import uvicorn

    from recordtree.web.api import app

    os.chdir(directory)
    listener = socket.create_server(("127.0.0.1", 0))
    routes = [[method, route.path] for route in app.routes if isinstance(route, APIRoute) for method in sorted(route.methods)]
    server = uvicorn.Server(uvicorn.Config(app, log_level="error"))

    def stop_with_the_test() -> None:
        sys.stdin.read()
        server.should_exit = True

    threading.Thread(target=stop_with_the_test, daemon=True).start()
    print(json.dumps({"port": listener.getsockname()[1], "routes": routes}), flush=True)
    server.run(sockets=[listener])


def _commands(scenario_path: str) -> None:
    from typer.testing import CliRunner

    from recordtree import cli

    scenario = json.loads(Path(scenario_path).read_text(encoding="utf-8"))
    os.chdir(scenario["directory"])
    cli._open_file_dialog = lambda: None  # Nobody could use a file picker.
    results = []
    for command in scenario["commands"]:
        result = CliRunner().invoke(cli.app, command["args"], input=command["input"])
        results.append({"code": result.exit_code, "stdout": result.stdout, "stderr": result.stderr})
    print(json.dumps(results))


if __name__ == "__main__":
    {"serve": _serve, "commands": _commands}[sys.argv[1]](sys.argv[2])
