FROM node:24-bookworm AS frontend

WORKDIR /src/web
COPY web/package*.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.27-bookworm AS build

WORKDIR /src

# Modules download before the source is copied, so a source change keeps their
# layer.
COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal
COPY web/embed.go ./web/
COPY --from=frontend /src/web/dist ./web/dist

# Without index.html the program compiles too, but has no WebUI.
RUN test -f web/dist/index.html
RUN CGO_ENABLED=0 go build -tags webui -trimpath -ldflags "-s -w" -o /recordtree ./cmd/recordtree

FROM debian:bookworm-slim

LABEL org.opencontainers.image.licenses="AGPL-3.0-only"

WORKDIR /app

RUN apt-get update \
    && apt-get install -y --no-install-recommends wget ca-certificates tzdata \
    && wget -O /tmp/megacmd-Debian_12_amd64.deb https://mega.nz/linux/repo/Debian_12/amd64/megacmd-Debian_12_amd64.deb \
    && apt-get install -y --no-install-recommends /tmp/megacmd-Debian_12_amd64.deb \
    && rm -f /tmp/megacmd-Debian_12_amd64.deb \
    && apt-get clean \
    && rm -rf /var/lib/apt/lists/*

COPY LICENSE ./
COPY --from=build /recordtree /usr/local/bin/recordtree

RUN mkdir -p config/logs downloads cache/uploads

EXPOSE 7647

# The program is process 1 and gets the signal of `docker stop` itself.
CMD ["recordtree", "serve", "--host", "0.0.0.0", "--port", "7647"]
