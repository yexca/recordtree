# RecordTree

RecordTree is a local-first tool for importing Record Tree metadata into SQLite, searching it, and downloading selected MEGA links through MEGAcmd. It is one program with a CLI and a WebUI, and it is also available as a Docker image.

The application does not crawl remote sources and does not store MEGA credentials. MEGA authentication stays in your MEGAcmd installation.

## Features

- Import the Record Tree Excel export; each import syncs the library to the workbook and keeps download status.
- Search records by actor, title, source, date range, and download status.
- Inspect record groups and active MEGA links.
- Download selected links through MEGAcmd with disk-space checks.
- Use either the CLI or the WebUI.
- Keep runtime data local in SQLite and local folders.

## Quick Start

### Docker WebUI

In an empty directory, download [`docker-compose.yml`](docker-compose.yml) and start the published image. Image tags, time zone, and data directories are covered in [Docker deployment](docs/user-guide/docker.md).

The WebUI has no login, and the Compose file publishes it on all network interfaces of the host, so everyone who can reach the port controls the library and the MEGA account. [Bind the port to `127.0.0.1`](docs/user-guide/docker.md#open-the-webui) to allow only this computer.

```bash
curl -fsSLO https://raw.githubusercontent.com/yexca/recordtree/main/docker-compose.yml
docker compose up -d
docker compose exec recordtree-web mega-login
docker compose exec recordtree-web recordtree doctor
```

Open:

```text
http://127.0.0.1:7647
```

### Windows

Install Go 1.27 or later and Node.js 24, and run this in a clone of the repository:

```bat
run-install.bat
```

It builds `recordtree.exe` with the WebUI inside and creates the configuration and the database. Downloads also need an installation of MEGAcmd.

Check the environment, and start the WebUI on <http://127.0.0.1:7647>:

```powershell
.\recordtree.exe doctor
.\recordtree.exe serve
```

The [CLI guide](docs/user-guide/cli.md) describes the other commands and the build on Linux.

## Documentation

- [Documentation index](docs/README.md)
- [CLI guide](docs/user-guide/cli.md)
- [WebUI guide](docs/user-guide/webui.md)
- [Docker deployment](docs/user-guide/docker.md)
- [Troubleshooting](docs/user-guide/troubleshooting.md)
- [Architecture](docs/maintainer-guide/architecture.md)
- [Data contract](docs/maintainer-guide/data-contract.md)
- [Testing guide](docs/maintainer-guide/testing.md)

## Safety Notes

- Do not commit real exports, downloaded files, MEGA credentials, or runtime databases.
- Keep sensitive manual-test data under `real_test/`; that path is ignored by Git.
- `config/` holds the database, logs, and, in Docker WebUI runs, the MEGAcmd login session under `config/mega`. Treat it as sensitive.

## License

RecordTree is licensed under the GNU Affero General Public License v3.0 only (`AGPL-3.0-only`). See [LICENSE](LICENSE) for the full text.

## Development

The program is written in Go and the WebUI in TypeScript with React. Build both and run the tests:

```bash
make build
make go-test
```

[Local development](docs/development/local.md) describes the setup, the dev server of the WebUI, and a demo library.
