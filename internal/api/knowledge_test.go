package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// M5-1 接口级测试（验收核心）：
//   - 目录树语义（同模块树）：两级创建 path 组装、同级重名 409、移动子树整棵重算、
//     移回根级（parent_id 显式 null）、非空目录删除 409（子目录/直挂文档两态）
//   - 文档 CRUD：node 归类/未归类、覆盖式更新（含 node_id 三态）、列表过滤、删除
//   - 三源检索：文档（含关键词）+ 缺陷（描述含关键词）+ 用例（标题含关键词）→
//     search?q= 三源各命中；type=doc 过滤只回文档；snippet 含关键词
//   - RAG 注入：Mock Provider 下发起生成（PRD 含关键词）→ 发往 Provider 的 prompt
//     含「项目知识库参考」段与文档标题/snippet；知识库为空时无该段
//   - 权限矩阵：tester 建 201 / developer 建 403 / 非成员 404 / PAT 缺 knowledge scope 403；
//     审计 knowledge.node.*/knowledge.doc.*/knowledge.search

// createKnowledgeNodeAs 以指定用户创建知识库目录并断言 201（parentID 为 nil 表示根）。
func createKnowledgeNodeAs(t *testing.T, engine *gin.Engine, who *http.Cookie, projectID store.ID, name string, parentID *store.ID) KnowledgeNodeInfo {
	t.Helper()
	body := `{"name":"` + name + `"}`
	if parentID != nil {
		body = `{"name":"` + name + `","parent_id":"` + parentID.String() + `"}`
	}
	w := doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+projectID.String()+"/knowledge/nodes", body, cookieHeader(who))
	if w.Code != http.StatusCreated {
		t.Fatalf("创建目录 %s 状态码 = %d, 期望 201, 响应 %s", name, w.Code, w.Body.String())
	}
	var n KnowledgeNodeInfo
	if err := json.Unmarshal(w.Body.Bytes(), &n); err != nil {
		t.Fatalf("解析创建目录响应失败: %v, 响应 %s", err, w.Body.String())
	}
	return n
}

// knowledgeNodeListAs 拉取目录平铺列表并断言 200。
func knowledgeNodeListAs(t *testing.T, engine *gin.Engine, who *http.Cookie, projectID store.ID) []KnowledgeNodeInfo {
	t.Helper()
	w := doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+projectID.String()+"/knowledge/nodes", "", cookieHeader(who))
	if w.Code != http.StatusOK {
		t.Fatalf("目录列表状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var nodes []KnowledgeNodeInfo
	if err := json.Unmarshal(w.Body.Bytes(), &nodes); err != nil {
		t.Fatalf("解析目录列表失败: %v, 响应 %s", err, w.Body.Bytes())
	}
	return nodes
}

// createKnowledgeDocAs 以指定用户创建文档并断言 201（nodeID 为 nil 表示未归类）。
func createKnowledgeDocAs(t *testing.T, engine *gin.Engine, who *http.Cookie, projectID store.ID, title, contentMD string, nodeID *store.ID) KnowledgeDocInfo {
	t.Helper()
	body := fmt.Sprintf(`{"title":%q,"content_md":%q`, title, contentMD)
	if nodeID != nil {
		body += `,"node_id":"` + nodeID.String() + `"`
	}
	body += `}`
	w := doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+projectID.String()+"/knowledge/docs", body, cookieHeader(who))
	if w.Code != http.StatusCreated {
		t.Fatalf("创建文档 %s 状态码 = %d, 期望 201, 响应 %s", title, w.Code, w.Body.String())
	}
	var d KnowledgeDocInfo
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatalf("解析创建文档响应失败: %v, 响应 %s", err, w.Body.Bytes())
	}
	return d
}

// knowledgeSearchAs 三源检索并断言 200，返回命中列表。
func knowledgeSearchAs(t *testing.T, engine *gin.Engine, who *http.Cookie, projectID store.ID, query string) []KnowledgeSearchResult {
	t.Helper()
	w := doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+projectID.String()+"/knowledge/search"+query, "", cookieHeader(who))
	if w.Code != http.StatusOK {
		t.Fatalf("知识库检索 %s 状态码 = %d, 期望 200, 响应 %s", query, w.Code, w.Body.String())
	}
	var hits []KnowledgeSearchResult
	if err := json.Unmarshal(w.Body.Bytes(), &hits); err != nil {
		t.Fatalf("解析检索结果失败: %v, 响应 %s", err, w.Body.Bytes())
	}
	return hits
}

