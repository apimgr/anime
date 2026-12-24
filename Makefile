# Resolve project identity from IDEA.md first, then the Git remote and directory.
PROJECT_NAME := $(shell sed -n 's/^project_name:[[:space:]]*//p' IDEA.md 2>/dev/null | head -n1 | tr -d '[:space:]')
ifeq ($(PROJECT_NAME),)
PROJECT_NAME := $(shell remote=$$(git remote get-url origin 2>/dev/null); if [ -n "$$remote" ]; then basename "$$remote" .git; else basename "$(CURDIR)"; fi)
endif
PROJECT_ORG := $(shell sed -n 's/^project_org:[[:space:]]*//p' IDEA.md 2>/dev/null | head -n1 | tr -d '[:space:]')
ifeq ($(PROJECT_ORG),)
PROJECT_ORG := $(shell remote=$$(git remote get-url origin 2>/dev/null); if [ -n "$$remote" ]; then printf "%s\n" "$$remote" | sed -E 's|.*/([^/]+)/[^/]+(\.git)?$$|\1|'; else basename "$(dir $(CURDIR))"; fi)
endif
INTERNAL_NAME := $(shell sed -n 's/^internal_name:[[:space:]]*//p' IDEA.md 2>/dev/null | head -n1 | tr -d '[:space:]')
ifeq ($(INTERNAL_NAME),)
INTERNAL_NAME := $(PROJECT_NAME)
endif
VERSION ?= $(shell if [ -r release.txt ]; then version=$$(tr -d '[:space:]' < release.txt); fi; if [ -n "$$version" ]; then echo "$$version"; else git rev-parse --short=7 HEAD 2>/dev/null || echo devel; fi)
COMMIT_ID := $(shell git rev-parse --short=7 HEAD 2>/dev/null || echo N/A)
BUILD_EPOCH := $(shell date -u +%s)
BUILD_DATE := $(shell date -u -d @$(BUILD_EPOCH) +"%Y-%m-%dT%H:%M:%SZ")
OFFICIAL_SITE := $(shell if [ -f site.txt ]; then cat site.txt; else echo "$${OFFICIAL_SITE:-}"; fi)
PROJECT_TMP_DIR ?= $(if $(TMPDIR),$(TMPDIR),$(HOME)/.local/tmp)/$(PROJECT_ORG)/$(INTERNAL_NAME)
BINDIR := $(PROJECT_TMP_DIR)/go/bin
RELDIR := $(PROJECT_TMP_DIR)/go/release
PLATFORMS ?= linux/amd64,linux/arm64,darwin/amd64,darwin/arm64,windows/amd64,windows/arm64,freebsd/amd64,freebsd/arm64
GO_CACHE ?= $(PROJECT_TMP_DIR)/go/mod
GO_BUILD ?= $(PROJECT_TMP_DIR)/go/build
export PROJECT_TMP_DIR GO_CACHE GO_BUILD
DOCKER_MEM ?= 8g
DOCKER_CPUS ?= 2
DOCKER_TIMEOUT ?= 3600
REGISTRY ?= ghcr.io/$(PROJECT_ORG)/$(PROJECT_NAME)
LDFLAGS := -s -w -X 'main.Version=$(VERSION)' -X 'main.CommitID=$(COMMIT_ID)' -X 'main.BuildEpoch=$(BUILD_EPOCH)' -X 'main.OfficialSite=$(OFFICIAL_SITE)'
DEBUG_LDFLAGS := -X 'main.Version=$(VERSION)' -X 'main.CommitID=$(COMMIT_ID)' -X 'main.BuildEpoch=$(BUILD_EPOCH)' -X 'main.OfficialSite=$(OFFICIAL_SITE)'
CLIENT_LDFLAGS := -s -w -X 'main.Version=$(VERSION)' -X 'main.CommitID=$(COMMIT_ID)' -X 'main.BuildEpoch=$(BUILD_EPOCH)'
DEBUG_CLIENT_LDFLAGS := -X 'main.Version=$(VERSION)' -X 'main.CommitID=$(COMMIT_ID)' -X 'main.BuildEpoch=$(BUILD_EPOCH)'
DEBUG_GCFLAGS := all=-N -l
GO_DOCKER_RUN := timeout -k 30 $(DOCKER_TIMEOUT) docker run --rm --no-healthcheck \
	--name $(PROJECT_NAME)-$$(head -c6 /dev/urandom | od -An -tx1 | tr -d ' \n' | cut -c1-8) \
	--memory=$(DOCKER_MEM) --cpus=$(DOCKER_CPUS) --cpu-shares=256 \
	-v "$(CURDIR):/app" -v "$(GO_CACHE):/usr/local/share/go/pkg/mod" \
	-v "$(GO_BUILD):/usr/local/share/go/cache" -v "$(PROJECT_TMP_DIR):$(PROJECT_TMP_DIR)" -w /app \
	-e CGO_ENABLED=0 -e GOFLAGS=-buildvcs=false
