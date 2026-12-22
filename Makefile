.PHONY: build go-lint go-test go-race web-install web-lint web-build web-dev scripts-test sensitive-check actionlint docker-build dependency-audit
.PHONY: ci-style ci-go ci-web ci

NPM ?= npm
NODE ?= node
GO ?= go
GOFMT ?= gofmt
DOCKER ?= docker
DOCKER_IMAGE ?= recordtree:dev
ACTIONLINT_VERSION ?= v1.7.12

# Builds the program with the WebUI in the repository root. Without
# web/dist/index.html it would compile too, but have no WebUI.
build: web-build
	test -f web/dist/index.html
	CGO_ENABLED=0 $(GO) build -tags webui -trimpath -o ./ ./cmd/recordtree

# gofmt -d prints what it would change and fails when there is something.
go-lint:
	$(GOFMT) -d cmd internal scripts web/embed.go
	$(GO) vet ./...
	$(GO) vet -tags webui ./cmd/... ./web

go-test:
	$(GO) test ./...

# The same tests with the race detector, which needs a C compiler.
go-race:
	$(GO) test -race ./...

web-install:
	cd web && $(NPM) ci

# The rules are in web/oxlint.config.ts.
web-lint: web-install
	cd web && $(NPM) run lint

# The build runs tsc -b first, so it is also the frontend type check.
web-build: web-install
	cd web && $(NPM) run build

web-dev: web-install
	cd web && $(NPM) run dev

scripts-test:
	$(NODE) --test scripts/check-sensitive.test.mjs

# Scans the working-tree diff against HEAD plus untracked files. Run it before
# every commit; it is deliberately not part of the CI sequence.
sensitive-check:
	$(NODE) scripts/check-sensitive.mjs

actionlint:
	$(GO) run github.com/rhysd/actionlint/cmd/actionlint@$(ACTIONLINT_VERSION)

docker-build:
	$(DOCKER) build -t $(DOCKER_IMAGE) .

# Reports known npm advisories; not part of the CI gate.
dependency-audit:
	cd web && $(NPM) audit --audit-level=moderate

ci-style: scripts-test actionlint
ci-go: go-lint go-race
ci-web: web-lint web-build
ci: ci-style ci-go ci-web docker-build
