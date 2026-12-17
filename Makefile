BINARY := litmus
WEB_DIR := web

.PHONY: build test dev generate web-build dev-backend dev-frontend clean docs-spec docs-spec-check

## build: 构建前端并产出单二进制 litmus（内嵌 web/dist 与开发者文档站）
build: web-build docs-spec
	go build -o $(BINARY) ./cmd/server

## docs-spec: 刷新 docssite 内嵌的 openapi.yaml 拷贝件（单一来源 api/openapi.yaml；/docs 页运行时注入渲染，不暴露下载端点）
docs-spec:
	cp api/openapi.yaml internal/docssite/assets/openapi.yaml

## docs-spec-check: 校验文档站内嵌 OpenAPI 副本与单一来源逐字一致
docs-spec-check:
	@cmp -s api/openapi.yaml internal/docssite/assets/openapi.yaml || \
		(echo "internal/docssite/assets/openapi.yaml 与 api/openapi.yaml 不一致，请运行 make docs-spec" >&2; exit 1)

## test: 运行全部单测（Go + 前端）
test: docs-spec-check
	go test ./...
	@[ -d $(WEB_DIR)/node_modules ] || (cd $(WEB_DIR) && npm install)
	cd $(WEB_DIR) && npm run test

## generate: 从 api/openapi.yaml 重新生成服务端代码（oapi-codegen）
generate: docs-spec
	go generate ./...

## dev: 前后端并行开发模式（Ctrl-C 一并退出；前端 /api 代理到 :8080）
dev:
	@bash -c 'trap "kill 0" EXIT; \
		$(MAKE) --no-print-directory dev-backend & \
		$(MAKE) --no-print-directory dev-frontend & \
		wait'

dev-backend:
	go run ./cmd/server

dev-frontend:
	cd $(WEB_DIR) && npm run dev

web-build:
	@[ -d $(WEB_DIR)/node_modules ] || (cd $(WEB_DIR) && npm install)
	cd $(WEB_DIR) && npm run build

clean:
	rm -f $(BINARY)
