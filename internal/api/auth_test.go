package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/ai"
	"github.com/Chen-kaiyuan/Litmus/internal/config"
	"github.com/Chen-kaiyuan/Litmus/internal/gitlab"
	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

const testAdminPassword = "pass-123456"

// newTestServer 构建与 cmd/server 相同中间件链的测试服务（RequestLogger 省略以降噪）。
// AI Provider 用空 Mock（生成链路测试用 newGenerationServer 注入响应）；加密密钥用测试固定值
// （M3-3 环境敏感变量加解密用；无密钥场景见 envs_test.go 的 newEnvServer）。
func newTestServer(t *testing.T) (*gin.Engine, *gorm.DB) {
	t.Helper()
	engine, db, _ := newGenerationServer(t, nil, nil, nil)
	return engine, db
}

// newGenerationServer 构建注入 Mock Provider 的测试服务（生成链路与缺陷分析共用）：
// responses 按调用次序返回（耗尽后循环）、errors 按次序注入失败、feishuFetch 注入飞书拉取桩。
func newGenerationServer(t *testing.T, responses []string, errs []error, feishuFetch service.FeishuFetcher) (*gin.Engine, *gorm.DB, *ai.Mock) {
	return newServerWithSecurity(t, responses, errs, feishuFetch, config.SecurityConfig{EncryptionKey: testEnvKeyB64()})
}

// newServerWithSecurity 构建指定加密密钥的测试服务（envs 无密钥 400 场景传空 SecurityConfig）；
// 缺陷分析注入同一 Mock（缺陷分析测试经 newGenerationServer 传入响应即可）。
func newServerWithSecurity(t *testing.T, responses []string, errs []error, feishuFetch service.FeishuFetcher, security config.SecurityConfig) (*gin.Engine, *gorm.DB, *ai.Mock) {
	t.Helper()
	mock := ai.NewMock(responses, errs...)
	return newServerCore(t, mock, feishuFetch, security, mock)
}

// newServerCore 测试服务核心装配：mock 注入生成会话，defectProvider 注入缺陷分析
// （显式 nil 走 M4-2 Provider 未配置降级分支——见 defect_analysis_test.go）；
// GitLab 同步默认不注入（nil=未配置，走 M4-3 降级分支——见 gitlab_sync_test.go 的
// newServerCoreWithGitlab）。
func newServerCore(t *testing.T, mock *ai.Mock, feishuFetch service.FeishuFetcher, security config.SecurityConfig, defectProvider ai.Provider) (*gin.Engine, *gorm.DB, *ai.Mock) {
	t.Helper()
	return newServerCoreWithGitlab(t, mock, feishuFetch, security, defectProvider, nil)
}

// newServerCoreWithGitlab 在核心装配基础上注入 GitLab 同步服务（M4-3 接口测试用）；
// notify 恒为降级实例（client nil，M5-3 通知注入见 notify_test.go 的 notifyFixture）。
func newServerCoreWithGitlab(t *testing.T, mock *ai.Mock, feishuFetch service.FeishuFetcher, security config.SecurityConfig, defectProvider ai.Provider, gitlabSync *service.GitlabSyncService) (*gin.Engine, *gorm.DB, *ai.Mock) {
	t.Helper()
	db := openTestDB(t)
	return assembleTestServer(t, db, mock, feishuFetch, security, defectProvider, gitlabSync, service.NewNotifyService(db, nil), nil)
}

// openTestDB 打开测试数据库（临时目录 SQLite + 迁移 + 初始管理员）。
// gitlab 同步 fixture 需要先建数据再构造同步服务（单项目映射依赖项目 ID），故拆出复用。
func openTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := store.Open(config.DatabaseConfig{Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "test.db")})
	if err != nil {
		t.Fatalf("打开数据库失败: %v", err)
	}
	if err := store.Migrate(db); err != nil {
		t.Fatalf("执行迁移失败: %v", err)
	}
	// 知识库 FTS5 索引（同 main 装配：SQLite 惰性创建，PG 无操作）
	if err := store.EnsureKnowledgeFTS(db); err != nil {
		t.Fatalf("初始化知识库 FTS 失败: %v", err)
	}
	if err := service.EnsureAdmin(db, "admin", testAdminPassword); err != nil {
		t.Fatalf("创建测试管理员失败: %v", err)
	}
	// 身份字典种子（同 main 装配：严格模式下 users.job_role 校验依赖字典已播种）
	if err := service.EnsureJobRoles(db); err != nil {
		t.Fatalf("初始化测试身份字典失败: %v", err)
	}
	// 代码分析维度字典种子（同 main 装配：发起分析的维度校验依赖字典已播种）
	if err := service.EnsureAnalysisDims(db); err != nil {
		t.Fatalf("初始化测试维度字典失败: %v", err)
	}
	return db
}