GO_DOCKER := $(GO_DOCKER_RUN) casjaysdev/go:latest

.DEFAULT_GOAL := help
.PHONY: build test release docker clean help

build: clean
	@mkdir -p "$(BINDIR)" "$(GO_CACHE)" "$(GO_BUILD)"
	@$(GO_DOCKER_RUN) -e BUILD_LDFLAGS="$(DEBUG_LDFLAGS)" -e CLIENT_BUILD_LDFLAGS="$(DEBUG_CLIENT_LDFLAGS)" -e BUILD_GCFLAGS="$(DEBUG_GCFLAGS)" casjaysdev/go:latest sh -c ' \
		set -e; go mod tidy; go mod download; go generate ./src/swagger ./src/graphql; \
		GOOS=$$(go env GOOS) GOARCH=$$(go env GOARCH) go build -buildvcs=false -gcflags "$$BUILD_GCFLAGS" -ldflags "$$BUILD_LDFLAGS" -o $(BINDIR)/$(PROJECT_NAME) ./src; \
		GOOS=$$(go env GOOS) GOARCH=$$(go env GOARCH) go build -buildvcs=false -gcflags "$$BUILD_GCFLAGS" -ldflags "$$CLIENT_BUILD_LDFLAGS" -o $(BINDIR)/$(PROJECT_NAME)-cli ./src/client; \
		for platform in $$(echo "$(PLATFORMS)" | tr "," " "); do \
			os=$${platform%/*}; arch=$${platform#*/}; ext=""; [ "$$os" = windows ] && ext=.exe; \
			GOOS=$$os GOARCH=$$arch go build -buildvcs=false -gcflags "$$BUILD_GCFLAGS" -ldflags "$$BUILD_LDFLAGS" -o $(BINDIR)/$(PROJECT_NAME)-$$os-$$arch$$ext ./src; \
			GOOS=$$os GOARCH=$$arch go build -buildvcs=false -gcflags "$$BUILD_GCFLAGS" -ldflags "$$CLIENT_BUILD_LDFLAGS" -o $(BINDIR)/$(PROJECT_NAME)-cli-$$os-$$arch$$ext ./src/client; \
		done'

