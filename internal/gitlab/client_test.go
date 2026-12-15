package gitlab

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// glReq 假 GitLab 收到的一次请求记录（供测试主体断言请求形态）。
type glReq struct {
	Method  string
	Path    string // 转义后路径（%2F 保留，可断言按路径查项目的编码）
	Page    string // diffs 请求的 page query（非 diffs 请求为空）
	PerPage string // diffs 请求的 per_page query
	Auth    string
}

// fakeGitlab 请求记录器（handler goroutine 写、测试主体读，mutex 保护）。
type fakeGitlab struct {
	mu   sync.Mutex
	reqs []glReq
}

func (f *fakeGitlab) record(r *http.Request) {
	q := r.URL.Query()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs = append(f.reqs, glReq{
		Method: r.Method, Path: r.URL.EscapedPath(),
		Page: q.Get("page"), PerPage: q.Get("per_page"),
		Auth: r.Header.Get("Authorization"),
	})
}

func (f *fakeGitlab) requests() []glReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]glReq(nil), f.reqs...)
}

// diffsBody 拼接 MR diffs 接口响应（n 个条目，每个条目的 patch 文本相同）。
func diffsBody(n int, patch string) string {
	var b strings.Builder
	b.WriteString("[")
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"old_path":"f%d.go","new_path":"f%d.go","diff":%s}`, i, i, strconv.Quote(patch))
	}
	b.WriteString("]")
	return b.String()
}

// TestGetProjectByPath 按路径查项目：路径段 %2F 转义 + Bearer 鉴权头 + 200 映射 id；
// 404 返回带状态码的 HTTPError；响应缺 id 报错。
func TestGetProjectByPath(t *testing.T) {
	f := &fakeGitlab{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.EscapedPath() == "/api/v4/projects/no%2Fsuch" {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"404 Project Not Found"}`)
			return
		}
		if r.URL.EscapedPath() == "/api/v4/projects/empty%2Fid" {
			fmt.Fprint(w, `{"name": "no-id"}`)
			return
		}
		fmt.Fprint(w, `{"id": 42, "name": "litmus", "path_with_namespace": "karl/litmus"}`)
	}))
	t.Cleanup(srv.Close)

	c := NewClient(srv.URL, "glpat-unit-token")
	p, err := c.GetProjectByPath(context.Background(), "karl/litmus")
	if err != nil {
		t.Fatalf("按路径查项目不应报错: %v", err)
	}
	if p.ID != 42 || p.Name != "litmus" || p.PathWithNamespace != "karl/litmus" {
		t.Fatalf("项目字段映射异常: %+v", p)
	}
	// 请求形态断言：GET + 路径段 %2F 转义保留 + Bearer token
	reqs := f.requests()
	if len(reqs) == 0 {
		t.Fatal("应记录到请求")
	}
	if reqs[0].Method != http.MethodGet {
		t.Fatalf("请求方法 = %s, 期望 GET", reqs[0].Method)
	}
	if reqs[0].Path != "/api/v4/projects/karl%2Flitmus" {
		t.Fatalf("请求路径 = %q, 期望 %q（斜杠转义保留）", reqs[0].Path, "/api/v4/projects/karl%2Flitmus")
	}
	if reqs[0].Auth != "Bearer glpat-unit-token" {
		t.Fatalf("鉴权头 = %q, 期望 %q", reqs[0].Auth, "Bearer glpat-unit-token")
	}

	// 404 → HTTPError 带状态码，错误文案含状态码
	var httpErr *HTTPError
	_, err = c.GetProjectByPath(context.Background(), "no/such")
	if err == nil {
		t.Fatal("404 应返回错误")
	}
	if !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusNotFound {
		t.Fatalf("错误应为 HTTPError(404): %v", err)
	}
	if !strings.Contains(err.Error(), strconv.Itoa(http.StatusNotFound)) {
		t.Fatalf("错误文案应含状态码 404: %s", err.Error())
	}
	if httpErr.Op != opGetProject {
		t.Fatalf("HTTPError.Op = %q, 期望 %q", httpErr.Op, opGetProject)
	}

	// 响应缺 id（id=0）→ 明确报错
	if _, err := c.GetProjectByPath(context.Background(), "empty/id"); err == nil ||
		!strings.Contains(err.Error(), "缺少 id") {
		t.Fatalf("缺 id 错误 = %v, 期望含「缺少 id」", err)
	}
}

