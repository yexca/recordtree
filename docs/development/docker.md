# Docker Image

This guide covers building the production image from `Dockerfile` in a clone of this repository. The image builds the WebUI with Node and the program with Go, and holds both as one executable next to the official Debian 12 MEGAcmd package.

For the bind-mounted development container, use [Development container](test-container.md) instead.

## Build

```bash
make docker-build
```

The image is tagged `recordtree:dev`. Pass `DOCKER_IMAGE=...` to use another tag. The build fails when the WebUI is missing.

The versions of Go and Node in the stages follow `go.mod` and `.nvmrc`. Change them together, also in `Dockerfile.dev`.

## Run The Local Build

The repository's `docker-compose.yml` runs the image named by `RECORDTREE_IMAGE`. Point it at the local build by adding a `.env` file in the repository root:

```text
RECORDTREE_IMAGE=recordtree:dev
```

Then start it:

```bash
docker compose up -d
```

MEGA login, persistent data, and day-to-day commands are the same as for the published image; see [Docker deployment](../user-guide/docker.md).
