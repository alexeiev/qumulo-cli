GO ?= go
ifndef GOOS
GOOS := $(shell $(GO) env GOHOSTOS)
endif

BIN_DIR := bin
BIN_SUFFIX := $(if $(filter windows,$(GOOS)),.exe)
IMAGE_NAME ?= qumulo-cli

export RELEASE_TAG IMAGE_NAME

.PHONY: all build build-arm64 build-amd64 image

all: build

build: build-arm64 build-amd64

build-arm64: | $(BIN_DIR)
	CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=arm64 $(GO) build -trimpath -o $(BIN_DIR)/qumulo-cli-$(GOOS)-arm64$(BIN_SUFFIX) .

build-amd64: | $(BIN_DIR)
	CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=amd64 $(GO) build -trimpath -o $(BIN_DIR)/qumulo-cli-$(GOOS)-amd64$(BIN_SUFFIX) .

image:
	@set -eu; \
	if [ -z "$$RELEASE_TAG" ]; then \
		printf '%s\n' 'Uso: make image RELEASE_TAG=vX.Y.Z' >&2; \
		exit 1; \
	fi; \
	if [ ! -f container/Dockerfile ] || [ ! -f LICENSE ]; then \
		printf '%s\n' 'O alvo image requer o Dockerfile e a licença da distribuição.' >&2; \
		exit 1; \
	fi; \
	context=$$(mktemp -d); \
	trap 'rm -rf -- "$$context"' EXIT; \
	bash scripts/build-release.sh "$$RELEASE_TAG" "$$context/dist"; \
	docker buildx build --file container/Dockerfile --load \
		--build-arg "RELEASE_TAG=$$RELEASE_TAG" \
		--tag "$$IMAGE_NAME:$$RELEASE_TAG" "$$context"

$(BIN_DIR):
	mkdir -p "$@"
