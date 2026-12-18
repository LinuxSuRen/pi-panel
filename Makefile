BINARY := bin/pi-panel
WEB_DIR := web
E2E_DIR := e2e
# release 目标矩阵，与 .goreleaser.yaml 的 goos/goarch/goarm 保持一致；
# 第三段是 GOARM，用 - 表示该目标不需要。
CROSS_TARGETS := linux/amd64/- linux/arm64/- linux/arm/6 linux/arm/7 darwin/amd64/- darwin/arm64/- windows/amd64/- windows/arm64/-
VERSION ?= $(shell git describe --tags --dirty 2>/dev/null || echo dev)
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
CGO_ENABLED ?= $(if $(filter darwin,$(shell go env GOOS)),1,0)
LDFLAGS := -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT) -X main.date=$(DATE)

.PHONY: help setup build build-web build-go run serve mock test test-go test-web cross-build e2e screenshots lint fmt clean

help: ## 显示帮助
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  \033[36m%-12s\033[0m %s\n", $$1, $$2}'

setup: ## 安装前端和端到端测试依赖
	cd $(WEB_DIR) && npm ci
	cd $(E2E_DIR) && npm ci

build-web: ## 构建 Vue 前端到 web/dist
	cd $(WEB_DIR) && npm run build

build-go: ## 编译内嵌前端的单二进制
	@mkdir -p bin
	CGO_ENABLED=$(CGO_ENABLED) go build -trimpath -ldflags "$(LDFLAGS)" -o $(BINARY) .

build: build-web build-go ## 构建前端与后端

run: build-go ## 运行 CLI
	$(BINARY) --help

serve: build ## 启动面板（读取真实 GPIO）
	$(BINARY) serve

mock: build ## 使用 mock 后端启动面板（本机开发，不操作 GPIO）
	$(BINARY) serve --backend mock --listen 127.0.0.1:8090 --data-dir ./data

test-go: ## Go 单元与 API 测试
	go test ./...

test-web: ## 前端生产构建校验
	cd $(WEB_DIR) && npm run build

test: test-go test-web ## 全量本地测试

cross-build: ## 以 release 参数（CGO_ENABLED=0）交叉编译全部目标
	@set -eu; for target in $(CROSS_TARGETS); do \
		goos=$${target%%/*}; \
		goarch=$$(echo "$$target" | cut -d/ -f2); \
		goarm=$$(echo "$$target" | cut -d/ -f3); \
		case "$$goarm" in -) goarm=;; esac; \
		printf '== %s/%s%s\n' "$$goos" "$$goarch" "$${goarm:+v$$goarm}"; \
		CGO_ENABLED=0 GOOS=$$goos GOARCH=$$goarch GOARM=$$goarm go build ./...; \
	done

e2e: build ## Playwright 端到端测试（mock 后端）
	cd $(E2E_DIR) && npm ci && npx playwright install chromium && npm test

screenshots: build ## 重新生成 README 截图（需先启动面板）
	cd $(E2E_DIR) && npm run screenshots

lint: ## gofmt 与 go vet
	@test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
	go vet ./...

fmt: ## 格式化 Go 代码
	gofmt -w .

clean: ## 清理构建产物
	rm -rf bin dist web/dist $(E2E_DIR)/.tmp $(E2E_DIR)/test-results $(E2E_DIR)/playwright-report
