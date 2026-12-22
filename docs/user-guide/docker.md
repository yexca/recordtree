# Docker Deployment

The Docker image holds RecordTree with its WebUI and the official Debian 12 MEGAcmd package.

## Images

Each release publishes the image to Docker Hub and the GitHub Container Registry:

- `yexca/recordtree`
- `ghcr.io/yexca/recordtree`

| Tag | Points to |
| --- | --- |
| `X.Y.Z`, for example `0.2.0` | That exact release |
| `X.Y`, for example `0.2` | The newest patch release of that minor version |
| `latest` | The newest release |

The image is built for `linux/amd64` only, because it installs the amd64 MEGAcmd package.

## Start

Create an empty directory and download [`docker-compose.yml`](../../docker-compose.yml) into it:

```bash
curl -fsSLO https://raw.githubusercontent.com/yexca/recordtree/main/docker-compose.yml
```

Edit `TZ` in the file to your own time zone, and decide [who can reach the WebUI](#open-the-webui). Then start the service from that directory:

```bash
docker compose pull
docker compose up -d
```

The first start creates the configuration and the database.

## Choose The Image

The file runs `yexca/recordtree:latest` unless the `RECORDTREE_IMAGE` variable names another image. To pin a release, so that an update happens only when you change the tag, put the variable in a `.env` file next to `docker-compose.yml`:

```text
RECORDTREE_IMAGE=yexca/recordtree:0.2.0
```

To update, change the tag (or keep `latest`) and run `docker compose pull` and `docker compose up -d` again. The host directories keep your data across the update.

## Open The WebUI

```text
http://127.0.0.1:7647
```

**The WebUI has no login, and the Compose file publishes its port on all network interfaces of the host.** Everyone who can reach port 7647 of this computer can read and change the library and the settings, start downloads, and use the MEGA account that is logged in.

To allow only this computer, bind the port to the loopback interface in `docker-compose.yml` and run `docker compose up -d` again:

```yaml
    ports:
      - "127.0.0.1:7647:7647"
```

### Remote Access

For access from other computers, bind the port to the loopback interface and use an SSH tunnel or a reverse proxy with HTTPS and a login. A proxy in another container can reach port 7647 over a private Docker network, without a published port.

The proxy must pass the original `Host` header on. RecordTree refuses changes that a browser sends from another website, and with a different `Host` header it can take its own WebUI for one. Pages then load, but every change fails with "RecordTree does not accept changes from other websites." In nginx, set the header in the `location` block:

```nginx
proxy_set_header Host $http_host;
```

## MEGA Login

MEGA credentials are managed by MEGAcmd, not by RecordTree. Log in on the WebUI page **Settings > MEGAcmd**, or open the interactive shell of MEGAcmd in the container and [enter the login there](cli.md#mega-login):

```bash
docker compose exec recordtree-web mega-cmd
```

`doctor` checks the result:

```bash
docker compose exec recordtree-web recordtree doctor
```

MEGAcmd keeps its state in `./config/mega`. The directory fills with MEGAcmd's own files as soon as its server starts. After a login it also holds the session, which gives access to the MEGA account without the password, so protect `./config` like a credential. `mega-logout` ends the session and removes it.

## Persistent Data

The Compose file mounts these host directories:

- `./config:/app/config`: config, SQLite database, and logs
- `./config/mega:/root/.megaCmd`: MEGAcmd state and login session
- `./downloads:/app/downloads`: downloaded files
- `./cache:/app/cache`: WebUI uploads and other files to import

Runtime data and the MEGAcmd login survive container recreation because these paths live on the host. The layout inside `config/` and `cache/` follows [Default runtime paths](cli.md#initialize).

Stop the service before you [restore a backup](troubleshooting.md#backups) of the database, because the running program keeps the file open.

## Stop

```bash
docker compose down
```

A stop first pauses the running download in MEGAcmd, which can take longer than the 10 seconds that Docker waits by default. The Compose file therefore sets `stop_grace_period: 30s`. A container that you start with `docker run` needs the same time:

```bash
docker run --stop-timeout 30 ...
```

For a container that runs without this option, pass the time to the stop:

```bash
docker stop -t 30 <container>
```

If Docker ends the container before that, the exit code is 137. The library stays intact, and the next start records the running download as [interrupted](cli.md#interrupted-downloads), so you can resume it.

## Import From The Shell

The container only sees mounted paths. To import with the CLI, put the file in `./cache` on the host and pass its container path:

```bash
docker compose exec recordtree-web recordtree import /app/cache/example.xlsx
```

## Useful Commands

```bash
docker compose logs -f recordtree-web
docker compose exec recordtree-web recordtree stats
docker compose exec recordtree-web recordtree --version
```
