# Development Container

Use this container for one Linux environment with Go, Node, and MEGAcmd. It is separate from the production container of `docker-compose.yml`.

## What It Includes

- Go with the modules of `go.mod`
- Node 24 with the npm packages of `web/package-lock.json`
- The official Debian 12 MEGAcmd package
- A bind mount of the source, so local edits are visible inside the container
- A named volume for `/workspace/web/node_modules`
- A bind mount from `./config/mega-dev` to `/root/.megaCmd`, which preserves MEGAcmd login state

## Build

```bash
docker compose -f docker-compose.dev.yml build
```

## Start

```bash
docker compose -f docker-compose.dev.yml up -d
```

The container stays running with `sleep infinity` so you can execute test and development commands inside it.

## Run Tests And Builds

```bash
docker compose -f docker-compose.dev.yml exec recordtree-dev go test ./...
docker compose -f docker-compose.dev.yml exec recordtree-dev npm --prefix web run build
```

## Run The API And The Vite Dev Server

Open two shells:

```bash
docker compose -f docker-compose.dev.yml exec recordtree-dev go run ./cmd/recordtree serve --host 0.0.0.0
```

```bash
docker compose -f docker-compose.dev.yml exec recordtree-dev npm --prefix web run dev -- --host 0.0.0.0
```

Then open:

```text
http://127.0.0.1:5173
```

The Vite dev server passes `/api` requests on to the API inside the same container.

Both published ports bind to the host's loopback interface. The rules for [remote access](../user-guide/docker.md#remote-access) apply here too.

## MEGA Login

`doctor` should find `mega-whoami` and `mega-get`. MEGA login remains owned by MEGAcmd. Create the configuration and open the interactive shell of MEGAcmd, where you [enter the login](../user-guide/cli.md#mega-login):

```bash
docker compose -f docker-compose.dev.yml exec recordtree-dev go run ./cmd/recordtree init
docker compose -f docker-compose.dev.yml exec recordtree-dev mega-cmd
```

Then check the result:

```bash
docker compose -f docker-compose.dev.yml exec recordtree-dev go run ./cmd/recordtree doctor
```

## Notes

The project root is mounted into `/workspace`, so the container uses the same `config/` as a program that runs on the host. Do not run both at once.

After a change to `web/package-lock.json`, run `npm --prefix web ci` inside the container. Go downloads a new module on its own; rebuild the image to keep it.

Stop the container with:

```bash
docker compose -f docker-compose.dev.yml down
```

Use `docker compose -f docker-compose.dev.yml down -v` only when you intentionally want to delete the Node dependency volume. MEGAcmd login state is stored in the host directory `./config/mega-dev`; remove that directory only when you intentionally want to reset the dev-container MEGAcmd session.
