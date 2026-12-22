from __future__ import annotations

from collections.abc import Callable
from pathlib import Path
import re
import shutil
import subprocess
import sys
import threading

from .exceptions import ExternalToolError, ValidationError
from .models import MegaCommandResult, MegaLoginStatus


OUTPUT_LIMIT = 4000
STREAM_CHUNK_SIZE = 4096
COMMAND_TIMEOUT_SECONDS = 30
MEGACMD_OUTPUT_ENCODING = "utf-8"

IS_WINDOWS = sys.platform == "win32"
MEGACMD_CLIENT_NAME = "MEGAclient.exe"
_MEGACMD_WRAPPER_NAME = re.compile(r"mega-(get|login|logout|whoami)\.bat", re.IGNORECASE)
_BATCH_SUFFIXES = {".bat", ".cmd"}
# "!" is not listed: cmd.exe leaves it alone by default, and older MEGA links contain it.
_BATCH_UNSAFE_CHARS = re.compile(r'[\x00-\x1f"%&<>^|]')


def resolve_executable(configured: str) -> str:
    resolved = shutil.which(configured)
    if resolved is not None:
        return resolved
    candidate = Path(configured).expanduser()
    if candidate.is_file():
        return str(candidate.resolve())
    raise ExternalToolError(f"MEGAcmd executable not found: {configured}")


def check_login(mega_whoami: str) -> MegaLoginStatus:
    result = _run_command([mega_whoami], timeout=COMMAND_TIMEOUT_SECONDS)
    message = _combine_output(result)
    return MegaLoginStatus(
        logged_in=result.exit_code == 0,
        exit_code=result.exit_code,
        message=message,
    )


def login_account(
    mega_login: str,
    email: str,
    password: str,
    auth_code: str | None = None,
) -> MegaCommandResult:
    args = [mega_login, email, password]
    if auth_code:
        args.append(f"--auth-code={auth_code}")
    return _run_command(args, timeout=COMMAND_TIMEOUT_SECONDS)


def logout_account(mega_logout: str) -> MegaCommandResult:
    return _run_command([mega_logout], timeout=COMMAND_TIMEOUT_SECONDS)


def download_link(
    mega_get: str,
    mega_url: str,
    output_dir: Path,
    output_callback: Callable[[str], None] | None = None,
) -> MegaCommandResult:
    # MEGAcmd joins its arguments into one line and splits it again at quotes, with no way to
    # escape one, so a quoted link could add arguments such as another output path.
    if '"' in mega_url:
        raise ValidationError(
            "The MEGA link contains a double quote, which MEGAcmd cannot receive as part of a link. "
            "Correct the link in the workbook and import it again."
        )
    args = [mega_get, mega_url, str(output_dir)]
    if output_callback is not None:
        return _run_command_streaming(args, output_callback)
    return _run_command(args, timeout=None)


def _literal_command(args: list[str]) -> list[str]:
    """Return a command whose arguments reach MEGAcmd exactly as given.

    Windows runs batch files through cmd.exe even with shell=False, and list quoting does not
    follow cmd.exe's rules: an argument can start another command or expand a variable.
    MEGAcmd's own wrappers only forward to MEGAclient.exe, so that program runs directly.
    Any other batch file gets only arguments that cmd.exe passes on unchanged.
    """
    if not IS_WINDOWS:
        return args
    # Windows ignores trailing dots and spaces when it opens a file.
    executable = Path(args[0].rstrip(". ")).absolute()
    if executable.suffix.lower() not in _BATCH_SUFFIXES:
        return args
    wrapper = _MEGACMD_WRAPPER_NAME.fullmatch(executable.name)
    client = executable.with_name(MEGACMD_CLIENT_NAME)
    if wrapper is not None and client.is_file():
        return [str(client), wrapper.group(1).lower(), *args[1:]]
    if any(_BATCH_UNSAFE_CHARS.search(arg) for arg in args[1:]):
        # The argument can be a password or a link with its key, so the message leaves it out.
        raise ExternalToolError(
            f"Refused to run the batch file {executable}: an argument contains a character that "
            'cmd.exe would interpret (" % & < > ^ | or a control character). '
            "Set the MEGAcmd paths in config/config.toml to the commands in the MEGAcmd installation folder."
        )
    return args


def _run_command(args: list[str], timeout: int | None) -> MegaCommandResult:
    args = _literal_command(args)
    try:
        completed = subprocess.run(
            args,
            shell=False,
            capture_output=True,
            text=True,
            encoding=MEGACMD_OUTPUT_ENCODING,
            errors="replace",
            timeout=timeout,
        )
    except subprocess.TimeoutExpired as error:
        return MegaCommandResult(
            exit_code=1,
            stdout=_truncate(error.stdout or ""),
            stderr=f"Command timed out after {COMMAND_TIMEOUT_SECONDS} seconds.",
        )
    except OSError as error:
        return MegaCommandResult(exit_code=1, stdout="", stderr=_truncate(str(error)))
    return MegaCommandResult(
        exit_code=int(completed.returncode),
        stdout=_truncate(completed.stdout or ""),
        stderr=_truncate(completed.stderr or ""),
    )


def _run_command_streaming(args: list[str], output_callback: Callable[[str], None]) -> MegaCommandResult:
    args = _literal_command(args)
    try:
        process = subprocess.Popen(
            args,
            shell=False,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            encoding=MEGACMD_OUTPUT_ENCODING,
            errors="replace",
            bufsize=1,
        )
    except OSError as error:
        return MegaCommandResult(exit_code=1, stdout="", stderr=_truncate(str(error)))

    stdout_parts: list[str] = []
    stderr_parts: list[str] = []
    stdout_thread = threading.Thread(
        target=_read_stream,
        args=(process.stdout, stdout_parts, output_callback),
    )
    stderr_thread = threading.Thread(
        target=_read_stream,
        args=(process.stderr, stderr_parts, output_callback),
    )
    stdout_thread.start()
    stderr_thread.start()
    exit_code = process.wait()
    stdout_thread.join()
    stderr_thread.join()
    return MegaCommandResult(
        exit_code=int(exit_code),
        stdout=_truncate("".join(stdout_parts)),
        stderr=_truncate("".join(stderr_parts)),
    )


def _read_stream(
    stream,
    output_parts: list[str],
    output_callback: Callable[[str], None],
) -> None:
    if stream is None:
        return
    captured = 0
    with stream:
        while True:
            chunk = stream.readline(STREAM_CHUNK_SIZE)
            if chunk == "":
                break
            # Capture only enough for the command summary; the callback writes the full log.
            remaining = OUTPUT_LIMIT + 1 - captured
            if remaining > 0:
                output_parts.append(chunk[:remaining])
                captured += len(chunk[:remaining])
            output_callback(chunk)


def _combine_output(result: MegaCommandResult) -> str:
    text = "\n".join(part for part in (result.stdout, result.stderr) if part)
    return text or f"exit_code={result.exit_code}"


def _truncate(value: str) -> str:
    if len(value) <= OUTPUT_LIMIT:
        return value
    return value[: OUTPUT_LIMIT - 15] + "...<truncated>"
