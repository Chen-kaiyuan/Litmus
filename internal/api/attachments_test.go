package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// M3-2 接口级测试（验收核心）：附件上传（白名单/大小/挂载校验/权限矩阵）、
// 下载（字节一致/鉴权：挂载须项目成员、未挂载登录即可）、磁盘存储布局（生成 ID 命名防
// 路径穿越）、失败项一键转缺陷草稿（repro_steps 拼装、附件自动关联、409 前置校验）、
// 草稿列表与 PAT scope（executions）矩阵。

// uploadFileRaw 以指定用户上传附件（multipart：字段 file + 可选附加字段）返回原始响应。
func uploadFileRaw(t *testing.T, engine *gin.Engine, who *http.Cookie, fileName string, content []byte, fields map[string]string, bearer ...string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatalf("写表单字段 %s 失败: %v", k, err)
		}
	}
	fw, err := mw.CreateFormFile("file", fileName)
	if err != nil {
		t.Fatalf("构造文件字段失败: %v", err)
	}
	if _, err := fw.Write(content); err != nil {
		t.Fatalf("写文件内容失败: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("关闭 multipart writer 失败: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/attachments", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if who != nil {
		req.AddCookie(who)
	}
	if len(bearer) > 0 {
		req.Header.Set("Authorization", "Bearer "+bearer[0])
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

// uploadFileAs 以指定用户上传附件并断言 201，返回附件元数据。
func uploadFileAs(t *testing.T, engine *gin.Engine, who *http.Cookie, fileName string, content []byte, planItemID *store.ID) AttachmentInfo {
	t.Helper()
	fields := map[string]string{}
	if planItemID != nil {
		fields["plan_item_id"] = planItemID.String()
	}
	w := uploadFileRaw(t, engine, who, fileName, content, fields)
	if w.Code != http.StatusCreated {
		t.Fatalf("上传 %s 状态码 = %d, 期望 201, 响应 %s", fileName, w.Code, w.Body.String())
	}
	var info AttachmentInfo
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil {
		t.Fatalf("解析上传响应失败: %v, 响应 %s", err, w.Body.String())
	}
	return info
}

// downloadRaw 以指定用户下载附件（who 为 nil 时匿名）返回原始响应。
func downloadRaw(t *testing.T, engine *gin.Engine, who *http.Cookie, id store.ID, bearer ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/attachments/"+id.String(), nil)
	if who != nil {
		req.AddCookie(who)
	}
	if len(bearer) > 0 {
		req.Header.Set("Authorization", "Bearer "+bearer[0])
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

// defectDraftRaw 一键转缺陷草稿（body 可为空；who 为 nil 时匿名）返回原始响应。
func defectDraftRaw(t *testing.T, engine *gin.Engine, who *http.Cookie, planID, itemID store.ID, body string) *httptest.ResponseRecorder {
	t.Helper()
	headers := map[string]string{}
	if who != nil {
		headers = cookieHeader(who)
	}
	return doJSON(t, engine, http.MethodPost,
		"/api/v1/plans/"+planID.String()+"/items/"+itemID.String()+"/defect-draft", body, headers)
}

// TestAttachmentUploadAndDownload 附件全链路（M3-2 验收核心）：挂 item 上传 png/txt →
// 磁盘布局（生成 ID 命名）→ 下载字节一致（成员 200/非成员 404/未登录 401）→
// 校验拒绝（超 10MB/白名单外/不存在 item/越权角色）→ 未挂载附件登录即可取（简化取舍）→ 审计。
func TestAttachmentUploadAndDownload(t *testing.T) {
	engine, db, pm, tster, dev, viewer, outsider, project := plansFixture(t)
	mod := createModuleAs(t, engine, pm, project.Id, "登录", nil)
	body := fmt.Sprintf(`{"module_id":"%s","title":"附件用例","priority":"P1","steps":[{"step":"步骤一","expected":"预期一"},{"step":"步骤二","expected":"预期二"}]}`, mod.Id)
	w := createCaseRaw(t, engine, tster, project.Id, body)
	if w.Code != http.StatusCreated {
		t.Fatalf("建用例失败: %s", w.Body.String())
	}
	var c1 CaseInfo
	_ = json.Unmarshal(w.Body.Bytes(), &c1)
	plan := createPlanAs(t, engine, tster, project.Id, "附件链路计划", c1.Id)
	item := plan.Items[0]
	itemID := store.ID(item.Id)

	// 1KB 假 png（内容不做真实性校验：宽松策略只按扩展名记录 MIME）
	pngBytes := bytes.Repeat([]byte{0x89, 0x50, 0x4E, 0x47}, 256)
	info := uploadFileAs(t, engine, tster, "截图.png", pngBytes, &itemID)
	if info.FileName != "截图.png" || info.Size != int64(len(pngBytes)) || info.ContentType != "image/png" {
		t.Fatalf("png 上传响应异常: %+v", info)
	}
	if info.PlanItemId == nil || info.PlanItemId.String() != itemID.String() {
		t.Fatalf("plan_item_id 应回显挂载项: %+v", info.PlanItemId)
	}
	tstID := userIDByName(t, engine, "tst")
	if info.UploadedBy != tstID {
		t.Fatalf("uploaded_by = %s, 期望 %s", info.UploadedBy.String(), tstID.String())
	}

	// 磁盘布局：storage_path 以生成 ID 命名（防路径穿越，原始文件名不入路径），内容一致
	var row store.Attachment
	if err := db.First(&row, "id = ?", int64(info.Id)).Error; err != nil {
		t.Fatalf("查询附件行失败: %v", err)
	}
	if want := fmt.Sprintf("%d.png", int64(info.Id)); !strings.HasSuffix(row.StoragePath, want) {
		t.Fatalf("storage_path = %q, 应以生成 ID 命名 %q", row.StoragePath, want)
	}
	disk, err := os.ReadFile(row.StoragePath)
	if err != nil || !bytes.Equal(disk, pngBytes) {
		t.Fatalf("磁盘内容与上传不一致: err=%v len=%d", err, len(disk))
	}

	// txt 上传（白名单内文本类型）
	txtBytes := []byte("login error at step 2\nretry failed")
	txt := uploadFileAs(t, engine, tster, "error.log", txtBytes, &itemID)
	if txt.ContentType != "text/plain" {
		t.Fatalf("log 扩展名 content_type = %q, 期望 text/plain", txt.ContentType)
	}

	// 下载：字节一致 + Content-Type/Content-Disposition 用原始文件名
	dw := downloadRaw(t, engine, viewer, store.ID(txt.Id))
	if dw.Code != http.StatusOK {
		t.Fatalf("下载状态码 = %d, 期望 200, 响应 %s", dw.Code, dw.Body.String())
	}
	if !bytes.Equal(dw.Body.Bytes(), txtBytes) {
		t.Fatalf("下载字节不一致: got %q", dw.Body.String())
	}
	if got := dw.Header().Get("Content-Type"); got != "text/plain" {
		t.Fatalf("下载 Content-Type = %q, 期望 text/plain", got)
	}
	if got := dw.Header().Get("Content-Disposition"); !strings.Contains(got, "error.log") {
		t.Fatalf("下载 Content-Disposition = %q, 应含原始文件名", got)
	}

	// 下载鉴权：非成员语义退役 → 200（read 全员可见）、未登录 401、不存在 404
	if w := downloadRaw(t, engine, outsider, store.ID(txt.Id)); w.Code != http.StatusOK {
		t.Fatalf("非成员下载状态码 = %d, 期望 200（read 全员可见）", w.Code)
	}
	if w := downloadRaw(t, engine, nil, store.ID(txt.Id)); w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录下载状态码 = %d, 期望 401", w.Code)
	}
	if w := downloadRaw(t, engine, viewer, store.ID(999)); w.Code != http.StatusNotFound {
		t.Fatalf("下载不存在附件状态码 = %d, 期望 404", w.Code)
	}

	// 校验拒绝：超 10MB → 400；白名单外（.exe）→ 400；不存在 item → 404
	big := bytes.Repeat([]byte("a"), 10<<20+1)
	if w := uploadFileRaw(t, engine, tster, "big.png", big, map[string]string{"plan_item_id": itemID.String()}); w.Code != http.StatusBadRequest {
		t.Fatalf("超 10MB 上传状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	if w := uploadFileRaw(t, engine, tster, "evil.exe", []byte("MZ"), nil); w.Code != http.StatusBadRequest {
		t.Fatalf("白名单外扩展名状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	if w := uploadFileRaw(t, engine, tster, "x.txt", []byte("x"), map[string]string{"plan_item_id": "999"}); w.Code != http.StatusNotFound {
		t.Fatalf("挂不存在计划项上传状态码 = %d, 期望 404", w.Code)
	}
	if w := uploadFileRaw(t, engine, tster, "x.txt", []byte("x"), map[string]string{"plan_item_id": "abc"}); w.Code != http.StatusBadRequest {
		t.Fatalf("非法 plan_item_id 状态码 = %d, 期望 400", w.Code)
	}
	// 缺 file 字段（纯 JSON 请求）→ 400
	if w := doJSON(t, engine, http.MethodPost, "/api/v1/attachments", `{"a":1}`, cookieHeader(tster)); w.Code != http.StatusBadRequest {
		t.Fatalf("非 multipart 上传状态码 = %d, 期望 400", w.Code)
	}

	// 权限矩阵（项目成员制退役）：dev/outsider 上传挂 item → 201（身份门默认放行）；未登录 → 401
	if w := uploadFileRaw(t, engine, dev, "d.png", pngBytes, map[string]string{"plan_item_id": itemID.String()}); w.Code != http.StatusCreated {
		t.Fatalf("developer 挂 item 上传状态码 = %d, 期望 201", w.Code)
	}
	if w := uploadFileRaw(t, engine, outsider, "o.png", pngBytes, map[string]string{"plan_item_id": itemID.String()}); w.Code != http.StatusCreated {
		t.Fatalf("非成员挂 item 上传状态码 = %d, 期望 201（身份门默认放行）", w.Code)
	}
	if w := uploadFileRaw(t, engine, nil, "n.png", pngBytes, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录上传状态码 = %d, 期望 401", w.Code)
	}

	// 未挂载附件：登录即可上传与下载（简化取舍——无项目上下文不做角色判定，报告说明）
	free := uploadFileAs(t, engine, outsider, "note.json", []byte(`{"ok":true}`), nil)
	if free.PlanItemId != nil {
		t.Fatalf("未挂载附件 plan_item_id 应为 null: %+v", free.PlanItemId)
	}
	if free.ContentType != "application/json" {
		t.Fatalf("json 扩展名 content_type = %q, 期望 application/json", free.ContentType)
	}
	if w := downloadRaw(t, engine, outsider, store.ID(free.Id)); w.Code != http.StatusOK {
		t.Fatalf("未挂载附件本人下载状态码 = %d, 期望 200", w.Code)
	}
	if w := downloadRaw(t, engine, viewer, store.ID(free.Id)); w.Code != http.StatusOK {
		t.Fatalf("未挂载附件其他登录用户下载状态码 = %d, 期望 200（简化取舍）", w.Code)
	}

	// ID 字符串化（响应顶层）
	uploadBody := uploadFileRaw(t, engine, tster, "u2.txt", []byte("u"), nil).Body.String()
	assertIDString(t, uploadBody, "id")
	assertIDString(t, uploadBody, "uploaded_by")

	// 审计：attachment.upload / attachment.download
	for _, action := range []string{"attachment.upload", "attachment.download"} {
		var n int64
		db.Model(&store.AuditLog{}).Where("action = ?", action).Count(&n)
		if n == 0 {
			t.Fatalf("审计缺少动作 %s", action)
		}
	}
}

// TestDefectDraftFromFailedItem 一键转缺陷草稿（M3-2 验收核心）：failed item 生成草稿 →
// repro_steps 含前置/步骤/预期/实际/汇总/计划名/编号 → 附件自动关联 → 列表 → 重复生成 →
// passed/未执行 409 → 指定 attachment_ids → 权限矩阵与 PAT scope。
func TestUnmountedAttachmentPATScopes(t *testing.T) {
	engine, _ := newTestServer(t)
	admin := loginAdmin(t, engine)
	free := uploadFileAs(t, engine, admin, "free.txt", []byte("free"), nil)
	executionsRead := createPatAs(t, engine, admin, []string{"executions:read"})
	executionsWrite := createPatAs(t, engine, admin, []string{"executions:write"})
	casesRead := createPatAs(t, engine, admin, []string{"cases:read"})
	casesWrite := createPatAs(t, engine, admin, []string{"cases:write"})

	for _, tc := range []struct {
		name, token string
		want        int
	}{{"executions read", executionsRead, http.StatusOK}, {"unrelated read", casesRead, http.StatusForbidden}} {
		t.Run("download "+tc.name, func(t *testing.T) {
			w := downloadRaw(t, engine, nil, store.ID(free.Id), tc.token)
			if w.Code != tc.want {
				t.Fatalf("未挂载附件下载状态码 = %d, 期望 %d, 响应 %s", w.Code, tc.want, w.Body.String())
			}
		})
	}
	for _, tc := range []struct {
		name, token string
		want        int
	}{{"executions write", executionsWrite, http.StatusCreated}, {"read only", executionsRead, http.StatusForbidden}, {"unrelated write", casesWrite, http.StatusForbidden}} {
		t.Run("upload "+tc.name, func(t *testing.T) {
			w := uploadFileRaw(t, engine, nil, tc.name+".txt", []byte("x"), nil, tc.token)
			if w.Code != tc.want {
				t.Fatalf("未挂载附件上传状态码 = %d, 期望 %d, 响应 %s", w.Code, tc.want, w.Body.String())
			}
		})
	}
}

func TestDefectDraftFromFailedItem(t *testing.T) {
	engine, db, pm, tster, dev, viewer, outsider, project := plansFixture(t)
	mod := createModuleAs(t, engine, pm, project.Id, "登录", nil)

	// c1：带前置条件 + 2 步骤（转草稿主用例）；c2：单步骤（passed 对照）
	c1body := fmt.Sprintf(`{"module_id":"%s","title":"账号锁定","precondition":"已注册账号","priority":"P0",`+
		`"steps":[{"step":"连续输错密码 3 次","expected":"提示账号将锁定"},{"step":"第 4 次登录","expected":"锁定 15 分钟"}]}`, mod.Id)
	w := createCaseRaw(t, engine, tster, project.Id, c1body)
	if w.Code != http.StatusCreated {
		t.Fatalf("建用例 c1 失败: %s", w.Body.String())
	}
	var c1, c2 CaseInfo
	_ = json.Unmarshal(w.Body.Bytes(), &c1)
	c2 = createCaseAs(t, engine, tster, project.Id, mod.Id, "对照用例")

	plan := createPlanAs(t, engine, tster, project.Id, "登录回归计划", c1.Id, c2.Id)
	failedItem, passedItem := plan.Items[0], plan.Items[1]
	failedID, passedID := store.ID(failedItem.Id), store.ID(passedItem.Id)
	planID := store.ID(plan.Id)

	// 未执行 → 409
	if w := defectDraftRaw(t, engine, tster, planID, failedID, ""); w.Code != http.StatusConflict {
		t.Fatalf("未执行项转草稿状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
	// passed → 409（提示语含「仅失败/阻塞项可转缺陷」）
	_ = submitAndCheck(t, engine, tster, planID, passedID, `{"steps":[{"no":1,"result":"passed"}]}`)
	w = defectDraftRaw(t, engine, tster, planID, passedID, "")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "仅失败/阻塞项可转缺陷") {
		t.Fatalf("passed 项转草稿状态码 = %d, 期望 409 且提示语明确, 响应 %s", w.Code, w.Body.String())
	}

	// failed（一步失败带 actual）→ 上传两个附件挂 item → 生成草稿
	_ = submitAndCheck(t, engine, tster, planID, failedID,
		`{"steps":[{"no":1,"result":"passed"},{"no":2,"result":"failed","actual":"未提示锁定"}],"note":"环境疑似异常"}`)
	att1 := uploadFileAs(t, engine, tster, "log-1.txt", []byte("step 2 failed"), &failedID)
	att2 := uploadFileAs(t, engine, tster, "log-2.png", bytes.Repeat([]byte{1}, 64), &failedID)

	w = defectDraftRaw(t, engine, tster, planID, failedID, "")
	if w.Code != http.StatusCreated {
		t.Fatalf("failed 项转草稿状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	var draft DefectDraftInfo
	if err := json.Unmarshal(w.Body.Bytes(), &draft); err != nil {
		t.Fatalf("解析草稿响应失败: %v, 响应 %s", err, w.Body.String())
	}
	if draft.Title != "账号锁定" || draft.SourceItemId.String() != failedID.String() ||
		draft.ProjectId.String() != project.Id.String() || draft.CreatedBy != userIDByName(t, engine, "tst") {
		t.Fatalf("草稿基础字段异常: %+v", draft)
	}
	// repro_steps 拼装：前置条件 + 步骤表（步骤/预期/实际/结果）+ 汇总 + 计划名 + 用例编号
	for _, want := range []string{
		"## 前置条件", "已注册账号", "## 复现步骤",
		"连续输错密码 3 次", "提示账号将锁定", "第 4 次登录", "锁定 15 分钟", "未提示锁定", "failed",
		"## 执行汇总", "汇总结果：failed", "所属计划：登录回归计划",
	} {
		if !strings.Contains(draft.ReproSteps, want) {
			t.Fatalf("repro_steps 缺少 %q:\n%s", want, draft.ReproSteps)
		}
	}
	if !strings.Contains(draft.ReproSteps, c1.CaseNo) {
		t.Fatalf("repro_steps 缺少用例编号 %q:\n%s", c1.CaseNo, draft.ReproSteps)
	}
	// 附件自动关联：挂在该 item 上的两个附件（按上传序）
	if len(draft.AttachmentIds) != 2 || draft.AttachmentIds[0] != att1.Id || draft.AttachmentIds[1] != att2.Id {
		t.Fatalf("附件自动关联异常: %+v（期望 %s %s）", draft.AttachmentIds, att1.Id, att2.Id)
	}

	// 列表：所有登录用户可读（含全文；非成员语义退役）
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/defect-drafts", "", cookieHeader(viewer))
	if w.Code != http.StatusOK {
		t.Fatalf("viewer 草稿列表状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var list []DefectDraftInfo
	_ = json.Unmarshal(w.Body.Bytes(), &list)
	if len(list) != 1 || list[0].Id != draft.Id || !strings.Contains(list[0].ReproSteps, "未提示锁定") {
		t.Fatalf("草稿列表内容异常: %d 条, 详情 %+v", len(list), list)
	}
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/defect-drafts", "", cookieHeader(outsider)); w.Code != http.StatusOK {
		t.Fatalf("非成员草稿列表状态码 = %d, 期望 200（read 全员可见）", w.Code)
	}

	// 重复生成允许：每次新草稿（M4 时再谈去重）
	w = defectDraftRaw(t, engine, tster, planID, failedID, "")
	if w.Code != http.StatusCreated {
		t.Fatalf("重复生成草稿状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	var draft2 DefectDraftInfo
	_ = json.Unmarshal(w.Body.Bytes(), &draft2)
	if draft2.Id == draft.Id {
		t.Fatal("重复生成应产生新草稿 ID")
	}
	var rows int64
	db.Model(&store.DefectDraft{}).Where("source_item_id = ?", int64(failedID)).Count(&rows)
	if rows != 2 {
		t.Fatalf("草稿行数 = %d, 期望 2（重复生成各一行）", rows)
	}

	// body 指定 attachment_ids：子集生效；含不存在 ID → 400
	w = defectDraftRaw(t, engine, tster, planID, failedID,
		fmt.Sprintf(`{"attachment_ids":["%s"]}`, att1.Id))
	if w.Code != http.StatusCreated {
		t.Fatalf("指定附件生成草稿状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	var draft3 DefectDraftInfo
	_ = json.Unmarshal(w.Body.Bytes(), &draft3)
	if len(draft3.AttachmentIds) != 1 || draft3.AttachmentIds[0] != att1.Id {
		t.Fatalf("指定附件关联异常: %+v", draft3.AttachmentIds)
	}
	if w := defectDraftRaw(t, engine, tster, planID, failedID, `{"attachment_ids":["999"]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("指定不存在附件状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}

	// 权限矩阵（项目成员制退役）：dev/outsider 转草稿 → 201（身份门默认放行）；未登录 → 401
	if w := defectDraftRaw(t, engine, dev, planID, failedID, ""); w.Code != http.StatusCreated {
		t.Fatalf("developer 转草稿状态码 = %d, 期望 201", w.Code)
	}
	if w := defectDraftRaw(t, engine, outsider, planID, failedID, ""); w.Code != http.StatusCreated {
		t.Fatalf("非成员转草稿状态码 = %d, 期望 201（身份门默认放行）", w.Code)
	}
	if w := defectDraftRaw(t, engine, nil, planID, failedID, ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录转草稿状态码 = %d, 期望 401", w.Code)
	}

	// PAT scope（executions）：read-only → 生成 403 / 列表 200；无关 scope → 403；写 scope → 201
	readPat := createPatAs(t, engine, pm, []string{"executions:read"})
	w = doJSON(t, engine, http.MethodPost, "/api/v1/plans/"+planID.String()+"/items/"+failedID.String()+"/defect-draft", "",
		map[string]string{"Authorization": "Bearer " + readPat})
	if w.Code != http.StatusForbidden {
		t.Fatalf("executions:read PAT 生成草稿状态码 = %d, 期望 403", w.Code)
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/defect-drafts", "",
		map[string]string{"Authorization": "Bearer " + readPat})
	if w.Code != http.StatusOK {
		t.Fatalf("executions:read PAT 草稿列表状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	otherPat := createPatAs(t, engine, pm, []string{"cases:read"})
	w = doJSON(t, engine, http.MethodGet, "/api/v1/projects/"+project.Id.String()+"/defect-drafts", "",
		map[string]string{"Authorization": "Bearer " + otherPat})
	if w.Code != http.StatusForbidden {
		t.Fatalf("cases:read PAT 草稿列表状态码 = %d, 期望 403", w.Code)
	}
	writePat := createPatAs(t, engine, pm, []string{"executions:write"})
	w = doJSON(t, engine, http.MethodPost, "/api/v1/plans/"+planID.String()+"/items/"+failedID.String()+"/defect-draft", "",
		map[string]string{"Authorization": "Bearer " + writePat})
	if w.Code != http.StatusCreated {
		t.Fatalf("executions:write PAT 生成草稿状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}

	// blocked item 亦可转（语义：failed/blocked 才可）
	// （构造：把 passed item 重新提交为 blocked）
	_ = submitAndCheck(t, engine, tster, planID, passedID, `{"steps":[{"no":1,"result":"blocked","actual":"环境不可用"}]}`)
	if w := defectDraftRaw(t, engine, tster, planID, passedID, ""); w.Code != http.StatusCreated {
		t.Fatalf("blocked 项转草稿状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}

	// 审计：defect_draft.create
	var n int64
	db.Model(&store.AuditLog{}).Where("action = ?", "defect_draft.create").Count(&n)
	if n == 0 {
		t.Fatal("审计缺少动作 defect_draft.create")
	}
}

// TestDefectDraftCrossPlanIsolation 草稿隔离：p2 的项挂在 p1 路径下生成 → 404（项不属于该计划）。
func TestDefectDraftCrossPlanIsolation(t *testing.T) {
	engine, _, pm, tster, _, _, _, project := plansFixture(t)
	mod := createModuleAs(t, engine, pm, project.Id, "登录", nil)
	c1 := createCaseAs(t, engine, tster, project.Id, mod.Id, "隔离用例")
	p1 := createPlanAs(t, engine, tster, project.Id, "计划一", c1.Id)
	p2 := createPlanAs(t, engine, tster, project.Id, "计划二", c1.Id)
	itemOfP2 := store.ID(p2.Items[0].Id)
	_ = submitAndCheck(t, engine, tster, store.ID(p2.Id), itemOfP2, `{"steps":[{"no":1,"result":"failed"}]}`)
	w := defectDraftRaw(t, engine, tster, store.ID(p1.Id), itemOfP2, "")
	if w.Code != http.StatusNotFound {
		t.Fatalf("跨计划生成草稿状态码 = %d, 期望 404, 响应 %s", w.Code, w.Body.String())
	}
}

// TestListItemAttachments 按执行项列附件（M3 修复补齐）：上传 2 个附件挂同一 item →
// 列表返回 2 条（按上传序，viewer 只读成员可读）；未挂附件项返回空数组；非成员 404
// （不泄露存在性）/未登录 401/非法 ID 400；项不属于该计划 → 404；审计 attachment.list。
func TestListItemAttachments(t *testing.T) {
	engine, db, pm, tster, _, viewer, outsider, project := plansFixture(t)
	mod := createModuleAs(t, engine, pm, project.Id, "附件列表", nil)
	c1 := createCaseAs(t, engine, tster, project.Id, mod.Id, "列表用例")
	p1 := createPlanAs(t, engine, tster, project.Id, "计划一", c1.Id)
	item := p1.Items[0]
	planID, itemID := store.ID(p1.Id), store.ID(item.Id)
	listPath := "/api/v1/plans/" + planID.String() + "/items/" + itemID.String() + "/attachments"

	// 未挂附件的项 → 空数组（非 null，前端可直接渲染）
	w := doJSON(t, engine, http.MethodGet, listPath, "", cookieHeader(tster))
	if w.Code != http.StatusOK || w.Body.String() != "[]" {
		t.Fatalf("空附件列表状态码 = %d, 期望 200 且空数组, 响应 %s", w.Code, w.Body.String())
	}

	// 上传 2 个附件挂同一 item → 列表返回 2 条（按上传序）
	att1 := uploadFileAs(t, engine, tster, "a1.txt", []byte("step 1 ok"), &itemID)
	att2 := uploadFileAs(t, engine, tster, "a2.png", bytes.Repeat([]byte{1}, 32), &itemID)
	w = doJSON(t, engine, http.MethodGet, listPath, "", cookieHeader(viewer))
	if w.Code != http.StatusOK {
		t.Fatalf("成员列表状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var list []AttachmentInfo
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("解析附件列表失败: %v, 响应 %s", err, w.Body.String())
	}
	if len(list) != 2 || list[0].Id != att1.Id || list[1].Id != att2.Id {
		t.Fatalf("附件列表应按上传序返回 2 条: got %d 条 %+v", len(list), list)
	}
	if list[0].FileName != "a1.txt" || list[0].ContentType != "text/plain" ||
		list[0].PlanItemId == nil || list[0].PlanItemId.String() != itemID.String() {
		t.Fatalf("列表元素字段回显异常: %+v", list[0])
	}
	// ID 字符串化（数组元素字段以带引号字符串出现）
	if !strings.Contains(w.Body.String(), `"id":"`) || !strings.Contains(w.Body.String(), `"plan_item_id":"`) {
		t.Fatalf("附件列表 id/plan_item_id 应为带引号字符串: %s", w.Body.String())
	}

	// 非成员语义退役 → 200（read 全员可见）；未登录 401；非法计划项 ID 400
	if w := doJSON(t, engine, http.MethodGet, listPath, "", cookieHeader(outsider)); w.Code != http.StatusOK {
		t.Fatalf("非成员列表状态码 = %d, 期望 200（read 全员可见）, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodGet, listPath, "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录列表状态码 = %d, 期望 401", w.Code)
	}
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/plans/"+planID.String()+"/items/abc/attachments", "", cookieHeader(tster)); w.Code != http.StatusBadRequest {
		t.Fatalf("非法计划项 ID 状态码 = %d, 期望 400", w.Code)
	}

	// 项不属于该计划（p2 的项挂在 p1 路径下）→ 404
	p2 := createPlanAs(t, engine, tster, project.Id, "计划二", c1.Id)
	w = doJSON(t, engine, http.MethodGet,
		"/api/v1/plans/"+planID.String()+"/items/"+store.ID(p2.Items[0].Id).String()+"/attachments", "", cookieHeader(tster))
	if w.Code != http.StatusNotFound {
		t.Fatalf("跨计划列表状态码 = %d, 期望 404, 响应 %s", w.Code, w.Body.String())
	}

	// 审计：attachment.list
	var n int64
	db.Model(&store.AuditLog{}).Where("action = ?", "attachment.list").Count(&n)
	if n == 0 {
		t.Fatal("审计缺少动作 attachment.list")
	}
}
