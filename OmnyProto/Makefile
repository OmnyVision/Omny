.PHONY: gen check install-tools versions compatibility

PROTOC ?= protoc
PROTOC_VERSION := 28.3
PROTOC_GEN_GO_VERSION := v1.36.12
PROTOC_GEN_GO_GRPC_VERSION := v1.6.2
GOBIN ?= $(shell go env GOPATH)/bin
export PATH := $(GOBIN):$(PATH)
export PROTOC
SCHEMAS := gateway.proto proxy.proto logs.proto
OUT ?= .

install-tools:
	GOBIN="$(GOBIN)" go install google.golang.org/protobuf/cmd/protoc-gen-go@$(PROTOC_GEN_GO_VERSION)
	GOBIN="$(GOBIN)" go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@$(PROTOC_GEN_GO_GRPC_VERSION)

versions:
	$(PROTOC) --version
	protoc-gen-go --version
	protoc-gen-go-grpc --version
	@test "$$($(PROTOC) --version)" = "libprotoc $(PROTOC_VERSION)"
	@test "$$(protoc-gen-go --version)" = "protoc-gen-go $(PROTOC_GEN_GO_VERSION)"
	@test "$$(protoc-gen-go-grpc --version)" = "protoc-gen-go-grpc $(patsubst v%,%,$(PROTOC_GEN_GO_GRPC_VERSION))"

gen: versions
	$(PROTOC) --go_out="$(OUT)" --go_opt=module=omny.dev/proto \
		--go-grpc_out="$(OUT)" --go-grpc_opt=module=omny.dev/proto $(SCHEMAS)

check:
	@set -eu; out=$$(mktemp -d); trap 'rm -rf "$$out"' EXIT; \
	$(MAKE) gen OUT="$$out"; \
	for pkg in gateway proxy logs; do diff -ru "$$pkg" "$$out/$$pkg"; done

compatibility:
	bash verify/compatibility.sh

.PHONY: go-api
go-api:
	bash verify/go-api.sh