release:
	@mkdir -p "$(RELDIR)" "$(GO_CACHE)" "$(GO_BUILD)"
	@if [ -d "$(RELDIR)" ]; then rm -r -- "$(RELDIR)"; fi; mkdir -p "$(RELDIR)"
	@$(GO_DOCKER_RUN) -e BUILD_LDFLAGS="$(LDFLAGS)" -e CLIENT_BUILD_LDFLAGS="$(CLIENT_LDFLAGS)" casjaysdev/go:latest sh -c ' \
		set -e; go mod tidy; go mod download; go generate ./src/swagger ./src/graphql; \
		for platform in $$(echo "$(PLATFORMS)" | tr "," " "); do \
			os=$${platform%/*}; arch=$${platform#*/}; ext=""; [ "$$os" = windows ] && ext=.exe; \
			GOOS=$$os GOARCH=$$arch go build -buildvcs=false -trimpath -ldflags "$$BUILD_LDFLAGS" -o $(RELDIR)/$(PROJECT_NAME)-$$os-$$arch$$ext ./src; \
			GOOS=$$os GOARCH=$$arch go build -buildvcs=false -trimpath -ldflags "$$CLIENT_BUILD_LDFLAGS" -o $(RELDIR)/$(PROJECT_NAME)-cli-$$os-$$arch$$ext ./src/client; \
		done'
	@echo "$(VERSION)" > "$(RELDIR)/version.txt"
	@mkdir -p "$(PROJECT_TMP_DIR)/runs"
	@archive_list=$$(mktemp "$(PROJECT_TMP_DIR)/runs/$(INTERNAL_NAME)-XXXXXX"); \
		trap 'rm -- "$$archive_list"' EXIT; \
		git ls-files --cached --others --exclude-standard -z > "$$archive_list"; \
		tar --ignore-failed-read --exclude='.git' --exclude='.github' --exclude='.gitea' --exclude='.forgejo' --exclude='binaries' --exclude='releases' --exclude='*.tar.gz' --null --files-from="$$archive_list" -czf "$(RELDIR)/$(PROJECT_NAME)-$(VERSION)-source.tar.gz"
	@cd "$(RELDIR)" && files="$$(ls)" && sha256sum $$files > sha256.txt && sha512sum $$files > sha512.txt

docker:
	@docker buildx version >/dev/null
	@docker buildx create --name multiarch-builder --use 2>/dev/null || docker buildx use multiarch-builder
	@docker buildx build --file docker/Dockerfile --load --build-arg VERSION="$(VERSION)" --build-arg BUILD_DATE="$(BUILD_DATE)" --build-arg BUILD_EPOCH="$(BUILD_EPOCH)" --build-arg COMMIT_ID="$(COMMIT_ID)" --build-arg OFFICIAL_SITE="$(OFFICIAL_SITE)" --tag "$(REGISTRY):$(VERSION)" --tag "$(REGISTRY):latest" .
	@docker run --rm --entrypoint sh "$(REGISTRY):$(VERSION)" -c 'for c in bash curl tor i2pd tini; do command -v "$$c" || exit 1; done'
	@tests/image_check.sh "$(REGISTRY):$(VERSION)"

test:
	@mkdir -p "$(GO_CACHE)" "$(GO_BUILD)" "$(PROJECT_TMP_DIR)/runs"
	@$(GO_DOCKER) sh -c ' \
		set -e; covdir=$$(mktemp -d "$(PROJECT_TMP_DIR)/runs/$(INTERNAL_NAME)-XXXXXX"); \
		trap "rm -r -- $$covdir" EXIT; export TMPDIR="$$covdir"; \
		go mod download && go generate ./src/swagger ./src/graphql && go vet ./... && staticcheck ./... && GOMEMLIMIT=4GiB govulncheck ./... && \
		if ls tests/*.sh >/dev/null 2>&1; then shellcheck tests/*.sh && shfmt -d -i 2 -ci tests/*.sh; fi && \
		mkdir -p "$$covdir/data" && TMPDIR="$$covdir" go test -timeout 30m -cover ./... -args -test.gocoverdir="$$covdir/data" && \
		go tool covdata textfmt -i="$$covdir/data" -o="$$covdir/coverage.out" && \
		coverage=$$(go tool cover -func=$$covdir/coverage.out | awk "/^total:/ { gsub(\"%\", \"\", \$$3); print \$$3 }") && \
		echo "Coverage: $$coverage% (minimum 60%)" && awk -v coverage="$$coverage" "BEGIN { if (coverage+0 < 60) exit 1 }"'
	@./tests/run_tests.sh

clean:
	@if [ -d "$(BINDIR)" ]; then rm -r -- "$(BINDIR)"; fi; if [ -d "$(RELDIR)" ]; then rm -r -- "$(RELDIR)"; fi

help:
	@echo "Targets:"
	@echo "  build    Debug binaries for all platforms to $(BINDIR)/"
	@echo "  test     Quality gates, unit tests, coverage and basic binary checks"
	@echo "  release  Production binaries, source archive and checksums to $(RELDIR)/"
	@echo "  docker   Build and check the host-platform image locally (no push)"
	@echo "  clean    Remove $(BINDIR)/ and $(RELDIR)/"
	@echo "  help     This list (default)"
