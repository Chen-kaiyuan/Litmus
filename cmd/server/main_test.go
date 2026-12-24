package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/gin-gonic/gin"
)

func TestMainAgentServicesShareEventBroker(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatalf("解析生产装配: %v", err)
	}
	constructors := map[string]string{
		"agentRunSvc":      "NewAgentRunService",
		"pendingActionSvc": "NewPendingActionService",
	}
	seen := make(map[string]bool)
	ast.Inspect(file, func(node ast.Node) bool {
		assignment, ok := node.(*ast.AssignStmt)
		if !ok || len(assignment.Lhs) != len(assignment.Rhs) {
			return true
		}
		for i, lhs := range assignment.Lhs {
			name, ok := lhs.(*ast.Ident)
			if !ok {
				continue
			}
			constructor, wanted := constructors[name.Name]
			if !wanted {
				continue
			}
			call, ok := assignment.Rhs[i].(*ast.CallExpr)
			if !ok {
				continue
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || selector.Sel.Name != constructor {
				continue
			}
			seen[name.Name] = true
			if len(call.Args) != 2 || !isMainIdentifier(call.Args[0], "db") || !isMainIdentifier(call.Args[1], "agentEventSvc") {
				t.Errorf("%s 必须复用生产 agentEventSvc，实际参数: %T", name.Name, call.Args)
			}
		}
		return true
	})
	for name := range constructors {
		if !seen[name] {
			t.Errorf("生产装配缺少 %s 构造调用", name)
		}
	}
}

func isMainIdentifier(expr ast.Expr, name string) bool {
	identifier, ok := expr.(*ast.Ident)
	return ok && identifier.Name == name
}

// registerStatic 静态服务行为测试（SPA 缓存策略——发版后旧页面会话的可恢复性）：
//   - /assets/ 未命中 404（不回退 index.html：回退会让旧页面动态 import 拿 HTML 报
//     MIME 错误，懒加载路由打不开）
//   - 命中的 /assets/ 文件 immutable 长缓存（文件名带 hash，换内容即换名）
//   - SPA 路由与 / 回退 index.html 且 no-cache（发版后浏览器立即取新 chunk 引用）
func TestRegisterStaticCachePolicy(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	registerStaticFS(engine, fstest.MapFS{
		"dist/index.html":      {Data: []byte("<!doctype html><title>Litmus</title>")},
		"dist/assets/index.js": {Data: []byte("console.log('litmus')")},
	})
	srv := httptest.NewServer(engine)
	defer srv.Close()

	get := func(path string) *http.Response {
		t.Helper()
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("请求 %s 失败: %v", path, err)
		}
		defer resp.Body.Close()
		return resp
	}

	// /assets/ 未命中：404 而非 index.html（HTML 会让动态 import MIME 失败）
	resp := get("/assets/index-notexist.js")
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("未命中 assets 应 404, got %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Fatalf("未命中 assets 不应回退 HTML, content-type=%q", ct)
	}

	// 命中的 assets 文件：immutable 长缓存
	resp = get("/assets/index.js")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("命中 assets 应 200, got %d", resp.StatusCode)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
		t.Fatalf("命中 assets 应 immutable 长缓存, got %q", cc)
	}

	// SPA 路由回退 index.html：no-cache（发版后立即拿到新 chunk 引用）
	for _, path := range []string{"/", "/projects/123/code/reports/456"} {
		resp := get(path)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("SPA 路由 %s 应 200 回退 index.html, got %d", path, resp.StatusCode)
		}
		if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
			t.Fatalf("index.html 应 no-cache（%s）, got %q", path, cc)
		}
		if ct := resp.Header.Get("Content-Type"); ct != "text/html; charset=utf-8" {
			t.Fatalf("SPA 路由 %s 应返回 HTML, got %q", path, ct)
		}
	}
}