// assembleTestServer 在指定 db 上装配测试服务（同一 db 可装配多个 engine——gitlab 同步
// fixture 用第一台建数据、第二台注入同步服务，会话 cookie 跨 engine 通用）；
// notify 注入飞书通知服务（nil 或内容 client=nil 均为降级模式，见 notify_test.go）。
// mock/defectProvider 分别注入生成会话与缺陷分析的 AI 运行时 Holder（生成与缺陷分析
// 可独立降级）；代码分析复用缺陷分析的 AI Holder，codeGitlab 注入其出向客户端
// （nil=未配置，发起分析 400——code_analysis_test.go 注入假 GitLab）；集成配置服务仅
// KV 用途（holders=nil，不触发热重建）。
func assembleTestServer(t *testing.T, db *gorm.DB, mock *ai.Mock, feishuFetch service.FeishuFetcher, security config.SecurityConfig, defectProvider ai.Provider, gitlabSync *service.GitlabSyncService, notify *service.NotifyService, codeGitlab *gitlab.Client) (*gin.Engine, *gorm.DB, *ai.Mock) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	genAI := service.NewHolder(service.AIRuntime{Provider: mock, Type: "mock", Model: "mock"})
	defectAI := service.NewHolder(service.AIRuntime{Provider: defectProvider, Type: "mock", Model: "mock"})
	svc := service.New(db)
	engine := gin.New()
	engine.Use(middleware.Audit(db), gin.Recovery())
	RegisterHandlersWithOptions(engine, &Server{
		Auth:         svc,
		Users:        service.NewUserService(db),
		Projects:     service.NewProjectService(db),
		Modules:      service.NewModuleService(db),
		Cases:        service.NewCaseService(db),
		Plans:        service.NewPlanService(db, notify),
		Generations:  service.NewGenerationService(db, genAI, service.NewHolder(feishuFetch), service.NewCaseService(db), service.NewKnowledgeService(db)),
		Attachments:  service.NewAttachmentService(db, filepath.Join(t.TempDir(), "attachments")),
		DefectDrafts: service.NewDefectDraftService(db),
		Defects:      service.NewDefectService(db, defectAI, gitlabSync, notify),
		GitlabSync:   gitlabSync,
		Envs:         service.NewEnvService(db, security),
		JobRoles:     service.NewJobRoleService(db),
		Knowledge:    service.NewKnowledgeService(db),
		Skills:       service.NewSkillsService(db),
		Agents:       service.NewAgentService(db),
		Evaluations:  service.NewEvaluationService(db, func(modelID int64) (ai.Provider, string, error) { return mock, "test-independent-judge", nil }),
		Iterations:   service.NewIterationService(db, func(modelID int64) (ai.Provider, string, error) { return mock, "test-iteration-model", nil }),
		Dashboards:   service.NewDashboardService(db),
		Settings:     service.NewSettingsService(db, security, &config.Config{}, nil),
		CodeAnalyses: service.NewCodeAnalysisService(db, defectAI, service.NewHolder(codeGitlab)),
		CodeDims:     service.NewAnalysisDimService(db),
		Vault:        service.NewVaultService(db, []byte("0123456789abcdef0123456789abcdef")),
		Workers:      service.NewWorkerService(db),
		Watchplans:   service.NewWatchPlanService(db),
		Audit:        service.NewAuditService(db),
	}, GinServerOptions{
		Middlewares: []MiddlewareFunc{MiddlewareFunc(middleware.Auth(svc))},
	})
	return engine, db, mock
}

func doJSON(t *testing.T, engine *gin.Engine, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	return w
}

