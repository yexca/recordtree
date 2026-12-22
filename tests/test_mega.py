from __future__ import annotations

import io
from pathlib import Path
import subprocess

import pytest

from recordtree import mega
from recordtree.exceptions import ExternalToolError, ValidationError


class Completed:
    def __init__(self, returncode: int, stdout: str = "", stderr: str = "") -> None:
        self.returncode = returncode
        self.stdout = stdout
        self.stderr = stderr


def test_check_login_and_download_use_subprocess_lists(monkeypatch) -> None:
    calls: list[dict[str, object]] = []

    def fake_run(args, shell, capture_output, text, encoding, errors, timeout):
        calls.append(
            {
                "args": args,
                "shell": shell,
                "capture_output": capture_output,
                "text": text,
                "encoding": encoding,
                "errors": errors,
                "timeout": timeout,
            }
        )
        return Completed(0, "logged in", "")

    monkeypatch.setattr("subprocess.run", fake_run)

    login = mega.check_login("mega-whoami")
    download = mega.download_link("mega-get", "https://example.invalid/file", Path("out"))

    assert login.logged_in is True
    assert download.exit_code == 0
    assert calls[0]["args"] == ["mega-whoami"]
    assert calls[1]["args"] == ["mega-get", "https://example.invalid/file", "out"]
    assert calls[0]["shell"] is False
    assert calls[0]["encoding"] == "utf-8"
    assert calls[0]["errors"] == "replace"
    assert calls[0]["timeout"] == mega.COMMAND_TIMEOUT_SECONDS
    assert calls[1]["timeout"] is None


def test_nonzero_login_and_output_truncation(monkeypatch) -> None:
    long_output = "x" * 5000

    def fake_run(args, shell, capture_output, text, encoding, errors, timeout):
        return Completed(1, long_output, "")

    monkeypatch.setattr("subprocess.run", fake_run)

    login = mega.check_login("mega-whoami")

    assert login.logged_in is False
    assert login.exit_code == 1
    assert len(login.message) <= mega.OUTPUT_LIMIT
    assert login.message.endswith("...<truncated>")


def test_download_link_streams_process_output(monkeypatch, tmp_path: Path) -> None:
    calls = []
    output_chunks = []

    class FakeProcess:
        def __init__(self, args, **kwargs):
            calls.append((args, kwargs))
            self.stdout = io.StringIO("downloading\r100%\n")
            self.stderr = io.StringIO("warning\n")

        def wait(self):
            return 0

    monkeypatch.setattr(subprocess, "Popen", FakeProcess)

    result = mega.download_link(
        "mega-get",
        "https://example.invalid/file",
        tmp_path,
        output_callback=output_chunks.append,
    )

    assert result.exit_code == 0
    assert result.stdout == "downloading\r100%\n"
    assert result.stderr == "warning\n"
    streamed_output = "".join(output_chunks)
    assert "downloading\r100%\n" in streamed_output
    assert "warning\n" in streamed_output
    assert calls == [
        (
            ["mega-get", "https://example.invalid/file", str(tmp_path)],
            {
                "shell": False,
                "stdout": subprocess.PIPE,
                "stderr": subprocess.PIPE,
                "text": True,
                "encoding": "utf-8",
                "errors": "replace",
                "bufsize": 1,
            },
        )
    ]


def test_login_uses_megacmd_non_interactive_arguments(monkeypatch) -> None:
    calls: list[dict[str, object]] = []

    def fake_run(args, shell, capture_output, text, encoding, errors, timeout):
        calls.append(
            {
                "args": args,
                "shell": shell,
                "capture_output": capture_output,
                "text": text,
                "encoding": encoding,
                "errors": errors,
                "timeout": timeout,
            }
        )
        return Completed(0, "logged in", "")

    monkeypatch.setattr("subprocess.run", fake_run)

    result = mega.login_account("mega-login", "user@example.com", "secret", "123456")

    assert result.exit_code == 0
    assert calls[0]["args"] == ["mega-login", "user@example.com", "secret", "--auth-code=123456"]
    assert calls[0]["shell"] is False


def test_streaming_output_is_batched_and_command_summary_is_bounded(monkeypatch, tmp_path: Path) -> None:
    output = "x" * (64 * 1024) + "\r100%\n"
    chunks: list[str] = []

    class FakeProcess:
        def __init__(self, *_args, **_kwargs):
            self.stdout = io.StringIO(output)
            self.stderr = io.StringIO("")

        def wait(self):
            return 0

    monkeypatch.setattr(subprocess, "Popen", FakeProcess)
    result = mega.download_link("mega-get", "https://example.invalid/file", tmp_path, chunks.append)

    assert "".join(chunks) == output
    assert len(chunks) < 20
    assert max(map(len, chunks)) <= mega.STREAM_CHUNK_SIZE
    assert len(result.stdout) <= mega.OUTPUT_LIMIT
    assert result.stdout.endswith("...<truncated>")


def test_logout_runs_mega_logout(monkeypatch) -> None:
    calls: list[list[str]] = []

    def fake_run(args, **kwargs):
        calls.append(args)
        return Completed(0, "logged out", "")

    monkeypatch.setattr("subprocess.run", fake_run)

    result = mega.logout_account("mega-logout")

    assert result.exit_code == 0
    assert calls == [["mega-logout"]]