// TestGetMergeRequest MR 元信息：字段映射（iid/title/author/分支/web_url/state）与
// 请求路径；404 返回 HTTPError。
func TestGetMergeRequest(t *testing.T) {
	f := &fakeGitlab{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.EscapedPath() != "/api/v4/projects/42/merge_requests/51" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprint(w, `{"iid": 51, "title": "重构登录服务并修复并发计数", `+
			`"author": {"name": "karl"}, "source_branch": "feat/login-rework", `+
			`"target_branch": "main", "web_url": "https://gitlab.test/karl/litmus/-/merge_requests/51", `+
			`"state": "opened"}`)
	}))
	t.Cleanup(srv.Close)

	c := NewClient(srv.URL, "glpat-unit-token")
	mr, err := c.GetMergeRequest(context.Background(), 42, 51)
	if err != nil {
		t.Fatalf("取 MR 详情不应报错: %v", err)
	}
	if mr.IID != 51 || mr.Title != "重构登录服务并修复并发计数" || mr.Author != "karl" ||
		mr.SourceBranch != "feat/login-rework" || mr.TargetBranch != "main" ||
		mr.WebURL != "https://gitlab.test/karl/litmus/-/merge_requests/51" || mr.State != "opened" {
		t.Fatalf("MR 字段映射异常: %+v", mr)
	}
	reqs := f.requests()
	if len(reqs) != 1 || reqs[0].Path != "/api/v4/projects/42/merge_requests/51" ||
		reqs[0].Auth != "Bearer glpat-unit-token" {
		t.Fatalf("请求形态异常: %+v", reqs)
	}

	// 404 → HTTPError
	var httpErr *HTTPError
	_, err = c.GetMergeRequest(context.Background(), 42, 999)
	if err == nil || !errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusNotFound {
		t.Fatalf("MR 404 错误应为 HTTPError(404): %v", err)
	}
}

// newDiffsServer 建 diffs 专用假 GitLab（按 page 分发响应，page 响应由参数注入；
// 记录 page/per_page 供断言）。
func newDiffsServer(t *testing.T, f *fakeGitlab, resp func(page string) string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		if !strings.HasSuffix(r.URL.Path, "/diffs") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, resp(r.URL.Query().Get("page")))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestGetMRDiffsSinglePage 单页 diffs（条目数不足 per_page 视为末页）：统计文件数/行数、
// 拼接 patch 文本、请求带 per_page=100 且仅拉一页。
func TestGetMRDiffsSinglePage(t *testing.T) {
	f := &fakeGitlab{}
	srv := newDiffsServer(t, f, func(page string) string {
		return diffsBody(3, "+ 单行修改\n") // 3 条目不足 100 → 末页
	})

	c := NewClient(srv.URL, "glpat-unit-token")
	diffs, err := c.GetMRDiffs(context.Background(), 42, 51)
	if err != nil {
		t.Fatalf("拉取 diffs 不应报错: %v", err)
	}
	if diffs.Files != 3 {
		t.Fatalf("文件数 = %d, 期望 3", diffs.Files)
	}
	if diffs.Lines != 6 { // 每条 patch 2 行（\n 计 1 + 残行 1）× 3 条
		t.Fatalf("行数 = %d, 期望 6", diffs.Lines)
	}
	if diffs.Truncated {
		t.Fatal("小 diff 不应截断")
	}
	if want := strings.Repeat("+ 单行修改\n\n", 3); diffs.Text != want {
		t.Fatalf("diff 文本拼接异常: %q", diffs.Text)
	}
	reqs := f.requests()
	if len(reqs) != 1 {
		t.Fatalf("请求数 = %d, 期望 1（不足一页即末页）: %+v", len(reqs), reqs)
	}
	if reqs[0].Page != "1" || reqs[0].PerPage != strconv.Itoa(mrDiffsPerPage) {
		t.Fatalf("请求 query 异常: page=%q per_page=%q, 期望 page=1 per_page=%d",
			reqs[0].Page, reqs[0].PerPage, mrDiffsPerPage)
	}
}

