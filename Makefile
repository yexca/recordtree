.PHONY: python-install python-lint python-test go-lint go-test go-parity go-golden web-install web-build web-dev scripts-test sensitive-check actionlint docker-build dependency-audit
.PHONY: ci-style ci-python ci-go ci-web ci

UV ?= uv
NPM ?= npm
NODE ?= node
GO ?= go
GOFMT ?= gofmt
DOCKER ?= docker
DOCKER_IMAGE ?= recordtree:dev
ACTIONLINT_VERSION ?= v1.7.12

# uv.lock pins every Python package. --locked fails instead of rewriting the
# lock when it no longer matches pyproject.toml; run `uv lock` to update it.
python-install:
	$(UV) sync --locked

python-lint:
	$(UV) run --locked ruff check recordtree tests scripts

python-test:
	$(UV) run --locked pytest

# gofmt -d prints what it would change and fails when there is something.
go-lint:
	$(GOFMT) -d cmd internal web/embed.go
	$(GO) vet ./...
	$(GO) vet -tags webui ./cmd/... ./web

go-test:
	$(GO) test ./...

# Compares the Go code with the Python code directly: the golden files must be
# up to date, each side must read a database that the other one wrote, and both
# must import random workbooks, download, answer API requests, and run command
# lines alike. It needs both toolchains, so it is not part of the CI sequence.
# RECORDTREE_PYTHON_SOURCE can name a directory with another version of the
# Python code, also for go-golden.
go-parity:
	$(UV) run --locked python scripts/go_golden.py check
	RECORDTREE_PYTHON="$(UV) run --locked python" $(GO) test -count=1 -run BothImplementations ./internal/store ./internal/importer ./internal/transfer ./internal/httpapi ./internal/cli

# Rewrites the golden files from the Python code.
go-golden:
	$(UV) run --locked python scripts/go_golden.py write

web-install:
	cd web && $(NPM) ci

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

ci-style: python-lint scripts-test actionlint
ci-python: python-test
ci-go: go-lint go-test
ci-web: web-build
ci: ci-style ci-python ci-go ci-web docker-build
