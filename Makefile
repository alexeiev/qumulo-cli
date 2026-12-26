GO ?= go
ifndef GOOS
GOOS := $(shell $(GO) env GOHOSTOS)
endif

BIN_DIR := bin
BIN_SUFFIX := $(if $(filter windows,$(GOOS)),.exe)

.PHONY: all build build-arm64 build-amd64

all: build

build: build-arm64 build-amd64

build-arm64: | $(BIN_DIR)
	CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=arm64 $(GO) build -trimpath -o $(BIN_DIR)/qumulo-cli-$(GOOS)-arm64$(BIN_SUFFIX) .

build-amd64: | $(BIN_DIR)
	CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=amd64 $(GO) build -trimpath -o $(BIN_DIR)/qumulo-cli-$(GOOS)-amd64$(BIN_SUFFIX) .

$(BIN_DIR):
	mkdir -p "$@"