// TestGetMRDiffsPagination 两页分页累积：首页满页（100 条目）继续拉第二页，条目累积；
// query 断言 per_page=100、page 递增。
func TestGetMRDiffsPagination(t *testing.T) {
	f := &fakeGitlab{}
	srv := newDiffsServer(t, f, func(page string) string {
		switch page {
		case "1": // 首页满页 → 触发第二页
			return diffsBody(mrDiffsPerPage, "+x\n")
		case "2": // 第二页 2 条（不足一页 → 末页）
			return diffsBody(2, "+y\n")
		default:
			return `[]`
		}
	})

	c := NewClient(srv.URL, "glpat-unit-token")
	diffs, err := c.GetMRDiffs(context.Background(), 42, 51)
	if err != nil {
		t.Fatalf("分页拉取不应报错: %v", err)
	}
	if diffs.Files != mrDiffsPerPage+2 {
		t.Fatalf("累积文件数 = %d, 期望 %d", diffs.Files, mrDiffsPerPage+2)
	}
	if diffs.Truncated {
		t.Fatal("远低于阈值不应截断")
	}
	if !strings.Contains(diffs.Text, "+x\n") || !strings.Contains(diffs.Text, "+y\n") {
		t.Fatal("两页 patch 均应拼入文本")
	}
	reqs := f.requests()
	if len(reqs) != 2 {
		t.Fatalf("请求数 = %d, 期望 2: %+v", len(reqs), reqs)
	}
	for i, want := range []string{"1", "2"} {
		if reqs[i].Page != want || reqs[i].PerPage != strconv.Itoa(mrDiffsPerPage) {
			t.Fatalf("第 %d 次请求 query 异常: %+v（期望 page=%s per_page=%d）", i+1, reqs[i], want, mrDiffsPerPage)
		}
	}
}

// TestGetMRDiffsLargeFileNotTruncated 大行数不再触发截断（全量分块审查后仅单文件
// 字节/总量上限生效）：3001 行单文件完整保留，Patches 与 Text 均为全量。
func TestGetMRDiffsLargeFileNotTruncated(t *testing.T) {
	f := &fakeGitlab{}
	srv := newDiffsServer(t, f, func(string) string {
		// 单条 patch 3001 行（\n 计 3000 + 残行 1），旧 3000 行阈值在分块模式下已移除
		return diffsBody(1, strings.Repeat("+x\n", 3000))
	})

	c := NewClient(srv.URL, "glpat-unit-token")
	diffs, err := c.GetMRDiffs(context.Background(), 42, 51)
	if err != nil {
		t.Fatalf("全量拉取不应报错: %v", err)
	}
	if diffs.Truncated {
		t.Fatal("仅超行数（字节未超限）不应截断")
	}
	if diffs.Lines != 3001 || diffs.Files != 1 || len(diffs.Patches) != 1 { // 行数口径：\n 计数 + 残行
		t.Fatalf("全量统计异常: files=%d lines=%d patches=%d", diffs.Files, diffs.Lines, len(diffs.Patches))
	}
	if diffs.Patches[0].Patch != strings.Repeat("+x\n", 3000) {
		t.Fatalf("patch 应完整保留: %d 字节", len(diffs.Patches[0].Patch))
	}
	if diffs.Patches[0].Path != "f0.go" {
		t.Fatalf("路径应取 new_path: %q", diffs.Patches[0].Path)
	}
}