// login 携用户名密码登录，返回会话 cookie。
func login(t *testing.T, engine *gin.Engine, username, password string) *http.Cookie {
	t.Helper()
	w := doJSON(t, engine, http.MethodPost, "/api/v1/auth/login",
		`{"username":"`+username+`","password":"`+password+`"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("登录 %s 状态码 = %d, 期望 200, 响应 %s", username, w.Code, w.Body.String())
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == middleware.SessionCookie {
			if !c.HttpOnly {
				t.Error("会话 cookie 必须 HttpOnly")
			}
			return c
		}
	}
	t.Fatal("登录响应未设置 litmus_session cookie")
	return nil
}

// loginAdmin 以初始管理员登录（MR-2 既有用例的便捷入口）。
func loginAdmin(t *testing.T, engine *gin.Engine) *http.Cookie {
	t.Helper()
	return login(t, engine, "admin", testAdminPassword)
}

func TestLoginSuccessAndMe(t *testing.T) {
	engine, _ := newTestServer(t)

	w := doJSON(t, engine, http.MethodPost, "/api/v1/auth/login",
		`{"username":"admin","password":"`+testAdminPassword+`"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("登录状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var user UserInfo
	if err := json.Unmarshal(w.Body.Bytes(), &user); err != nil {
		t.Fatalf("解析登录响应失败: %v", err)
	}
	if user.Username != "admin" || !user.IsAdmin || user.Id == 0 {
		t.Fatalf("登录响应用户字段异常: %+v", user)
	}

	// 未带 cookie 访问 /auth/me 应 401
	w = doJSON(t, engine, http.MethodGet, "/api/v1/auth/me", "", nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录访问 /auth/me 状态码 = %d, 期望 401", w.Code)
	}

	// 带 cookie 访问 /auth/me 应返回当前用户
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil)
	req.AddCookie(loginAdmin(t, engine))
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("cookie 访问 /auth/me 状态码 = %d, 期望 200", rec.Code)
	}
	var me UserInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &me); err != nil {
		t.Fatalf("解析 /auth/me 响应失败: %v", err)
	}
	if me.Username != "admin" || !me.IsAdmin {
		t.Fatalf("/auth/me 响应异常: %+v", me)
	}
}

func TestLoginWrongPassword(t *testing.T) {
	engine, db := newTestServer(t)

	w := doJSON(t, engine, http.MethodPost, "/api/v1/auth/login",
		`{"username":"admin","password":"wrong-password"}`, nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("错误密码登录状态码 = %d, 期望 401", w.Code)
	}

	// 登录失败也应落审计（匿名、status 401、action=auth.login）
	var log store.AuditLog
	if err := db.Where("action = ? AND status_code = ?", "auth.login", http.StatusUnauthorized).First(&log).Error; err != nil {
		t.Fatalf("登录失败应有审计记录: %v", err)
	}
	if log.UserID != nil || log.Source != "" {
		t.Fatalf("登录失败审计应为匿名: %+v", log)
	}

	// 不存在的用户同样 401（不泄露用户是否存在）
	w = doJSON(t, engine, http.MethodPost, "/api/v1/auth/login", `{"username":"nobody","password":"x"}`, nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("不存在用户登录状态码 = %d, 期望 401", w.Code)
	}
}

func TestLogoutInvalidatesSession(t *testing.T) {
	engine, db := newTestServer(t)

	cookie := loginAdmin(t, engine)
	var sessions int64
	db.Model(&store.Session{}).Count(&sessions)
	if sessions != 1 {
		t.Fatalf("登录后 session 数 = %d, 期望 1", sessions)
	}

	w := doJSON(t, engine, http.MethodPost, "/api/v1/auth/logout", "", map[string]string{
		"Cookie": cookie.Name + "=" + cookie.Value,
	})
	if w.Code != http.StatusNoContent {
		t.Fatalf("登出状态码 = %d, 期望 204", w.Code)
	}

	// 服务端 session 已删除
	db.Model(&store.Session{}).Count(&sessions)
	if sessions != 0 {
		t.Fatalf("登出后 session 数 = %d, 期望 0", sessions)
	}

	// 旧 cookie 不再可用
	w = doJSON(t, engine, http.MethodGet, "/api/v1/auth/me", "", map[string]string{
		"Cookie": cookie.Name + "=" + cookie.Value,
	})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("登出后访问 /auth/me 状态码 = %d, 期望 401", w.Code)
	}
}

func TestSessionExpired(t *testing.T) {
	engine, db := newTestServer(t)

	cookie := loginAdmin(t, engine)
	if err := db.Exec("UPDATE sessions SET expires_at = ?", time.Now().Add(-time.Hour)).Error; err != nil {
		t.Fatalf("篡改会话过期时间失败: %v", err)
	}

	w := doJSON(t, engine, http.MethodGet, "/api/v1/auth/me", "", map[string]string{
		"Cookie": cookie.Name + "=" + cookie.Value,
	})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("过期会话访问 /auth/me 状态码 = %d, 期望 401", w.Code)
	}

	// 过期会话应被顺带清理
	var sessions int64
	db.Model(&store.Session{}).Count(&sessions)
	if sessions != 0 {
		t.Fatalf("过期会话应被清理, 剩余 %d", sessions)
	}
}

