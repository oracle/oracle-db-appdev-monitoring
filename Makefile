ARCH           ?= $(shell uname -m)
OS_TYPE        ?= $(shell uname -s | tr '[:upper:]' '[:lower:]')
ARCH_TYPE      ?= $(subst x86_64,amd64,$(patsubst i%86,386,$(ARCH)))
GOOS           ?= $(shell go env GOOS)
GOARCH         ?= $(shell go env GOARCH)
DRIVER         ?= godror
TAGS           ?= $(DRIVER)
PLATFORM       ?= amd64
DOCKER_TARGET  ?= exporter-$(DRIVER)
CGO_ENABLED    ?= $(if $(filter godror,$(DRIVER)),1,0)
VERSION        ?= 2.5.2
LDFLAGS        := -X main.Version=$(VERSION)
GOFLAGS        := -ldflags "$(LDFLAGS) -s -w" --tags $(TAGS)
BUILD_ARGS      = --build-arg VERSION=$(VERSION)
OUTDIR          = ./dist
DRIVER_SUFFIX   = $(if $(filter oracledb,$(DRIVER)),-thin)
ARTIFACT_PREFIX = oracledb_exporter$(DRIVER_SUFFIX)-$(VERSION)
ARTIFACT_DIR    = $(ARTIFACT_PREFIX).$(GOOS)-$(GOARCH)
COMPOSE_CONFIG_FILE ?= config.yaml

IMAGE_NAME     ?= container-registry.oracle.com/database/observability-exporter
IMAGE_ID       ?= $(IMAGE_NAME):$(VERSION)
IMAGE_ID_LATEST?= $(IMAGE_NAME):latest
PLATFORM_IMAGE  = $(IMAGE_ID)$(DRIVER_SUFFIX)-$(PLATFORM)
GLIBC_VERSION   = 2.28

ORACLE_LINUX_BASE_IMAGE ?= ghcr.io/oracle/oraclelinux:8-slim
ORACLE_LINUX_RUNTIME_BASE_IMAGE ?= ghcr.io/oracle/oraclelinux:9-slim

ifeq ($(GOOS), windows)
EXT?=.exe
else
EXT?=
endif

export LD_LIBRARY_PATH

version:
	@echo "$(VERSION)"

.PHONY: go-build
go-build:
	@echo "Build $(OS_TYPE)"
	mkdir -p $(OUTDIR)/$(ARTIFACT_DIR)/
	go build $(GOFLAGS) -o $(OUTDIR)/$(ARTIFACT_DIR)/oracledb_exporter$(EXT)
	cp default-metrics.toml $(OUTDIR)/$(DIST_DIR)
	#cp teq-default-metrics.toml $(OUTDIR)/$(DIST_DIR)/default-metrics.toml
	tar -C $(OUTDIR) -czf $(OUTDIR)/$(ARTIFACT_DIR).tar.gz $(ARTIFACT_DIR)

.PHONY: go-build-linux-amd64
go-build-linux-amd64:
	CGO_ENABLED=$(CGO_ENABLED) GOOS=linux GOARCH=amd64 $(MAKE) go-build -j2

.PHONY: go-build-linux-arm64
go-build-linux-arm64:
	CGO_ENABLED=$(CGO_ENABLED) GOOS=linux GOARCH=arm64 $(MAKE) go-build -j2

.PHONY: go-build-linux-gcc-arm64
go-build-linux-gcc-arm64:
	CGO_ENABLED=$(CGO_ENABLED) CC=aarch64-linux-gnu-gcc GOOS=linux GOARCH=arm64 $(MAKE) go-build -j2

.PHONY: go-build-darwin-amd64
go-build-darwin-amd64:
	CGO_ENABLED=$(CGO_ENABLED) GOOS=darwin GOARCH=amd64 $(MAKE) go-build -j2

.PHONY: go-build-darwin-arm64
go-build-darwin-arm64:
	CGO_ENABLED=$(CGO_ENABLED) GOOS=darwin GOARCH=arm64 $(MAKE) go-build -j2

.PHONY: go-build-windows-amd64
go-build-windows-amd64:
	CGO_ENABLED=$(CGO_ENABLED) GOOS=windows GOARCH=amd64 $(MAKE) go-build -j2

.PHONY: go-build-windows-x86
go-build-windows-x86:
	CGO_ENABLED=$(CGO_ENABLED) GOOS=windows GOARCH=386 $(MAKE) go-build -j2

.PHONY: dist linux-release-archives
dist: go-build-linux-gcc-arm64 go-build-linux-amd64

linux-release-archives:
	@printf '%s\n' $(ARTIFACT_PREFIX).linux-amd64.tar.gz $(ARTIFACT_PREFIX).linux-arm64.tar.gz

go-lint:
	@echo "Linting codebase"
	docker run --rm -v $(shell pwd):/app -v ~/.cache/golangci-lint/v1.50.1:/root/.cache -w /app golangci/golangci-lint:v1.50.1 golangci-lint run -v