// TestGetMRDiffsTruncateByBytes 单文件超 500KB 内部截断：该文件 Truncated=true、patch
// 截到 500KB，其余文件不受影响，Truncated 反映"有内容未完整送审"。
func TestGetMRDiffsTruncateByBytes(t *testing.T) {
	f := &fakeGitlab{}
	big := strings.Repeat("a", 600*1024) // 单行无换行，仅触发字节阈值
	srv := newDiffsServer(t, f, func(string) string {
		return `[{"old_path":"f0.go","new_path":"f0.go","diff":` + strconv.Quote(big) + `},` +
			`{"old_path":"f1.go","new_path":"f1.go","diff":"+ok\n"}]`
	})

	c := NewClient(srv.URL, "glpat-unit-token")
	diffs, err := c.GetMRDiffs(context.Background(), 42, 51)
	if err != nil {
		t.Fatalf("字节截断路径不应报错: %v", err)
	}
	if !diffs.Truncated {
		t.Fatal("超 500KB 单文件应置 truncated=true")
	}
	if len(diffs.Patches) != 2 || diffs.Files != 2 {
		t.Fatalf("文件数 = %d, patches = %d, 期望均 2", diffs.Files, len(diffs.Patches))
	}
	if !diffs.Patches[0].Truncated || diffs.Patches[1].Truncated {
		t.Fatalf("截断标记异常: p0=%v p1=%v, 期望仅 p0", diffs.Patches[0].Truncated, diffs.Patches[1].Truncated)
	}
	if len(diffs.Patches[0].Patch) != maxDiffBytes {
		t.Fatalf("f0 patch 长度 = %d, 期望截到 %d", len(diffs.Patches[0].Patch), maxDiffBytes)
	}
	if !strings.Contains(diffs.Text, "+ok\n") {
		t.Fatal("f1 patch 不应受 f0 截断影响")
	}
	if diffs.Lines != 1+2 { // f0 单行 + f1 两行（\n 计 1 + 残行 1）
		t.Fatalf("行数 = %d, 期望 3", diffs.Lines)
	}
}

// TestGetMRDiffsTotalCapDrop 保留内容累计超总量安全上限后仅计数不再保留：dropped 计数、
// 全量 Files/Lines 统计保留、Truncated=true。
func TestGetMRDiffsTotalCapDrop(t *testing.T) {
	old := maxTotalDiffBytes
	maxTotalDiffBytes = 4096 // 收窄注入极端场景
	t.Cleanup(func() { maxTotalDiffBytes = old })

	patch := strings.Repeat("+x\n", 700) // 2100B，单文件低于 4KB 预算
	f := &fakeGitlab{}
	srv := newDiffsServer(t, f, func(string) string { return diffsBody(2, patch) })

	c := NewClient(srv.URL, "glpat-unit-token")
	diffs, err := c.GetMRDiffs(context.Background(), 42, 51)
	if err != nil {
		t.Fatalf("总量上限路径不应报错: %v", err)
	}
	if !diffs.Truncated || diffs.Dropped != 1 {
		t.Fatalf("超出总量上限应 truncated 且 dropped=1: truncated=%v dropped=%d", diffs.Truncated, diffs.Dropped)
	}
	if diffs.Files != 2 || len(diffs.Patches) != 1 {
		t.Fatalf("Files = %d, Patches = %d, 期望 2/1（丢弃文件仅计数）", diffs.Files, len(diffs.Patches))
	}
	if diffs.Lines != 1402 { // 每条 701 行 × 2
		t.Fatalf("行数 = %d, 期望 1402（全量统计含被丢弃文件）", diffs.Lines)
	}
}

