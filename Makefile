# codecairn 常用命令。改完代码 `make install`，本机的 hook 和定时任务立刻用上新版本。
BIN     ?= $(HOME)/.local/bin/codecairn
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/Episkey-G/codecairn/internal/cli.Version=$(VERSION)

.PHONY: build install test check fmt hygiene

build:
	go build -ldflags "$(LDFLAGS)" -o bin/codecairn ./cmd/codecairn

install:
	mkdir -p $(dir $(BIN))
	go build -ldflags "$(LDFLAGS)" -o $(BIN) ./cmd/codecairn
	@echo "已安装 $(BIN)（$(VERSION)）"

test:
	go test -race ./...

fmt:
	gofmt -w .

# 提交前：格式、vet、测试、禁用词
check:
	@test -z "$$(gofmt -l .)" || { gofmt -l .; echo "上面的文件需要 gofmt"; exit 1; }
	go vet ./...
	go test -race ./...
	sh scripts/denylist-check.sh

hygiene:
	sh scripts/denylist-check.sh
	gitleaks git --redact --no-banner .
