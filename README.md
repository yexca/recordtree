# RecordTree

[简体中文](README.zh-CN.md) · [Get started](#get-started) · [Command line](#command-line) · [Documentation](#documentation)

RecordTree turns the Record Tree Excel export into a searchable library on your own computer, and downloads the MEGA files you choose through MEGAcmd. It is one program with a WebUI and a CLI, and it is also available as a Docker image.

RecordTree does not crawl any website and does not store your MEGA credentials. The login stays in MEGAcmd.

## How It Works

![An Excel export is imported into RecordTree, searched there, and downloaded through MEGAcmd](docs/images/how-it-works.svg)

1. **Import** the Excel export. The library is synced to the workbook, and every link keeps its download status when you import a newer one. An import that would remove more than 10% of the records asks you first.
2. **Search** by title, actor, platform, delivery date, or download status. Each record shows how many of its links you already have.
3. **Download** single links, chosen file types, or an actor's newest records. The MEGA login and the free disk space are checked before a download starts, and an interrupted download can continue from its partial file.

## Get Started

| Run it with | You need | MEGAcmd |
| --- | --- | --- |
| [Docker](#docker) | Docker with Compose (the image is `linux/amd64` only) | Included |
| [Windows](#windows) | Go 1.27 or later, Node.js 24 | Install it yourself |
| [Linux](#linux) | Go 1.27 or later, Node.js 24, `make` | Install it yourself |

### Docker

> [!WARNING]
> The WebUI has no login, and the Compose file publishes it on all network interfaces of the host. Everyone who can reach port 7647 controls the library and the MEGA account. To allow only this computer, [bind the port to `127.0.0.1`](docs/user-guide/docker.md#open-the-webui) before you start the service.

Download [`docker-compose.yml`](docker-compose.yml) into an empty directory:

```bash
curl -fsSLO https://raw.githubusercontent.com/yexca/recordtree/main/docker-compose.yml
```

Start the published image:

```bash
docker compose up -d
```

[Docker deployment](docs/user-guide/docker.md) covers image tags, the time zone, updates, and remote access.

### Windows

In a clone of this repository, build `recordtree.exe` and create the configuration and the database:

```bat
run-install.bat
```

Start the WebUI:

```powershell
.\recordtree.exe serve
```

### Linux

In a clone of this repository:

```bash
make build
./recordtree init
./recordtree serve
```

### Your First Download

Open <http://127.0.0.1:7647>, then:

1. Log in to MEGA under **Settings > MEGAcmd**.
2. Upload the Excel export under **Import**.
3. Open a record under **Records**, check the links you want, and select **Download**.

The files arrive in `downloads/`, in a folder for the actor and the record. The [WebUI guide](docs/user-guide/webui.md) describes every page, and [Troubleshooting](docs/user-guide/troubleshooting.md) helps when a step fails.

## Command Line

The CLI works on the same library as the WebUI:

```bash
recordtree import "D:/exports/recordtree-export.xlsx"
recordtree search-title ASMR
recordtree info 123
recordtree download 123 --types mp4,m4a
recordtree download --actor 12 --count 5
recordtree doctor
```

`doctor` checks the configuration, MEGAcmd, and the MEGA login. The [CLI guide](docs/user-guide/cli.md) describes all commands, and the Docker guide shows how to [run them in the container](docs/user-guide/docker.md#import-from-the-shell).

## Your Data

Everything stays in three folders, in the directory that you run RecordTree from or that holds the Compose file:

| Folder | Contents |
| --- | --- |
| `config/` | Database, settings, logs, and backups. With Docker, also the MEGAcmd login session. |
| `downloads/` | Downloaded files |
| `cache/` | Workbooks uploaded through the WebUI |

Protect `config/` like a password: with Docker, its session gives access to your MEGA account. [Make a backup](docs/user-guide/troubleshooting.md#backups) before a large import.

## Documentation

- **Use RecordTree:** [WebUI](docs/user-guide/webui.md), [CLI](docs/user-guide/cli.md), [Docker](docs/user-guide/docker.md), [Troubleshooting](docs/user-guide/troubleshooting.md)
- **Understand and change it:** [Architecture](docs/maintainer-guide/architecture.md), [Data contract](docs/maintainer-guide/data-contract.md), [Testing](docs/maintainer-guide/testing.md), [Local development](docs/development/local.md)

The [documentation index](docs/README.md) also lists the release notes and the design documents.

## Development

The program is written in Go, and the WebUI in TypeScript with React. Build both and run the tests:

```bash
make build
make go-test
```

To try the WebUI without an export or a MEGA account, serve the [demo library](docs/development/local.md#demo-library) with invented records:

```bash
go run ./scripts/seed-demo --serve
```

Never commit real exports, databases, downloaded files, MEGA links, or credentials. The [testing guide](docs/maintainer-guide/testing.md#fixture-principles) says where to keep private test data.

## License

RecordTree is licensed under the GNU Affero General Public License v3.0 only (`AGPL-3.0-only`). See [LICENSE](LICENSE) for the full text.