// TestChangePassword 自助修改密码全链路验收：改密成功（204，旧密码登录 401 / 新密码登录 200）→
// 旧密码错误 400（文案含「旧密码不正确」，原密码仍可登录）→ 其他会话吊销（会话1 改密后
// 会话1 /auth/me 200、会话2 401）→ 新密码空串 400 → 未登录 401。
func TestChangePassword(t *testing.T) {
	engine, _ := newTestServer(t)
	admin := loginAdmin(t, engine)
	createUserAs(t, engine, admin, "cp1", "改密用户")
	newPwd := "new-pass-654321"

	// 未登录 POST → 401
	w := doJSON(t, engine, http.MethodPost, "/api/v1/auth/password",
		`{"old_password":"`+userPassword+`","new_password":"`+newPwd+`"}`, nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录改密状态码 = %d, 期望 401", w.Code)
	}

	// 新密码空串 → 400
	sess1 := login(t, engine, "cp1", userPassword)
	w = doJSON(t, engine, http.MethodPost, "/api/v1/auth/password",
		`{"old_password":"`+userPassword+`","new_password":""}`, cookieHeader(sess1))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("新密码空串状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}

	// 旧密码错误 → 400 文案含「旧密码不正确」，且原密码仍可登录
	w = doJSON(t, engine, http.MethodPost, "/api/v1/auth/password",
		`{"old_password":"wrong-old","new_password":"`+newPwd+`"}`, cookieHeader(sess1))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("旧密码错误状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
	var e Error
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatalf("解析 400 错误体失败: %v, 响应 %s", err, w.Body.String())
	}
	if !strings.Contains(e.Message, "旧密码不正确") {
		t.Fatalf("旧密码错误文案异常: %q", e.Message)
	}
	w = doJSON(t, engine, http.MethodPost, "/api/v1/auth/login",
		`{"username":"cp1","password":"`+userPassword+`"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("改密失败后原密码登录状态码 = %d, 期望 200", w.Code)
	}

	// 会话吊销：u1 开两个登录会话，会话1 改密 → 会话1 /auth/me 200、会话2 401
	sess2 := login(t, engine, "cp1", userPassword)
	w = doJSON(t, engine, http.MethodPost, "/api/v1/auth/password",
		`{"old_password":"`+userPassword+`","new_password":"`+newPwd+`"}`, cookieHeader(sess1))
	if w.Code != http.StatusNoContent {
		t.Fatalf("改密状态码 = %d, 期望 204, 响应 %s", w.Code, w.Body.String())
	}
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/auth/me", "", cookieHeader(sess1)); w.Code != http.StatusOK {
		t.Fatalf("改密后当前会话 /auth/me 状态码 = %d, 期望 200", w.Code)
	}
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/auth/me", "", cookieHeader(sess2)); w.Code != http.StatusUnauthorized {
		t.Fatalf("改密后其他会话 /auth/me 状态码 = %d, 期望 401", w.Code)
	}

	// 改密后：旧密码登录 401、新密码登录 200
	w = doJSON(t, engine, http.MethodPost, "/api/v1/auth/login",
		`{"username":"cp1","password":"`+userPassword+`"}`, nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("改密后旧密码登录状态码 = %d, 期望 401", w.Code)
	}
	w = doJSON(t, engine, http.MethodPost, "/api/v1/auth/login",
		`{"username":"cp1","password":"`+newPwd+`"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("改密后新密码登录状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
}

func TestPATCreateListRevokeAndAudit(t *testing.T) {
	engine, db := newTestServer(t)
	cookie := loginAdmin(t, engine)
	authHeader := map[string]string{"Cookie": cookie.Name + "=" + cookie.Value}

	// 未认证创建 PAT → 401
	w := doJSON(t, engine, http.MethodPost, "/api/v1/pat", `{"name":"x"}`, nil)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录创建 PAT 状态码 = %d, 期望 401", w.Code)
	}

	// 创建 PAT：明文仅本次返回
	w = doJSON(t, engine, http.MethodPost, "/api/v1/pat",
		`{"name":"本地 agent","scopes":["cases:read","cases:write"]}`, authHeader)
	if w.Code != http.StatusCreated {
		t.Fatalf("创建 PAT 状态码 = %d, 期望 201, 响应 %s", w.Code, w.Body.String())
	}
	var created PatCreated
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("解析创建 PAT 响应失败: %v", err)
	}
	if !strings.HasPrefix(created.Token, "litmus_") || len(created.Token) != len("litmus_")+32 {
		t.Fatalf("PAT 明文格式异常: %q", created.Token)
	}
	// ID 必须以字符串形式出现在 JSON 中（JS Number 精度保护）
	if !strings.Contains(w.Body.String(), `"id":"`+created.Id.String()+`"`) {
		t.Fatalf("PAT 响应 id 应为带引号字符串: %s", w.Body.String())
	}
	if len(created.Scopes) != 2 {
		t.Fatalf("PAT scopes 异常: %v", created.Scopes)
	}

	// 库内只存哈希
	var pat store.PersonalAccessToken
	if err := db.First(&pat, "id = ?", int64(created.Id)).Error; err != nil {
		t.Fatalf("查询 PAT 失败: %v", err)
	}
	if pat.TokenHash == created.Token || len(pat.TokenHash) != 64 {
		t.Fatalf("库内应存 SHA-256 哈希: %q", pat.TokenHash)
	}

	// 列表不含明文
	w = doJSON(t, engine, http.MethodGet, "/api/v1/pat", "", authHeader)
	if w.Code != http.StatusOK {
		t.Fatalf("PAT 列表状态码 = %d, 期望 200", w.Code)
	}
	if strings.Contains(w.Body.String(), created.Token) {
		t.Fatal("PAT 列表不应包含明文 token")
	}
	var list []PatInfo
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatalf("解析 PAT 列表失败: %v", err)
	}
	if len(list) != 1 || list[0].Id != created.Id || list[0].LastUsedAt != nil {
		t.Fatalf("PAT 列表内容异常: %+v", list)
	}

	// 用 PAT 调健康检查 → 200，且命中更新 last_used_at
	patHeader := map[string]string{"Authorization": "Bearer " + created.Token}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/health", "", patHeader)
	if w.Code != http.StatusOK {
		t.Fatalf("PAT 调 health 状态码 = %d, 期望 200", w.Code)
	}
	if err := db.First(&pat, "id = ?", int64(created.Id)).Error; err != nil {
		t.Fatalf("查询 PAT 失败: %v", err)
	}
	if pat.LastUsedAt == nil {
		t.Fatal("PAT 命中后应更新 last_used_at")
	}

	// audit_logs 有该次调用记录（source=api）
	var audit store.AuditLog
	if err := db.Where("action = ? AND source = ?", "health.check", service.SourceAPI).First(&audit).Error; err != nil {
		t.Fatalf("PAT 调 health 应有 source=api 的审计记录: %v", err)
	}
	if audit.UserID == nil || *audit.UserID != adminUserID(t, db) {
		t.Fatalf("审计记录 user_id 异常: %+v", audit)
	}
	if audit.Method != "GET" || audit.Path != "/api/v1/health" || audit.StatusCode != 200 {
		t.Fatalf("审计记录请求信息异常: %+v", audit)
	}

	// 吊销 → PAT 不再可用（401）
	w = doJSON(t, engine, http.MethodDelete, "/api/v1/pat/"+created.Id.String(), "", authHeader)
	if w.Code != http.StatusNoContent {
		t.Fatalf("吊销 PAT 状态码 = %d, 期望 204", w.Code)
	}
	w = doJSON(t, engine, http.MethodGet, "/api/v1/health", "", patHeader)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("已吊销 PAT 调 health 状态码 = %d, 期望 401", w.Code)
	}

	// 吊销动作本身有审计记录
	var revokeAudit store.AuditLog
	if err := db.Where("action = ? AND source = ?", "pat.revoke", service.SourceWeb).First(&revokeAudit).Error; err != nil {
		t.Fatalf("吊销 PAT 应有 source=web 的审计记录: %v", err)
	}

	// 吊销不存在的 PAT → 404
	w = doJSON(t, engine, http.MethodDelete, "/api/v1/pat/999", "", authHeader)
	if w.Code != http.StatusNotFound {
		t.Fatalf("吊销不存在 PAT 状态码 = %d, 期望 404", w.Code)
	}
}