def _record_commands(monkeypatch: pytest.MonkeyPatch) -> list[list[str]]:
    """Fake both ways mega.py starts a process and return the argument lists it used."""
    calls: list[list[str]] = []

    def fake_run(args, shell, **_kwargs):
        assert shell is False
        calls.append(args)
        return Completed(0)

    class FakeProcess:
        def __init__(self, args, shell, **_kwargs):
            assert shell is False
            calls.append(args)
            self.stdout = io.StringIO("")
            self.stderr = io.StringIO("")

        def wait(self):
            return 0

    monkeypatch.setattr(subprocess, "run", fake_run)
    monkeypatch.setattr(subprocess, "Popen", FakeProcess)
    return calls


def _executable(directory: Path, name: str) -> str:
    path = directory / name
    path.write_text("synthetic\n", encoding="utf-8")
    return str(path)


def test_windows_megacmd_wrappers_run_the_client_directly(monkeypatch, tmp_path: Path) -> None:
    monkeypatch.setattr(mega, "IS_WINDOWS", True)
    calls = _record_commands(monkeypatch)
    client = _executable(tmp_path, "MEGAclient.exe")
    mega_get = _executable(tmp_path, "mega-get.bat")
    link = "https://example.invalid/file/%PATH%&echo^<id>|#<key>"
    special_chars = 'a%PATH%&"^|b'

    mega.check_login(_executable(tmp_path, "mega-whoami.BAT"))
    mega.login_account(_executable(tmp_path, "mega-login.bat"), "user@example.com", special_chars, "123456")
    mega.logout_account(_executable(tmp_path, "mega-logout.bat"))
    mega.download_link(mega_get, link, tmp_path)
    mega.download_link(mega_get, link, tmp_path, output_callback=lambda _chunk: None)

    assert calls == [
        [client, "whoami"],
        [client, "login", "user@example.com", special_chars, "--auth-code=123456"],
        [client, "logout"],
        [client, "get", link, str(tmp_path)],
        [client, "get", link, str(tmp_path)],
    ]


@pytest.mark.parametrize(
    ("name", "unsafe"),
    [
        *(("mega-get.bat", unsafe) for unsafe in ["&", "|", "<", ">", "^", "%PATH%", "\n"]),
        *((name, "&") for name in ["mega-get.cmd", "custom.BAT", "custom.bat. "]),
    ],
)
def test_windows_refuses_unsafe_arguments_for_other_batch_files(
    monkeypatch, tmp_path: Path, name: str, unsafe: str
) -> None:
    monkeypatch.setattr(mega, "IS_WINDOWS", True)
    calls = _record_commands(monkeypatch)
    link = f"https://example.invalid/file/{unsafe}secret"

    for output_callback in (None, lambda _chunk: None):
        with pytest.raises(ExternalToolError, match="cmd.exe") as error:
            mega.download_link(str(tmp_path / name), link, tmp_path, output_callback=output_callback)
        assert "secret" not in str(error.value)

    assert calls == []


def test_windows_refuses_unsafe_password_for_other_batch_files(monkeypatch, tmp_path: Path) -> None:
    monkeypatch.setattr(mega, "IS_WINDOWS", True)
    calls = _record_commands(monkeypatch)

    with pytest.raises(ExternalToolError) as error:
        mega.login_account(str(tmp_path / "mega-login.cmd"), "user@example.com", 'my"secret')

    assert calls == []
    assert "secret" not in str(error.value)


def test_windows_passes_safe_arguments_to_other_batch_files(monkeypatch, tmp_path: Path) -> None:
    monkeypatch.setattr(mega, "IS_WINDOWS", True)
    calls = _record_commands(monkeypatch)
    # A client next to a batch file that is not a MEGAcmd wrapper does not change what runs.
    _executable(tmp_path, "MEGAclient.exe")
    custom = _executable(tmp_path, "custom.cmd")
    # Older links separate their parts with "!".
    link = "https://example.invalid/#!id!key"

    mega.download_link(custom, link, tmp_path)

    assert calls == [[custom, link, str(tmp_path)]]


@pytest.mark.parametrize(("is_windows", "name"), [(True, "mega-get.exe"), (False, "mega-get"), (False, "mega-get.bat")])
def test_commands_that_bypass_cmd_exe_are_unchanged(monkeypatch, tmp_path: Path, is_windows: bool, name: str) -> None:
    monkeypatch.setattr(mega, "IS_WINDOWS", is_windows)
    calls = _record_commands(monkeypatch)
    _executable(tmp_path, "MEGAclient.exe")
    mega_get = _executable(tmp_path, name)
    link = "https://example.invalid/file/%PATH%&<id>#<key>"

    mega.download_link(mega_get, link, tmp_path)

    assert calls == [[mega_get, link, str(tmp_path)]]


@pytest.mark.parametrize("is_windows", [True, False])
def test_download_refuses_a_link_that_megacmd_would_split(monkeypatch, tmp_path: Path, is_windows: bool) -> None:
    monkeypatch.setattr(mega, "IS_WINDOWS", is_windows)
    calls = _record_commands(monkeypatch)
    _executable(tmp_path, "MEGAclient.exe")
    mega_get = _executable(tmp_path, "mega-get.bat")

    with pytest.raises(ValidationError, match="double quote") as error:
        mega.download_link(mega_get, 'https://example.invalid/file" other-folder --password=', tmp_path)

    assert calls == []
    assert "example.invalid" not in str(error.value)
