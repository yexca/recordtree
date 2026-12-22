# Local Development

The program is written in Go and the WebUI in TypeScript. Install the Go version of `go.mod` and the Node version of `.nvmrc`. `make` runs the targets of the `Makefile`; on Windows, run it in Git Bash.

## Build

```bash
make build
```

This builds the WebUI and then the program with the WebUI inside, as `recordtree` or `recordtree.exe` in the repository root. On Windows, `run-install.bat` does the same without `make` and then runs `recordtree init`.

A program built without the build tag `webui`, such as with `go run ./cmd/recordtree`, serves only the API. It needs no built WebUI.

## Run The WebUI While You Change It

Start the API:

```bash
go run ./cmd/recordtree serve
```

Start the Vite dev server in another terminal:

```bash
make web-dev
```

Open the URL that Vite shows, usually:

```text
http://127.0.0.1:5173
```

Vite passes `/api` requests on to port 7647 and shows a change to `web/src` immediately. After a change to Go code, start the API again.

The API works on `config/` in the current folder and uses the MEGAcmd commands named there. For a library that is safe to change, use the demo.

## Demo Library

```bash
go run ./scripts/seed-demo --serve
```

This creates `demo/` with a synthetic library and a stand-in for MEGAcmd, and serves it on port 7648. Downloads in the demo never reach MEGA. `--reset` starts again with a new library, and `--help` lists all options. The tool changes only a folder that it created itself.

## Dependencies

Go modules are listed in `go.mod`. After a change, run `go mod tidy` and commit `go.mod` and `go.sum`. The WebUI's packages are listed in `web/package.json`; commit `web/package-lock.json` with it.