func TestPATCannotCreatePAT(t *testing.T) {
	engine, _ := newTestServer(t)
	admin := loginAdmin(t, engine)
	token := createPatAs(t, engine, admin, []string{"cases:read"})

	w := doJSON(t, engine, http.MethodPost, "/api/v1/pat", `{"name":"escalated"}`,
		map[string]string{"Authorization": "Bearer " + token})
	if w.Code != http.StatusForbidden {
		t.Fatalf("PAT 签发新 PAT 状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
	}
}

func TestPATCannotAccessGlobalAdminEndpoints(t *testing.T) {
	engine, _ := newTestServer(t)
	admin := loginAdmin(t, engine)
	token := createPatAs(t, engine, admin, []string{"cases:read"})

	for _, tc := range []struct {
		method, path, body string
	}{
		{http.MethodPost, "/api/v1/users", `{"username":"pat-created-user","password":"pass-123456"}`},
		{http.MethodGet, "/api/v1/sessions", ""},
		{http.MethodGet, "/api/v1/job-roles", ""},
		{http.MethodGet, "/api/v1/integrations", ""},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			w := doJSON(t, engine, tc.method, tc.path, tc.body,
				map[string]string{"Authorization": "Bearer " + token})
			if w.Code != http.StatusForbidden {
				t.Fatalf("受限 PAT 访问全局管理接口状态码 = %d, 期望 403, 响应 %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestPatInvalidScope(t *testing.T) {
	engine, _ := newTestServer(t)
	cookie := loginAdmin(t, engine)

	w := doJSON(t, engine, http.MethodPost, "/api/v1/pat",
		`{"name":"bad","scopes":["cases:view"]}`,
		map[string]string{"Cookie": cookie.Name + "=" + cookie.Value})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("非法 scope 创建 PAT 状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
}

func TestLarkOAuthStateBoundToBrowser(t *testing.T) {
	db := openTestDB(t)
	cfg := &config.Config{Feishu: config.FeishuConfig{
		AppID: "lark-test-app", AppKey: "lark-test-secret",
		BaseURL: "http://127.0.0.1:1", RedirectURI: "https://litmus.example.com/api/v1/auth/lark/callback",
	}}
	settings := service.NewSettingsService(db, config.SecurityConfig{EncryptionKey: testEnvKeyB64()}, cfg, nil)
	if err := settings.EnsureSettings(cfg); err != nil {
		t.Fatalf("初始化 Lark 测试设置失败: %v", err)
	}
	server := &Server{LarkAuth: service.NewLarkAuth(db, settings, cfg)}
	engine := gin.New()
	RegisterHandlersWithOptions(engine, server, GinServerOptions{})

	start := httptest.NewRecorder()
	engine.ServeHTTP(start, httptest.NewRequest(http.MethodGet, "/api/v1/auth/lark/start", nil))
	if start.Code != http.StatusFound {
		t.Fatalf("Lark start 状态码 = %d, 期望 302, 响应 %s", start.Code, start.Body.String())
	}
	location, err := url.Parse(start.Header().Get("Location"))
	if err != nil {
		t.Fatalf("解析 Lark 授权地址失败: %v", err)
	}
	state := location.Query().Get("state")
	if state == "" {
		t.Fatal("Lark 授权地址缺少 state")
	}
	var stateCookie *http.Cookie
	for _, cookie := range start.Result().Cookies() {
		if cookie.Name == "litmus_lark_oauth_state" {
			stateCookie = cookie
		}
	}
	if stateCookie == nil {
		t.Error("Lark start 应设置 OAuth state cookie")
	} else if stateCookie.Value != state || !stateCookie.HttpOnly || stateCookie.Path != "/api/v1/auth/lark" || stateCookie.SameSite != http.SameSiteLaxMode {
		t.Errorf("OAuth state cookie 属性异常: %+v", stateCookie)
	}

	for _, tc := range []struct {
		name, cookie string
	}{{"缺少 cookie", ""}, {"cookie 不匹配", "wrong-state"}} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/lark/callback?code=test-code&state="+url.QueryEscape(state), nil)
			if tc.cookie != "" {
				req.AddCookie(&http.Cookie{Name: "litmus_lark_oauth_state", Value: tc.cookie})
			}
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			if w.Code != http.StatusFound || w.Header().Get("Location") != "/login?lark_error=invalid_state" {
				t.Fatalf("非法 OAuth 回调应拒绝：状态码 = %d, Location = %q", w.Code, w.Header().Get("Location"))
			}
		})
	}
}

func TestAuditCoversEveryAPIRequest(t *testing.T) {
	engine, db := newTestServer(t)

	// 匿名访问公开接口 + 未命中路由的 404 都应留痕
	doJSON(t, engine, http.MethodGet, "/api/v1/health", "", nil)
	doJSON(t, engine, http.MethodGet, "/api/v1/not-exist", "", nil)

	var count int64
	db.Model(&store.AuditLog{}).Where("path IN ?", []string{"/api/v1/health", "/api/v1/not-exist"}).Count(&count)
	if count != 2 {
		t.Fatalf("审计记录数 = %d, 期望 2（含 404 请求）", count)
	}
}

func adminUserID(t *testing.T, db *gorm.DB) int64 {
	t.Helper()
	var u store.User
	if err := db.First(&u, "username = ?", "admin").Error; err != nil {
		t.Fatalf("查询用户 admin 失败: %v", err)
	}
	return u.ID
}

// sessionIDOf 计算会话 cookie 明文对应的库内会话 ID（SHA-256 十六进制）。
func sessionIDOf(c *http.Cookie) string {
	sum := sha256.Sum256([]byte(c.Value))
	return hex.EncodeToString(sum[:])
}

// TestSessions 会话管理全链路验收：列表（数量/倒序/用户字段/is_current 标记且不泄露 token
// 明文）→ 踢普通用户会话（204、其 /auth/me 401、其他会话不受影响）→ 踢自己当前会话
// 409（文案含「退出登录」且会话保留）→ 踢不存在的 64hex 404 / 非法格式 400 →
// 非 admin GET/DELETE 403 → 未登录 401。
func TestSessions(t *testing.T) {
	engine, db := newTestServer(t)

	// 未登录 → 401（GET / DELETE）
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/sessions", "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录 GET /sessions 状态码 = %d, 期望 401", w.Code)
	}
	if w := doJSON(t, engine, http.MethodDelete, "/api/v1/sessions/"+strings.Repeat("0", 64), "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("未登录 DELETE /sessions 状态码 = %d, 期望 401", w.Code)
	}

	admin1 := loginAdmin(t, engine)
	// 普通用户（设置身份「测试」验证列表 job_role 透出）
	uID := createUserAs(t, engine, admin1, "sess1", "会话用户")
	if w := doJSON(t, engine, http.MethodPatch, "/api/v1/users/"+uID.String(), `{"job_role":"测试"}`, cookieHeader(admin1)); w.Code != http.StatusOK {
		t.Fatalf("设置用户身份状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	plain := login(t, engine, "sess1", userPassword)

	// 非 admin → 403（GET / DELETE，不删任何会话）
	if w := doJSON(t, engine, http.MethodGet, "/api/v1/sessions", "", cookieHeader(plain)); w.Code != http.StatusForbidden {
		t.Fatalf("非 admin GET /sessions 状态码 = %d, 期望 403", w.Code)
	}
	if w := doJSON(t, engine, http.MethodDelete, "/api/v1/sessions/"+strings.Repeat("0", 64), "", cookieHeader(plain)); w.Code != http.StatusForbidden {
		t.Fatalf("非 admin DELETE /sessions 状态码 = %d, 期望 403", w.Code)
	}

	// 管理员第二次登录（与前一会话隔开时间，保证 created_at 倒序可判）
	time.Sleep(50 * time.Millisecond)
	admin2 := loginAdmin(t, engine)

	// 列表：3 条、倒序、字段、is_current 标记
	w := doJSON(t, engine, http.MethodGet, "/api/v1/sessions", "", cookieHeader(admin2))
	if w.Code != http.StatusOK {
		t.Fatalf("GET /sessions 状态码 = %d, 期望 200, 响应 %s", w.Code, w.Body.String())
	}
	var sessions []SessionInfo
	if err := json.Unmarshal(w.Body.Bytes(), &sessions); err != nil {
		t.Fatalf("解析会话列表失败: %v, 响应 %s", err, w.Body.String())
	}
	if len(sessions) != 3 {
		t.Fatalf("会话数 = %d, 期望 3（admin 两会话 + 普通用户一会话）", len(sessions))
	}
	// 不泄露 token 明文（列表仅含 SHA-256 会话 ID）
	if strings.Contains(w.Body.String(), admin1.Value) || strings.Contains(w.Body.String(), admin2.Value) || strings.Contains(w.Body.String(), plain.Value) {
		t.Fatal("会话列表不应包含 token 明文")
	}
	// 倒序：最新登录的 admin2 在首位，创建时间单调不增
	if sessions[0].Id != sessionIDOf(admin2) || sessions[0].Username != "admin" {
		t.Fatalf("列表首位应为最新登录的 admin 会话, 实际 id=%s username=%q", sessions[0].Id, sessions[0].Username)
	}
	for i := 1; i < len(sessions); i++ {
		if sessions[i-1].CreatedAt.Before(sessions[i].CreatedAt) {
			t.Fatalf("列表应按登录时间倒序: [%d]=%s 晚于 [%d]=%s", i-1, sessions[i-1].CreatedAt, i, sessions[i].CreatedAt)
		}
	}
	// is_current 标记：仅 admin2（请求者当前会话）为 true
	currents := 0
	for _, s := range sessions {
		if s.IsCurrent {
			currents++
		}
	}
	if currents != 1 || !sessions[0].IsCurrent {
		t.Fatalf("is_current 标记异常: true 行数 = %d, 首位 is_current = %v", currents, sessions[0].IsCurrent)
	}
	// 普通用户行：username/display_name/job_role 透出
	var plainRow *SessionInfo
	for i := range sessions {
		if sessions[i].Id == sessionIDOf(plain) {
			plainRow = &sessions[i]
		}
	}
	if plainRow == nil {
		t.Fatal("会话列表中未找到普通用户会话")
	}
	if plainRow.Username != "sess1" || plainRow.DisplayName != "会话用户" || plainRow.JobRole == nil || *plainRow.JobRole != "测试" {
		t.Fatalf("普通用户会话字段异常: %+v", plainRow)
	}
	if plainRow.IsCurrent {
		t.Fatal("普通用户会话 is_current 应为 false")
	}

	// 踢普通用户会话 → 204，其 /auth/me 401，其他会话不受影响
	w = doJSON(t, engine, http.MethodDelete, "/api/v1/sessions/"+sessionIDOf(plain), "", cookieHeader(admin2))
	if w.Code != http.StatusNoContent {
		t.Fatalf("踢普通用户会话状态码 = %d, 期望 204, 响应 %s", w.Code, w.Body.String())
	}
	if w = doJSON(t, engine, http.MethodGet, "/api/v1/auth/me", "", cookieHeader(plain)); w.Code != http.StatusUnauthorized {
		t.Fatalf("被踢会话访问 /auth/me 状态码 = %d, 期望 401", w.Code)
	}
	if w = doJSON(t, engine, http.MethodGet, "/api/v1/auth/me", "", cookieHeader(admin2)); w.Code != http.StatusOK {
		t.Fatalf("踢其他会话后 admin2 /auth/me 状态码 = %d, 期望 200", w.Code)
	}
	var remaining int64
	if err := db.Model(&store.Session{}).Count(&remaining).Error; err != nil {
		t.Fatalf("统计会话失败: %v", err)
	}
	if remaining != 2 {
		t.Fatalf("踢下线后会话数 = %d, 期望 2", remaining)
	}

	// 踢自己当前会话 → 409（文案含「退出登录」，会话保留）
	w = doJSON(t, engine, http.MethodDelete, "/api/v1/sessions/"+sessionIDOf(admin2), "", cookieHeader(admin2))
	if w.Code != http.StatusConflict {
		t.Fatalf("踢当前会话状态码 = %d, 期望 409, 响应 %s", w.Code, w.Body.String())
	}
	if msg := decodeErrorMessage(t, w); !strings.Contains(msg, "退出登录") {
		t.Fatalf("踢当前会话 409 文案异常: %q", msg)
	}
	if err := db.Model(&store.Session{}).Count(&remaining).Error; err != nil {
		t.Fatalf("统计会话失败: %v", err)
	}
	if remaining != 2 {
		t.Fatalf("409 拒绝后会话数 = %d, 期望仍为 2", remaining)
	}
	if w = doJSON(t, engine, http.MethodGet, "/api/v1/auth/me", "", cookieHeader(admin2)); w.Code != http.StatusOK {
		t.Fatalf("409 拒绝后当前会话应可用, /auth/me 状态码 = %d", w.Code)
	}

	// 踢不存在的 64hex → 404；非法格式 → 400
	if w = doJSON(t, engine, http.MethodDelete, "/api/v1/sessions/"+strings.Repeat("0", 64), "", cookieHeader(admin2)); w.Code != http.StatusNotFound {
		t.Fatalf("踢不存在会话状态码 = %d, 期望 404, 响应 %s", w.Code, w.Body.String())
	}
	if w = doJSON(t, engine, http.MethodDelete, "/api/v1/sessions/not-hex", "", cookieHeader(admin2)); w.Code != http.StatusBadRequest {
		t.Fatalf("踢非法格式会话状态码 = %d, 期望 400, 响应 %s", w.Code, w.Body.String())
	}
}