// TestGetMRDiffsMaxPages 拉满最大页数仍是满页 → 兜底置 truncated（可能仍有剩余页）。
func TestGetMRDiffsMaxPages(t *testing.T) {
	old := mrDiffsMaxPages
	mrDiffsMaxPages = 2
	t.Cleanup(func() { mrDiffsMaxPages = old })

	f := &fakeGitlab{}
	srv := newDiffsServer(t, f, func(string) string {
		return diffsBody(mrDiffsPerPage, "+x\n") // 恒满页，永不出现不足一页的末页
	})

	c := NewClient(srv.URL, "glpat-unit-token")
	diffs, err := c.GetMRDiffs(context.Background(), 42, 51)
	if err != nil {
		t.Fatalf("最大页数路径不应报错: %v", err)
	}
	if !diffs.Truncated {
		t.Fatal("拉满最大页数且满页应置 truncated=true")
	}
	if n := len(f.requests()); n != 2 {
		t.Fatalf("请求数 = %d, 期望 2（到达兜底上限即停）", n)
	}
	if diffs.Files != mrDiffsPerPage*2 {
		t.Fatalf("文件数 = %d, 期望 %d", diffs.Files, mrDiffsPerPage*2)
	}
}

// TestGetMRDiffsEmpty 空 diffs：0 文件、空文本、不截断（单页空响应即结束）。
func TestGetMRDiffsEmpty(t *testing.T) {
	f := &fakeGitlab{}
	srv := newDiffsServer(t, f, func(string) string { return `[]` })

	c := NewClient(srv.URL, "glpat-unit-token")
	diffs, err := c.GetMRDiffs(context.Background(), 42, 51)
	if err != nil {
		t.Fatalf("空 diffs 不应报错: %v", err)
	}
	if diffs.Files != 0 || diffs.Text != "" || diffs.Lines != 0 || diffs.Truncated {
		t.Fatalf("空 diffs 统计异常: %+v", diffs)
	}
	if n := len(f.requests()); n != 1 {
		t.Fatalf("请求数 = %d, 期望 1（空响应即末页）", n)
	}
}

// TestClientCtxCancelAndResponseLimit 请求守卫：ctx 取消透传错误（同语义覆盖超时路径）；
// 响应体超 1MB 读取上限被 LimitReader 截断 → JSON 解析失败报错（不无限读流）。
func TestClientCtxCancelAndResponseLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id": 42}`)
	}))
	t.Cleanup(srv.Close)

	c := NewClient(srv.URL, "glpat-unit-token")

	// ctx 已取消 → 请求失败且错误链含 context.Canceled（http.Client 超时同为透传语义）
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.GetProjectByPath(ctx, "karl/litmus")
	if err == nil {
		t.Fatal("ctx 取消后请求应失败")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("错误链应含 context.Canceled: %v", err)
	}

	// 响应体超 1MB：只读取上限内的字节 → JSON 不完整 → 解析失败错误
	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id": 42, "pad": "`+strings.Repeat("x", 2*maxResponseBytes)+`"}`)
	}))
	t.Cleanup(big.Close)
	c2 := NewClient(big.URL, "glpat-unit-token")
	_, err = c2.GetProjectByPath(context.Background(), "karl/litmus")
	if err == nil {
		t.Fatal("超 1MB 响应应解析失败报错")
	}
	if !strings.Contains(err.Error(), "解析 GitLab 项目响应失败") {
		t.Fatalf("错误应为响应解析失败: %v", err)
	}
	// 错误摘要应被截断到 snippet 上限（防超长错误消息）
	if len(err.Error()) > snippetLimit+512 {
		t.Fatalf("错误文案超长（未走 snippet 截断）: %d 字符", len(err.Error()))
	}
}

