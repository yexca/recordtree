@echo off
setlocal EnableExtensions DisableDelayedExpansion

rem Builds recordtree.exe with the WebUI from source, next to this file.
cd /d "%~dp0"
set "RECORDTREE_EXE=%CD%\recordtree.exe"
set "MISSING="

echo [RecordTree] Preparing local environment...
where go >nul 2>nul
if errorlevel 1 (
    set "MISSING=1"
    echo [RecordTree] Go was not found. Install Go 1.27 or later: https://go.dev/dl/
)
where npm >nul 2>nul
if errorlevel 1 (
    set "MISSING=1"
    echo [RecordTree] Node.js was not found. Install Node.js 24: https://nodejs.org/
)
if defined MISSING (
    echo [RecordTree] After installing, open a new window and run this file again.
    exit /b 1
)

echo [RecordTree] Building the WebUI...
call npm --prefix web ci
if errorlevel 1 (
    echo [RecordTree] Installing the packages of the WebUI failed.
    exit /b 1
)
call npm --prefix web run build
if errorlevel 1 (
    echo [RecordTree] Building the WebUI failed.
    exit /b 1
)
if not exist "web\dist\index.html" (
    echo [RecordTree] The build of the WebUI left no web\dist\index.html.
    exit /b 1
)

echo [RecordTree] Building recordtree.exe...
set "CGO_ENABLED=0"
go build -tags webui -trimpath -o "%RECORDTREE_EXE%" ./cmd/recordtree
if errorlevel 1 (
    echo [RecordTree] Building recordtree.exe failed. If RecordTree is running, stop it first.
    exit /b 1
)

echo [RecordTree] Initializing config and database...
"%RECORDTREE_EXE%" init
if errorlevel 1 exit /b 1

echo.
echo [RecordTree] Environment is ready.
echo Run: "%RECORDTREE_EXE%" doctor
echo Run: "%RECORDTREE_EXE%" import
echo Run: "%RECORDTREE_EXE%" serve
exit /b 0