.PHONY: govulncheck
govulncheck:
	@echo "Run govulncheck"
	go run golang.org/x/vuln/cmd/govulncheck@latest ./...

local-build: go-build
	@true

build: docker
	@true

deps:
	go get

go-test-all: go-test go-test-oracledb

go-test-godror: go-test

go-test:
	@echo "Run tests with godror"
	GOOS=$(OS_TYPE) GOARCH=$(ARCH_TYPE) go test --tags godror -coverprofile="test-coverage.out" $$(go list ./... | grep -v /vendor/)

go-test-oracledb:
	@echo "Run tests with experimental go-oracledb"
	CGO_ENABLED=0 GOOS=$(OS_TYPE) GOARCH=$(ARCH_TYPE) go test --tags oracledb ./...

clean:
	rm -rf ./dist glibc-*.apk oracle-*.rpm

push-images:
	@make --no-print-directory push-oraclelinux-image

docker-compose-up:
	(cd docker-compose ; COMPOSE_CONFIG_FILE=$(COMPOSE_CONFIG_FILE) docker compose up -d)

docker-compose-down:
	(cd docker-compose ; docker compose down)

docker: docker-amd

docker-arm:
	@$(MAKE) PLATFORM=arm64 docker-platform

docker-amd:
	@$(MAKE) PLATFORM=amd64 docker-platform

.PHONY: docker-release-artifacts docker-platform-archive
docker-release-artifacts:
	@$(MAKE) PLATFORM=arm64 docker-platform-archive
	@$(MAKE) PLATFORM=amd64 docker-platform-archive

docker-platform-archive: docker-platform
	@set -eu; \
	artifact_dir="$(ARTIFACT_PREFIX).linux-$(PLATFORM)"; \
	mkdir -p "$(OUTDIR)/$$artifact_dir"; \
	container=$$(docker create --platform linux/$(PLATFORM) "$(PLATFORM_IMAGE)"); \
	trap 'docker rm "$$container" >/dev/null' EXIT; \
	docker cp "$$container:/oracledb_exporter" "$(OUTDIR)/$$artifact_dir/oracledb_exporter"; \
	chmod +x "$(OUTDIR)/$$artifact_dir/oracledb_exporter"; \
	tar -C "$(OUTDIR)" -czf "$(OUTDIR)/$$artifact_dir-glibc-$(GLIBC_VERSION).tar.gz" "$$artifact_dir"

docker-platform:
	@echo "Building Docker image for $(PLATFORM)..."
	docker build --no-cache --target=$(DOCKER_TARGET) \
		--platform linux/$(PLATFORM) \
		--progress=plain $(BUILD_ARGS) \
		-t "$(PLATFORM_IMAGE)" \
		--build-arg BASE_IMAGE=$(ORACLE_LINUX_BASE_IMAGE) \
		--build-arg RUNTIME_BASE_IMAGE=$(ORACLE_LINUX_RUNTIME_BASE_IMAGE) \
		--build-arg GOARCH=$(PLATFORM) \
		--build-arg CGO_ENABLED=$(CGO_ENABLED) \
		--build-arg TAGS=$(TAGS) .

push-oraclelinux-image:
	docker push $(IMAGE_ID)

# build multiarch (linux-amd64, linux-arm64) images with podman
podman-build:
	podman manifest rm $(IMAGE_ID) || true
	podman manifest create $(IMAGE_ID)
	podman build --platform linux/amd64 --manifest $(IMAGE_ID) --target $(DOCKER_TARGET) $(BUILD_ARGS) \
		--build-arg BASE_IMAGE=$(ORACLE_LINUX_BASE_IMAGE) --build-arg RUNTIME_BASE_IMAGE=$(ORACLE_LINUX_RUNTIME_BASE_IMAGE) \
		--build-arg GOARCH=amd64 --build-arg GOOS=linux --build-arg CGO_ENABLED=$(CGO_ENABLED) --build-arg TAGS=$(TAGS) .
	podman build --platform linux/arm64 --manifest $(IMAGE_ID) --target $(DOCKER_TARGET) $(BUILD_ARGS) \
		--build-arg BASE_IMAGE=$(ORACLE_LINUX_BASE_IMAGE) --build-arg RUNTIME_BASE_IMAGE=$(ORACLE_LINUX_RUNTIME_BASE_IMAGE) \
		--build-arg GOARCH=arm64 --build-arg GOOS=linux --build-arg CGO_ENABLED=$(CGO_ENABLED) --build-arg TAGS=$(TAGS) .

podman-push:
	podman manifest push $(IMAGE_ID)

podman-release: podman-build podman-push

.PHONY: version build deps go-test go-test-godror go-test-oracledb go-test-all clean docker-compose-up docker-compose-down docker docker-arm docker-platform docker-amd \
        podman-build podman-push podman-release govulncheck