// TestBranchEndpoints 分支输入形态三接口（M7 扩展）：GetProjectDefaultBranch（default_branch
// 字段/缺失报错）、GetBranchHead（commits 首条 title+author_name/空数组报错/404 透传）、
// CompareBranch（diffs 拼接与统计/compare_timeout 报错/请求形态断言）。
func TestBranchEndpoints(t *testing.T) {
	f := &fakeGitlab{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.EscapedPath() {
		case "/api/v4/projects/42":
			fmt.Fprint(w, `{"id": 42, "default_branch": "main", "name": "litmus"}`)
		case "/api/v4/projects/43": // default_branch 缺失
			fmt.Fprint(w, `{"id": 43, "name": "no-default"}`)
		case "/api/v4/projects/42/repository/commits":
			if r.URL.Query().Get("ref_name") != "version/1.2.0" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			fmt.Fprint(w, `[{"title": "新增分支特性文件", "author_name": "karl"}]`)
		case "/api/v4/projects/42/repository/compare":
			if r.URL.Query().Get("from") != "main" || r.URL.Query().Get("to") != "version/1.2.0" {
				fmt.Fprint(w, `{"compare_timeout": false, "diffs": []}`)
				return
			}
			fmt.Fprint(w, `{"compare_timeout": false, "diffs": [
				{"old_path": "README.md", "new_path": "README.md", "diff": "@@ -1 +1 @@\n-初始内容\n+分支重构后的内容\n"},
				{"old_path": "feature.txt", "new_path": "feature.txt", "diff": "@@ -0,0 +1 @@\n+分支新文件内容\n"}]}`)
		case "/api/v4/projects/44/repository/compare": // compare_timeout=true
			fmt.Fprint(w, `{"compare_timeout": true, "diffs": []}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL, "glpat-unit-token")

	// 默认分支：字段映射与缺失报错
	def, err := c.GetProjectDefaultBranch(context.Background(), 42)
	if err != nil || def != "main" {
		t.Fatalf("GetProjectDefaultBranch = (%q, %v), 期望 (main, nil)", def, err)
	}
	if _, err := c.GetProjectDefaultBranch(context.Background(), 43); err == nil ||
		!strings.Contains(err.Error(), "default_branch") {
		t.Fatalf("default_branch 缺失应报错: %v", err)
	}

	// 分支头元信息：首条 title+author_name；ref 不存在 404 透传为 HTTPError
	title, author, err := c.GetBranchHead(context.Background(), 42, "version/1.2.0")
	if err != nil || title != "新增分支特性文件" || author != "karl" {
		t.Fatalf("GetBranchHead = (%q, %q, %v)", title, author, err)
	}
	var httpErr *HTTPError
	if _, _, err := c.GetBranchHead(context.Background(), 42, "no-such-branch"); err == nil ||
		!errors.As(err, &httpErr) || httpErr.StatusCode != http.StatusNotFound {
		t.Fatalf("分支 404 应为 HTTPError(404): %v", err)
	}

	// compare：diffs 拼接与统计（2 文件、不截断）；compare_timeout → 明确错误
	diffs, err := c.CompareBranch(context.Background(), 42, "main", "version/1.2.0")
	if err != nil {
		t.Fatalf("CompareBranch 不应报错: %v", err)
	}
	if diffs.Files != 2 || diffs.Lines < 6 || diffs.Truncated {
		t.Fatalf("compare 统计异常: files=%d lines=%d truncated=%v", diffs.Files, diffs.Lines, diffs.Truncated)
	}
	if !strings.Contains(diffs.Text, "分支重构后的内容") || !strings.Contains(diffs.Text, "分支新文件内容") {
		t.Fatalf("compare 文本应含两侧改动:\n%s", diffs.Text)
	}
	if _, err := c.CompareBranch(context.Background(), 44, "main", "feature"); err == nil ||
		!strings.Contains(err.Error(), "比较超时") {
		t.Fatalf("compare_timeout 应报「比较超时」: %v", err)
	}

	// 请求形态断言：Bearer 鉴权、from/to ref_name query、GET 方法（6 次：项目详情×2、
	// commits 成功+404、compare 正常+超时）
	reqs := f.requests()
	if len(reqs) != 6 {
		t.Fatalf("请求记录数 = %d, 期望 6: %+v", len(reqs), reqs)
	}
	last := reqs[len(reqs)-1] // compare 请求
	if last.Method != http.MethodGet || last.Path != "/api/v4/projects/44/repository/compare" ||
		last.Auth != "Bearer glpat-unit-token" {
		t.Fatalf("compare 请求形态异常: %+v", last)
	}
}