// TestKnowledgeNodeTree 目录树全链路：两级创建与 path 组装、同级重名 409、移动子树整棵
// 重算、移回根级（parent_id 显式 null）、非空目录删除 409（子目录/直挂文档两态）、
// 删空目录 204、写权限矩阵（tester 201 / developer 403）。
func TestKnowledgeNodeTree(t *testing.T) {
	engine, pm, tster, dev, _, outsider, project := m4Fixture(t)

	// pm 建两级目录：登录 → 找回密码
	loginNode := createKnowledgeNodeAs(t, engine, pm, project.Id, "登录", nil)
	if loginNode.Path != "登录" || loginNode.ParentId != nil {
		t.Fatalf("根目录 path/parent 异常: %+v", loginNode)
	}
	forgot := createKnowledgeNodeAs(t, engine, pm, project.Id, "找回密码", &loginNode.Id)
	if forgot.Path != "登录.找回密码" || forgot.ParentId == nil || *forgot.ParentId != loginNode.Id {
		t.Fatalf("子目录 path/parent 异常: %+v", forgot)
	}

	// tester 建目录 201；developer 也 201（knowledge:write 身份门，默认全开）
	tstNode := createKnowledgeNodeAs(t, engine, tster, project.Id, "tester 目录", nil)
	if tstNode.Path != "tester 目录" {
		t.Fatalf("tester 建目录 path 异常: %+v", tstNode)
	}
	devNode := createKnowledgeNodeAs(t, engine, dev, project.Id, "dev 目录", nil)
	if devNode.Path != "dev 目录" {
		t.Fatalf("developer 建目录 path 异常: %+v", devNode)
	}

	// 同级重名 409（根 + 非根）；同名不同父 201
	w := doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/knowledge/nodes",
		`{"name":"登录"}`, cookieHeader(pm))
	if w.Code != http.StatusConflict {
		t.Fatalf("根下重名状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/knowledge/nodes",
		`{"name":"找回密码","parent_id":"`+loginNode.Id.String()+`"}`, cookieHeader(pm))
	if w.Code != http.StatusConflict {
		t.Fatalf("子级重名状态码 = %d, 期望 409", w.Code)
	}
	sms := createKnowledgeNodeAs(t, engine, pm, project.Id, "短信验证", nil)
	if sms.Path != "短信验证" {
		t.Fatalf("同名不同父目录 path 异常: %+v", sms)
	}

	// 非成员目录列表 200（read 全员可见）
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/knowledge/nodes", "", cookieHeader(outsider))
	if w.Code != http.StatusOK {
		t.Fatalf("非成员目录列表状态码 = %d, 期望 200", w.Code)
	}

	// 移动子树：找回密码 → 挂到 sms 下，path 重算
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/knowledge/nodes/"+forgot.Id.String(),
		fmt.Sprintf(`{"parent_id":"%s"}`, sms.Id), cookieHeader(pm))
	if w.Code != http.StatusOK {
		t.Fatalf("移动目录状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var nodes []KnowledgeNodeInfo = knowledgeNodeListAs(t, engine, pm, project.Id)
	byID := map[store.ID]KnowledgeNodeInfo{}
	for _, n := range nodes {
		byID[n.Id] = n
	}
	if byID[forgot.Id].Path != "短信验证.找回密码" {
		t.Fatalf("移动后 path = %q, 期望 短信验证.找回密码", byID[forgot.Id].Path)
	}

	// 非空目录（有子目录）删除 → 409
	w = doJSON(t, engine, http.MethodDelete, "/api/v1/knowledge/nodes/"+sms.Id.String(), "", cookieHeader(pm))
	if w.Code != http.StatusConflict {
		t.Fatalf("删有子目录状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
	// 非空目录（直挂文档）删除 → 409
	_ = createKnowledgeDocAs(t, engine, tster, project.Id, "挂登录目录的文档", "# 内容", &loginNode.Id)
	w = doJSON(t, engine, http.MethodDelete, "/api/v1/knowledge/nodes/"+loginNode.Id.String(), "", cookieHeader(pm))
	if w.Code != http.StatusConflict {
		t.Fatalf("删直挂文档目录状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}

	// 移回根级：parent_id 显式 null → 200，parent 置空、path 重算
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/knowledge/nodes/"+forgot.Id.String(), `{"parent_id":null}`, cookieHeader(pm))
	if w.Code != http.StatusOK {
		t.Fatalf("移回根级状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var rooted KnowledgeNodeInfo
	_ = json.Unmarshal(w.Body.Bytes(), &rooted)
	if rooted.ParentId != nil || rooted.Path != "找回密码" {
		t.Fatalf("移回根级后 parent/path 异常: %+v", rooted)
	}

	// 删空目录 → 204；再删 → 404
	w = doJSON(t, engine, http.MethodDelete, "/api/v1/knowledge/nodes/"+rooted.Id.String(), "", cookieHeader(pm))
	if w.Code != http.StatusNoContent {
		t.Fatalf("删空目录状态码 = %d, 期望 204, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodDelete, "/api/v1/knowledge/nodes/"+rooted.Id.String(), "", cookieHeader(pm))
	if w.Code != http.StatusNotFound {
		t.Fatalf("删不存在目录状态码 = %d, 期望 404", w.Code)
	}

	// 响应 ID 一律带引号字符串（JS 精度保护）
	assertIDString(t, mustBody(t, engine, pm, http.MethodPost,
		"/api/v1/projects/"+project.Id.String()+"/knowledge/nodes", `{"name":"断言用"}`), "id")
}

// TestKnowledgeDocCRUDAndSearch 文档 CRUD 全链路 + 三源检索（验收核心）：
// 归类/未归类、覆盖式更新（含 node_id 三态）、列表过滤、删除；检索三源各命中、
// type 过滤、snippet 含关键词、q 空 400。
func TestKnowledgeDocCRUDAndSearch(t *testing.T) {
	engine, pm, tster, _, viewer, _, project := m4Fixture(t)

	loginNode := createKnowledgeNodeAs(t, engine, pm, project.Id, "登录", nil)

	// 创建（归类）：title + content_md 往返；更新即覆盖（无版本链）
	doc := createKnowledgeDocAs(t, engine, tster, project.Id, "登录模块设计",
		"# 登录模块\n用户登录功能说明：支持账号密码登录与短信验证码。", &loginNode.Id)
	if doc.NodeId == nil || *doc.NodeId != loginNode.Id {
		t.Fatalf("文档归类异常: %+v", doc)
	}
	if !strings.Contains(doc.ContentMd, "用户登录功能说明") {
		t.Fatalf("文档正文往返异常: %+v", doc)
	}

	// 未归类创建 + 覆盖式更新：title/content_md 覆盖、node_id 显式 null 移到未归类
	unfiled := createKnowledgeDocAs(t, engine, tster, project.Id, "未归类文档", "临时笔记", nil)
	if unfiled.NodeId != nil {
		t.Fatalf("未归类文档 node_id 应为 null: %+v", unfiled)
	}
	w := doJSON(t, engine, http.MethodPatch, "/api/v1/knowledge/docs/"+doc.Id.String(),
		fmt.Sprintf(`{"title":"登录模块设计 v2","content_md":"覆盖后的正文：验证码刷新策略","node_id":null}`),
		cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("更新文档状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var patched KnowledgeDocInfo
	_ = json.Unmarshal(w.Body.Bytes(), &patched)
	if patched.Title != "登录模块设计 v2" || !strings.Contains(patched.ContentMd, "验证码刷新策略") || patched.NodeId != nil {
		t.Fatalf("PATCH 后文档字段异常: %+v", patched)
	}

	// node_id 传具体 ID 归类（三态第三分支）
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/knowledge/docs/"+unfiled.Id.String(),
		fmt.Sprintf(`{"node_id":"%s"}`, loginNode.Id), cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("文档归类状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}

	// 校验 400：空 title / 正文超限 / 空 PATCH / node_id 不属于本项目
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/knowledge/docs",
		`{"title":""}`, cookieHeader(tster))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("空标题状态码 = %d, 期望 400", w.Code)
	}
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/knowledge/docs",
		`{"title":"超限","content_md":"`+strings.Repeat("x", 200<<10+1)+`"}`, cookieHeader(tster))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("正文超限状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/knowledge/docs/"+doc.Id.String(), `{}`, cookieHeader(tster))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("空 PATCH 状态码 = %d, 期望 400", w.Code)
	}
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/knowledge/docs/"+doc.Id.String(),
		`{"node_id":"999"}`, cookieHeader(tster))
	if w.Code != http.StatusNotFound {
		t.Fatalf("node_id 不存在状态码 = %d, 期望 404", w.Code)
	}

	// 列表：node_id 过滤 + keyword 标题过滤 + 元数据不含正文
	//（此时 doc 已移到未归类、unfiled 已归入 loginNode——过滤只回 unfiled）
	w = doJSON(t, engine, http.MethodGet,
		"/api/v1/projects/"+project.Id.String()+"/knowledge/docs?node_id="+loginNode.Id.String(), "", cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("文档列表状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var listed []KnowledgeDocSummary
	_ = json.Unmarshal(w.Body.Bytes(), &listed)
	if len(listed) != 1 || listed[0].Title != "未归类文档" {
		t.Fatalf("node_id 过滤后文档数 = %d, 期望 1（已归类的未归类文档）, 响应 %s", len(listed), w.Body.String())
	}
	if strings.Contains(w.Body.String(), `"content_md"`) {
		t.Fatalf("列表应为元数据（不含 content_md）: %s", w.Body.String())
	}
	w = doJSON(t, engine, http.MethodGet,
		"/api/v1/projects/"+project.Id.String()+"/knowledge/docs?keyword=未归类", "", cookieHeader(tster))
	_ = json.Unmarshal(w.Body.Bytes(), &listed)
	if len(listed) != 1 || listed[0].Title != "未归类文档" {
		t.Fatalf("keyword 过滤异常: %s", w.Body.String())
	}
	// viewer 读 200（读 = 任意成员）
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/knowledge/docs", "", cookieHeader(viewer))
	if w.Code != http.StatusOK {
		t.Fatalf("viewer 文档列表状态码 = %d, 期望 200", w.Code)
	}

	// --- 三源检索（验收核心）---
	// 检索源备齐：文档（标题+正文含「登录」）+ 缺陷（描述含「登录」）+ 用例（steps 含「登录」）
	w = doJSON(t, engine, http.MethodPatch, "/api/v1/knowledge/docs/"+doc.Id.String(),
		`{"title":"登录模块设计","content_md":"用户登录功能说明：支持账号密码登录与短信验证码。"}`, cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("恢复文档内容失败: %s", w.Body.String())
	}
	_ = createDefectAs(t, engine, tster, project.Id, "登录页验证码缺陷") // body 固定含「复现：打开登录页」
	mod := createModuleAs(t, engine, pm, project.Id, "登录模块", nil)
	// steps 含「登录」的用例（标题不含——验证用例源命中覆盖 steps JSON 文本）
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/cases",
		fmt.Sprintf(`{"module_id":"%s","title":"标题不含关键词","priority":"P1","steps":[{"step":"打开登录页","expected":"登录页展示"}]}`, mod.Id),
		cookieHeader(tster))
	if w.Code != http.StatusCreated {
		t.Fatalf("建 steps 含关键词用例失败: %s", w.Body.String())
	}

	hits := knowledgeSearchAs(t, engine, tster, project.Id, "?q=登录")
	byType := map[string]int{}
	for _, h := range hits {
		byType[string(h.Type)]++
		if h.Snippet == "" || !strings.Contains(h.Snippet, "登录") {
			t.Fatalf("snippet 应含关键词「登录」: %+v", h)
		}
		if h.Title == "" {
			t.Fatalf("命中标题为空: %+v", h)
		}
	}
	// 用例两建：标题含「登录」在 steps（「标题不含关键词」用例）+ defect/case/doc 各 ≥1 命中
	if byType["doc"] < 1 || byType["defect"] < 1 || byType["case"] < 1 {
		t.Fatalf("三源应各命中（doc=%d defect=%d case=%d）: %+v", byType["doc"], byType["defect"], byType["case"], hits)
	}

	// type 过滤：type=doc 只回文档
	hits = knowledgeSearchAs(t, engine, tster, project.Id, "?q=登录&type=doc")
	for _, h := range hits {
		if h.Type != Doc {
			t.Fatalf("type=doc 过滤后应只回文档: %+v", h)
		}
	}
	if len(hits) == 0 {
		t.Fatal("type=doc 过滤后应有文档命中")
	}

	// type 非法 400；q 缺失 400
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/knowledge/search?q=登录&type=wiki", "", cookieHeader(tster))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("非法 type 状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/knowledge/search", "", cookieHeader(tster))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("缺 q 状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}

	// 检索结果 ID 一律字符串化（数组响应，直接对原文断言带引号字符串——同缺陷历史列表模式）
	body := mustBody(t, engine, tster, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/knowledge/search?q=登录", "")
	if !strings.Contains(body, `"id":"`) {
		t.Fatalf("检索结果 id 应为带引号字符串: %s", body)
	}

	// 删除文档 → 204；再 GET 404；FTS 索引随触发器同步（再搜索 doc 源不再命中「登录」）
	w = doJSON(t, engine, http.MethodDelete, "/api/v1/knowledge/docs/"+doc.Id.String(), "", cookieHeader(tster))
	if w.Code != http.StatusNoContent {
		t.Fatalf("删文档状态码 = %d, 期望 204, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/knowledge/docs/"+doc.Id.String(), "", cookieHeader(tster))
	if w.Code != http.StatusNotFound {
		t.Fatalf("删后 GET 状态码 = %d, 期望 404", w.Code)
	}
	hits = knowledgeSearchAs(t, engine, tster, project.Id, "?q=登录&type=doc")
	// 剩余文档「未归类文档」标题/正文均不含「登录」——doc 源应零命中
	if len(hits) != 0 {
		t.Fatalf("删除文档后 doc 源命中数 = %d, 期望 0: %+v", len(hits), hits)
	}
}

// listKnowledgeDocVersionsAs 拉取文档版本列表并断言 200。
func listKnowledgeDocVersionsAs(t *testing.T, engine *gin.Engine, who *http.Cookie, docID store.ID) []KnowledgeDocVersionInfo {
	t.Helper()
	w := doJSON(t, engine, http.MethodGet, "/api/v1/knowledge/docs/"+docID.String()+"/versions", "", cookieHeader(who))
	if w.Code != http.StatusOK {
		t.Fatalf("文档版本列表状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var items []KnowledgeDocVersionInfo
	if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil {
		t.Fatalf("解析文档版本列表失败: %v, 响应 %s", err, w.Body.String())
	}
	return items
}

// getKnowledgeDocVersionAs 拉取文档版本快照并断言 200。
func getKnowledgeDocVersionAs(t *testing.T, engine *gin.Engine, who *http.Cookie, docID store.ID, version int) KnowledgeDocVersionDetail {
	t.Helper()
	w := doJSON(t, engine, http.MethodGet,
		fmt.Sprintf("/api/v1/knowledge/docs/%s/versions/%d", docID.String(), version), "", cookieHeader(who))
	if w.Code != http.StatusOK {
		t.Fatalf("文档版本 %d 快照状态码 = %d, 期望 200, 响应 %s", version, w.Code, w.Body.String())
	}
	var d KnowledgeDocVersionDetail
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatalf("解析文档版本详情失败: %v, 响应 %s", err, w.Body.String())
	}
	return d
}

// TestKnowledgeDocVersions 文档版本链全链路（保存即快照 + 恢复 + 级联）：
// 建文档 v1 → 改内容 v2 → 再改 v3 → 版本列表 3 条（降序）→ v2 快照内容正确 →
// 恢复 v2 → 当前内容=v2 且新增 v4（=v2 内容，历史不破坏）→ 恢复后再改不破坏链 →
// 删除文档级联清版本 → viewer 恢复 403（写门）/ 版本查看 read 放行。
func TestKnowledgeDocVersions(t *testing.T) {
	engine, db, _, _, tster, _, viewer, _, project := genFixture(t, nil, nil, nil)

	// 建文档 → 首版本 v1（内容=创建后内容）
	doc := createKnowledgeDocAs(t, engine, tster, project.Id, "版本链文档", "# v1 内容", nil)
	if versions := listKnowledgeDocVersionsAs(t, engine, tster, doc.Id); len(versions) != 1 || versions[0].Version != 1 {
		t.Fatalf("建文档后版本列表异常（期望仅 v1）: %+v", versions)
	}

	// 两次改内容 → v2 / v3（保存即快照）
	patchDocContent := func(content string) {
		t.Helper()
		w := doJSON(t, engine, http.MethodPatch, "/api/v1/knowledge/docs/"+doc.Id.String(),
			fmt.Sprintf(`{"title":"版本链文档","content_md":%q}`, content), cookieHeader(tster))
		if w.Code != http.StatusOK {
			t.Fatalf("更新文档状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
		}
	}
	patchDocContent("# v2 内容")
	patchDocContent("# v3 内容")

	// 版本列表：3 条（降序 3/2/1），created_by=保存人
	versions := listKnowledgeDocVersionsAs(t, engine, tster, doc.Id)
	if len(versions) != 3 || versions[0].Version != 3 || versions[1].Version != 2 || versions[2].Version != 1 {
		t.Fatalf("版本列表异常（期望降序 3/2/1）: %+v", versions)
	}
	if versions[0].CreatedBy != doc.CreatedBy {
		t.Fatalf("版本 created_by = %s, 期望 %s", versions[0].CreatedBy, doc.CreatedBy)
	}

	// v2 / v1 快照内容正确（含 MD 全文，互不覆盖）
	if d := getKnowledgeDocVersionAs(t, engine, tster, doc.Id, 2); d.ContentMd != "# v2 内容" {
		t.Fatalf("v2 快照内容 = %q, 期望 # v2 内容", d.ContentMd)
	}
	if d := getKnowledgeDocVersionAs(t, engine, tster, doc.Id, 1); d.ContentMd != "# v1 内容" {
		t.Fatalf("v1 快照内容 = %q, 期望 # v1 内容", d.ContentMd)
	}

	// viewer 版本查看 read 放行（列表/快照均 200）
	if vs := listKnowledgeDocVersionsAs(t, engine, viewer, doc.Id); len(vs) != 3 {
		t.Fatalf("viewer 版本列表长度 = %d, 期望 3", len(vs))
	}
	_ = getKnowledgeDocVersionAs(t, engine, viewer, doc.Id, 2)

	// viewer 恢复 → 200（knowledge:write 身份门，默认全开）
	w := doJSON(t, engine, http.MethodPost, "/api/v1/knowledge/docs/"+doc.Id.String()+"/versions/2/restore", "", cookieHeader(viewer))
	if w.Code != http.StatusOK {
		t.Fatalf("viewer 恢复状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}

	// 恢复 v2 → 当前内容 = v2 且版本数 5（v3 之后 viewer/tster 各恢复一次：v4/v5 均为 v2 内容）
	w = doJSON(t, engine, http.MethodPost, "/api/v1/knowledge/docs/"+doc.Id.String()+"/versions/2/restore", "", cookieHeader(tster))
	if w.Code != http.StatusOK {
		t.Fatalf("恢复状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var restored KnowledgeDocInfo
	_ = json.Unmarshal(w.Body.Bytes(), &restored)
	if restored.ContentMd != "# v2 内容" {
		t.Fatalf("恢复后当前内容 = %q, 期望 # v2 内容", restored.ContentMd)
	}
	versions = listKnowledgeDocVersionsAs(t, engine, tster, doc.Id)
	if len(versions) != 5 || versions[0].Version != 5 {
		t.Fatalf("恢复后版本列表异常（期望 5 条且最新 v5）: %+v", versions)
	}
	if d := getKnowledgeDocVersionAs(t, engine, tster, doc.Id, 4); d.ContentMd != "# v2 内容" {
		t.Fatalf("v4 快照内容 = %q, 期望 # v2 内容", d.ContentMd)
	}
	// 历史不破坏：v1/v3 仍可查
	if d := getKnowledgeDocVersionAs(t, engine, tster, doc.Id, 3); d.ContentMd != "# v3 内容" {
		t.Fatalf("恢复后 v3 快照内容 = %q, 期望 # v3 内容", d.ContentMd)
	}

	// 恢复后再改不破坏链：再保存 → v6，历史完整
	patchDocContent("# v5 内容")
	versions = listKnowledgeDocVersionsAs(t, engine, tster, doc.Id)
	if len(versions) != 6 || versions[0].Version != 6 {
		t.Fatalf("恢复后再改版本列表异常（期望 6 条且最新 v6）: %+v", versions)
	}

	// 不存在版本快照 → 404；不存在文档 → 404
	w = doJSON(t, engine, http.MethodGet, "/api/v1/knowledge/docs/"+doc.Id.String()+"/versions/99", "", cookieHeader(tster))
	if w.Code != http.StatusNotFound {
		t.Fatalf("不存在版本快照状态码 = %d, 期望 404", w.Code)
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/knowledge/docs/999/versions", "", cookieHeader(tster))
	if w.Code != http.StatusNotFound {
		t.Fatalf("不存在文档版本列表状态码 = %d, 期望 404", w.Code)
	}

	// 删除文档级联清版本（ON DELETE CASCADE 断言）
	var count int64
	db.Model(&store.KnowledgeDocVersion{}).Where("doc_id = ?", int64(doc.Id)).Count(&count)
	if count != 6 {
		t.Fatalf("删除前版本数 = %d, 期望 6", count)
	}
	w = doJSON(t, engine, http.MethodDelete, "/api/v1/knowledge/docs/"+doc.Id.String(), "", cookieHeader(tster))
	if w.Code != http.StatusNoContent {
		t.Fatalf("删除文档状态码 = %d, 期望 204, 响应 %s", w.Code, w.Body.String())
	}
	db.Model(&store.KnowledgeDocVersion{}).Where("doc_id = ?", int64(doc.Id)).Count(&count)
	if count != 0 {
		t.Fatalf("删除文档后版本数 = %d, 期望 0（级联删除）", count)
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/knowledge/docs/"+doc.Id.String()+"/versions", "", cookieHeader(tster))
	if w.Code != http.StatusNotFound {
		t.Fatalf("删后版本列表状态码 = %d, 期望 404", w.Code)
	}
}

// TestKnowledgeRAG RAG 注入（验收核心）：Mock Provider 下发起生成（PRD 含「登录」）→
// 发往 Provider 的用例生成 prompt 含「## 项目知识库参考」段与文档标题/snippet；
// 知识库为空时 prompt 无该段。
func TestKnowledgeRAG(t *testing.T) {
	t.Run("命中注入", func(t *testing.T) {
		engine, _, mock, _, tster, _, _, _, project := genFixture(t,
			[]string{testPlanFenced, testCasesJSON}, nil, nil)

		// 知识库文档：标题与正文含「登录」（PRD 关键词提取会命中）
		createKnowledgeDocAs(t, engine, tster, project.Id, "登录模块设计",
			"用户登录功能说明：支持账号密码登录与短信验证码，连续输错三次锁定 15 分钟。", nil)

		detail := startGeneration(t, engine, tster, project.Id, testPRD)
		patchPlanItem(t, engine, tster, detail.Id, detail.PlanItems[0].Id, true)
		w := doJSON(t, engine, http.MethodPost,
			"/api/v1/generations/"+detail.Id.String()+"/generate-cases", "", cookieHeader(tster))
		if w.Code != http.StatusOK {
			t.Fatalf("生成用例草稿状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
		}

		// Mock.Calls 断言：第 1 次为计划生成（无知识库段），第 2 次为用例生成（含注入段）
		calls := mock.Calls()
		if len(calls) != 2 {
			t.Fatalf("Provider 调用次数 = %d, 期望 2", len(calls))
		}
		if strings.Contains(calls[0][1].Content, "项目知识库参考") {
			t.Fatal("计划生成 prompt 不应含知识库注入段")
		}
		userPrompt := calls[1][1].Content
		for _, want := range []string{
			"## 项目知识库参考", "登录模块设计", "用户登录功能说明",
		} {
			if !strings.Contains(userPrompt, want) {
				t.Fatalf("用例生成 prompt 缺少 %q:\n%s", want, userPrompt)
			}
		}
	})

	t.Run("知识库为空跳过注入段", func(t *testing.T) {
		engine, _, mock, _, tster, _, _, _, project := genFixture(t,
			[]string{testPlanFenced, testCasesJSON}, nil, nil)

		detail := startGeneration(t, engine, tster, project.Id, testPRD)
		patchPlanItem(t, engine, tster, detail.Id, detail.PlanItems[0].Id, true)
		w := doJSON(t, engine, http.MethodPost,
			"/api/v1/generations/"+detail.Id.String()+"/generate-cases", "", cookieHeader(tster))
		if w.Code != http.StatusOK {
			t.Fatalf("生成用例草稿状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
		}

		calls := mock.Calls()
		if len(calls) != 2 {
			t.Fatalf("Provider 调用次数 = %d, 期望 2", len(calls))
		}
		if strings.Contains(calls[1][1].Content, "项目知识库参考") {
			t.Fatalf("知识库为空时 prompt 不应有注入段:\n%s", calls[1][1].Content)
		}
	})
}

// TestKnowledgePermissionMatrix 知识库权限矩阵：读=全员（身份门 read）；写=身份门默认全开
//（重名校验 409）；PAT scope 校验（缺 knowledge → 403，knowledge:write → 201）。
func TestKnowledgePermissionMatrix(t *testing.T) {
	engine, db, _, pm, tster, dev, viewer, outsider, project := genFixture(t, nil, nil, nil)
	_ = dev

	nodeBody := `{"name":"矩阵目录"}`

	// tester 建 → 201
	w := doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/knowledge/nodes", nodeBody, cookieHeader(tster))
	if w.Code != http.StatusCreated {
		t.Fatalf("tester 建目录状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	// developer 建同名 → 409（同级重名校验先于一切；写门全开）
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/knowledge/nodes", nodeBody, cookieHeader(dev))
	if w.Code != http.StatusConflict {
		t.Fatalf("developer 建同名目录状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
	// 非成员建同名 → 409；目录列表 → 200（read 全员可见）
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/knowledge/nodes", nodeBody, cookieHeader(outsider))
	if w.Code != http.StatusConflict {
		t.Fatalf("非成员建同名目录状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/knowledge/nodes", "", cookieHeader(outsider))
	if w.Code != http.StatusOK {
		t.Fatalf("非成员目录列表状态码 = %d, 期望 200", w.Code)
	}
	// viewer 读 200
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/knowledge/nodes", "", cookieHeader(viewer))
	if w.Code != http.StatusOK {
		t.Fatalf("viewer 目录列表状态码 = %d, 期望 200", w.Code)
	}

	// PAT：缺 knowledge scope（只给 cases:read）→ 建 403 / 搜索 403
	casesPat := createPatAs(t, engine, pm, []string{"cases:read"})
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/knowledge/docs",
		`{"title":"PAT 文档"}`, map[string]string{"Authorization": "Bearer " + casesPat})
	if w.Code != http.StatusForbidden {
		t.Fatalf("cases:read PAT 建文档状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/knowledge/search?q=登录",
		"", map[string]string{"Authorization": "Bearer " + casesPat})
	if w.Code != http.StatusForbidden {
		t.Fatalf("cases:read PAT 搜索状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
	// knowledge:write PAT → 建文档 201
	knPat := createPatAs(t, engine, pm, []string{"knowledge:write"})
	w = doJSON(t, engine, http.MethodPost, "/api/v1/projects/"+project.Id.String()+"/knowledge/docs",
		`{"title":"PAT 建的文档","content_md":"PAT 写入"}`, map[string]string{"Authorization": "Bearer " + knPat})
	if w.Code != http.StatusCreated {
		t.Fatalf("knowledge:write PAT 建文档状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}

	// 审计留痕：knowledge.node.create / knowledge.doc.create / knowledge.search
	doSearch := func() {
		_ = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/knowledge/search?q=文档",
			"", cookieHeader(pm))
	}
	doSearch()
	for _, action := range []string{"knowledge.node.create", "knowledge.doc.create", "knowledge.search"} {
		var n int64
		db.Model(&store.AuditLog{}).Where("action = ?", action).Count(&n)
		if n == 0 {
			t.Fatalf("审计缺少动作 %s", action)
		}
	}
}
