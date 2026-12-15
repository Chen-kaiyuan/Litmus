package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/ai"
	"github.com/Chen-kaiyuan/Litmus/internal/figma"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

const (
	testGenerationDesignURL = "https://www.figma.com/design/abc/File?node-id=1-2"
	testGenerationPlanJSON  = `[{"module_name":"登录","scope":"覆盖登录交互","priority":"P0","notes":""}]`
	testGenerationCaseJSON  = `[{"plan_item_id":1,"title":"点击登录按钮提交账号","precondition":"已打开登录页","priority":"P0","steps":[{"no":1,"step":"输入账号并点击登录","expected":"提交登录并展示加载状态"}],"tags":["登录"]}]`
)

type generationDesignFetcherFake struct {
	mu       sync.Mutex
	calls    int
	snapshot *figma.Snapshot
	err      error
}

func (f *generationDesignFetcherFake) Ping(context.Context) error { return nil }

func (f *generationDesignFetcherFake) FetchSnapshot(_ context.Context, ref figma.DesignRef) (*figma.Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	snapshot := *f.snapshot
	snapshot.Ref = ref
	return &snapshot, nil
}

func (f *generationDesignFetcherFake) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type generationProviderFake struct {
	mu    sync.Mutex
	calls [][]ai.Message
}

func (p *generationProviderFake) ChatCompletion(_ context.Context, messages []ai.Message) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	copied := append([]ai.Message(nil), messages...)
	p.calls = append(p.calls, copied)
	for _, message := range messages {
		if strings.Contains(message.Content, "## 已采纳计划行") {
			return testGenerationCaseJSON, nil
		}
	}
	return testGenerationPlanJSON, nil
}

func (p *generationProviderFake) Calls() [][]ai.Message {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([][]ai.Message, len(p.calls))
	copy(out, p.calls)
	return out
}

func (p *generationProviderFake) ImageCalls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	count := 0
	for _, call := range p.calls {
		for _, message := range call {
			if len(message.Images) > 0 {
				count++
				break
			}
		}
	}
	return count
}

type generationDesignFixture struct {
	service  *GenerationService
	db       *gorm.DB
	identity *Identity
	project  *store.Project
	fetcher  *generationDesignFetcherFake
	provider *generationProviderFake
	legacy   *generationProviderFake
	aiHolder *Holder[AIRuntime]
}

func newGenerationWithDesignFakes(t *testing.T) *generationDesignFixture {
	t.Helper()
	admin, db := newSettingsDB(t)
	if err := store.EnsureKnowledgeFTS(db); err != nil {
		t.Fatalf("初始化知识库索引失败: %v", err)
	}
	project := &store.Project{Name: "设计生成项目", Code: "DG01", CreatedBy: admin.ID}
	if err := db.Create(project).Error; err != nil {
		t.Fatalf("创建项目失败: %v", err)
	}
	for _, model := range []store.AIModel{
		{ID: 9, APIFormat: "openai-chat", ModelID: "gpt-vision", BaseURL: "https://vision.example.com", VisionEnabled: true, Enabled: true},
		{ID: 10, APIFormat: "openai-chat", ModelID: "gpt-text", BaseURL: "https://text.example.com", Enabled: true},
	} {
		if err := db.Create(&model).Error; err != nil {
			t.Fatalf("创建模型引用失败: %v", err)
		}
	}
	provider := &generationProviderFake{}
	legacy := &generationProviderFake{}
	fetcher := &generationDesignFetcherFake{snapshot: &figma.Snapshot{
		Content:    "登录界面包含账号输入框与登录按钮，点击后展示加载状态。",
		Screenshot: []byte{0x89, 0x50, 0x4e, 0x47}, ScreenshotMIME: "image/png",
	}}
	runtime := AIRuntime{
		Provider: legacy, Type: "legacy", Model: "legacy-model", DefaultVision: true,
		Models: map[int64]AIModelRuntime{
			9:  {ID: 9, Provider: provider, Type: "openai-chat", Model: "gpt-vision", Vision: true, Enabled: true},
			10: {ID: 10, Provider: provider, Type: "openai-chat", Model: "gpt-text", Vision: false, Enabled: true},
		},
	}
	aiHolder := NewHolder(runtime)
	service := NewGenerationService(db, aiHolder, NewHolder[FeishuFetcher](nil),
		NewCaseService(db), NewKnowledgeService(db), NewHolder[figma.DesignFetcher](fetcher))
	return &generationDesignFixture{
		service: service, db: db, identity: &Identity{UserID: admin.ID, IsAdmin: true}, project: project,
		fetcher: fetcher, provider: provider, legacy: legacy, aiHolder: aiHolder,
	}
}

func (f *generationDesignFixture) sessionCount(t *testing.T) int64 {
	t.Helper()
	var count int64
	if err := f.db.Model(&store.AIGenerationSession{}).Count(&count).Error; err != nil {
		t.Fatalf("统计会话失败: %v", err)
	}
	return count
}

func (f *generationDesignFixture) adoptFirstPlan(t *testing.T, detail *GenerationDetail) {
	t.Helper()
	if len(detail.PlanItems) == 0 {
		t.Fatalf("没有可勾选的计划行: %+v", detail)
	}
	if _, err := f.service.UpdatePlanItem(f.identity, detail.Session.ID, detail.PlanItems[0].ID, true); err != nil {
		t.Fatalf("勾选计划行失败: %v", err)
	}
}

func TestCreateGenerationDesignInputMatrix(t *testing.T) {
	for _, tc := range []struct {
		name         string
		input        GenerationInput
		wantPRD      bool
		wantDesign   bool
		wantInvalid  bool
		wantMCPCalls int
	}{
		{name: "PRD only", input: GenerationInput{Source: PRDSourceText, Content: "账号连续输错三次锁定", ModelID: 9}, wantPRD: true},
		{name: "design only", input: GenerationInput{Source: PRDSourceNone, Ref: "ignored", Content: "ignored", DesignRef: testGenerationDesignURL, ModelID: 9}, wantDesign: true, wantMCPCalls: 1},
		{name: "both", input: GenerationInput{Source: PRDSourceText, Content: "账号连续输错三次锁定", DesignRef: testGenerationDesignURL, ModelID: 9}, wantPRD: true, wantDesign: true, wantMCPCalls: 1},
		{name: "neither", input: GenerationInput{Source: PRDSourceNone, ModelID: 9}, wantInvalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGenerationWithDesignFakes(t)
			detail, err := f.service.CreateGeneration(context.Background(), f.identity, f.project.ID, tc.input)
			if tc.wantInvalid {
				if !errors.Is(err, ErrInvalidArgument) {
					t.Fatalf("err=%v, want ErrInvalidArgument", err)
				}
				if f.sessionCount(t) != 0 || f.fetcher.Calls() != 0 || len(f.provider.Calls()) != 0 {
					t.Fatalf("无输入不应产生外部调用或会话: sessions=%d MCP=%d AI=%d", f.sessionCount(t), f.fetcher.Calls(), len(f.provider.Calls()))
				}
				return
			}
			if err != nil {
				t.Fatalf("CreateGeneration 失败: %v", err)
			}
			if (detail.Session.PRDContent != "") != tc.wantPRD || (detail.Design != nil) != tc.wantDesign {
				t.Fatalf("PRD/design 组合异常: PRD=%q design=%+v", detail.Session.PRDContent, detail.Design)
			}
			if detail.Session.PRDSource == string(PRDSourceNone) && (detail.Session.PRDRef != nil || detail.Session.PRDContent != "") {
				t.Fatalf("source=none 不应读取 ref/content: %+v", detail.Session)
			}
			if detail.Session.ModelID == nil || *detail.Session.ModelID != 9 || detail.Session.ProviderType != "openai-chat" || detail.Session.Model != "gpt-vision" {
				t.Fatalf("未记录所选 registry 模型: %+v", detail.Session)
			}
			if f.fetcher.Calls() != tc.wantMCPCalls {
				t.Fatalf("MCP calls=%d, want %d", f.fetcher.Calls(), tc.wantMCPCalls)
			}
			if tc.wantDesign {
				if detail.Design.DesignRef != testGenerationDesignURL || detail.Design.FileKey != "abc" || detail.Design.NodeID != "1:2" || len(detail.Design.Screenshot) == 0 {
					t.Fatalf("设计快照字段异常: %+v", detail.Design)
				}
				if f.provider.ImageCalls() != 1 {
					t.Fatalf("截图未随计划请求发送: image calls=%d", f.provider.ImageCalls())
				}
			} else if f.provider.ImageCalls() != 0 {
				t.Fatal("PRD-only 不应发送截图")
			}
		})
	}
}

func TestCreateGenerationDesignOnlyReusesSnapshot(t *testing.T) {
	f := newGenerationWithDesignFakes(t)
	detail, err := f.service.CreateGeneration(context.Background(), f.identity, f.project.ID, GenerationInput{
		Source: PRDSourceNone, DesignRef: testGenerationDesignURL, ModelID: 9,
	})
	if err != nil {
		t.Fatal(err)
	}
	if detail.Session.PRDContent != "" || detail.Design == nil {
		t.Fatalf("detail=%+v", detail)
	}
	f.adoptFirstPlan(t, detail)
	if _, err := f.service.GenerateCases(context.Background(), f.identity, detail.Session.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Regenerate(context.Background(), f.identity, detail.Session.ID, RegenerateTargetPlan); err != nil {
		t.Fatal(err)
	}
	if f.fetcher.Calls() != 1 {
		t.Fatalf("MCP calls=%d, want 1", f.fetcher.Calls())
	}
	if f.provider.ImageCalls() != 3 {
		t.Fatalf("plan/cases/regenerate 均应使用快照截图, image calls=%d", f.provider.ImageCalls())
	}
	for i, call := range f.provider.Calls() {
		if !strings.Contains(call[1].Content, "登录界面包含账号输入框") || len(call[1].Images) != 1 {
			t.Fatalf("第 %d 次调用未复用同一设计快照: %+v", i+1, call)
		}
	}
}

func TestCreateGenerationDesignValidation(t *testing.T) {
	t.Run("non vision model", func(t *testing.T) {
		f := newGenerationWithDesignFakes(t)
		_, err := f.service.CreateGeneration(context.Background(), f.identity, f.project.ID, GenerationInput{
			Source: PRDSourceNone, DesignRef: testGenerationDesignURL, ModelID: 10,
		})
		if !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("err=%v, want ErrInvalidArgument", err)
		}
		if f.fetcher.Calls() != 0 || len(f.provider.Calls()) != 0 || f.sessionCount(t) != 0 {
			t.Fatalf("非视觉模型不得调用上游或建会话: MCP=%d AI=%d sessions=%d", f.fetcher.Calls(), len(f.provider.Calls()), f.sessionCount(t))
		}
	})

	t.Run("invalid Figma URL", func(t *testing.T) {
		f := newGenerationWithDesignFakes(t)
		_, err := f.service.CreateGeneration(context.Background(), f.identity, f.project.ID, GenerationInput{
			Source: PRDSourceNone, DesignRef: "https://www.figma.com/file/abc/File", ModelID: 9,
		})
		if !errors.Is(err, figma.ErrInvalidDesign) {
			t.Fatalf("err=%v, want ErrInvalidDesign", err)
		}
		if f.fetcher.Calls() != 0 || f.sessionCount(t) != 0 {
			t.Fatalf("非法 URL 不应调用 MCP 或建会话: MCP=%d sessions=%d", f.fetcher.Calls(), f.sessionCount(t))
		}
	})

	for _, source := range []PRDSource{PRDSourceText, PRDSourceUpload} {
		t.Run(string(source)+" still requires content", func(t *testing.T) {
			f := newGenerationWithDesignFakes(t)
			_, err := f.service.CreateGeneration(context.Background(), f.identity, f.project.ID, GenerationInput{
				Source: source, DesignRef: testGenerationDesignURL, ModelID: 9,
			})
			if !errors.Is(err, ErrInvalidArgument) || f.fetcher.Calls() != 0 || f.sessionCount(t) != 0 {
				t.Fatalf("err=%v MCP=%d sessions=%d", err, f.fetcher.Calls(), f.sessionCount(t))
			}
		})
	}
}

func TestCreateGenerationDesignMCPFailureCreatesNoSession(t *testing.T) {
	f := newGenerationWithDesignFakes(t)
	f.fetcher.err = fmt.Errorf("%w: 网络不可达", figma.ErrMCPUnavailable)
	_, err := f.service.CreateGeneration(context.Background(), f.identity, f.project.ID, GenerationInput{
		Source: PRDSourceNone, DesignRef: testGenerationDesignURL, ModelID: 9,
	})
	if !errors.Is(err, figma.ErrMCPUnavailable) {
		t.Fatalf("err=%v, want ErrMCPUnavailable", err)
	}
	if f.sessionCount(t) != 0 || len(f.provider.Calls()) != 0 {
		t.Fatalf("MCP 失败不得建会话或调用 AI: sessions=%d AI=%d", f.sessionCount(t), len(f.provider.Calls()))
	}
}

func TestCreateGenerationDesignDisabledModelRegeneration(t *testing.T) {
	f := newGenerationWithDesignFakes(t)
	detail, err := f.service.CreateGeneration(context.Background(), f.identity, f.project.ID, GenerationInput{
		Source: PRDSourceNone, DesignRef: testGenerationDesignURL, ModelID: 9,
	})
	if err != nil {
		t.Fatal(err)
	}
	runtime := f.aiHolder.Get()
	model := runtime.Models[9]
	model.Enabled = false
	runtime.Models[9] = model
	runtime.Provider = f.legacy
	runtime.Type = "legacy-default"
	runtime.Model = "fallback-model"
	f.aiHolder.Set(runtime)

	_, err = f.service.Regenerate(context.Background(), f.identity, detail.Session.ID, RegenerateTargetPlan)
	if !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("err=%v, want ErrInvalidArgument", err)
	}
	if len(f.provider.Calls()) != 1 || len(f.legacy.Calls()) != 0 || f.fetcher.Calls() != 1 {
		t.Fatalf("停用模型不得回退默认或重取设计: selected AI=%d default AI=%d MCP=%d", len(f.provider.Calls()), len(f.legacy.Calls()), f.fetcher.Calls())
	}
}

func TestCreateGenerationDesignLegacyModelRegeneration(t *testing.T) {
	f := newGenerationWithDesignFakes(t)
	sess := store.AIGenerationSession{
		ProjectID: f.project.ID, CreatedBy: f.identity.UserID, PRDSource: string(PRDSourceText), PRDContent: "登录业务规则",
		Status: GenStatusFailed, ProviderType: "old", Model: "old-model",
	}
	if err := f.db.Create(&sess).Error; err != nil {
		t.Fatal(err)
	}
	runtime := f.aiHolder.Get()
	runtime.DefaultModelID = 9
	f.aiHolder.Set(runtime)

	got, err := f.service.Regenerate(context.Background(), f.identity, sess.ID, RegenerateTargetPlan)
	if err != nil {
		t.Fatal(err)
	}
	if got.Session.ModelID != nil || got.Session.ProviderType != "openai-chat" || got.Session.Model != "gpt-vision" {
		t.Fatalf("legacy 会话应使用当前默认并记录实际模型: %+v", got.Session)
	}
	if len(f.provider.Calls()) != 1 || len(f.legacy.Calls()) != 0 {
		t.Fatalf("当前默认模型调用异常: selected=%d legacy=%d", len(f.provider.Calls()), len(f.legacy.Calls()))
	}
}

func TestCreateGenerationDesignRAGUsesSnapshotText(t *testing.T) {
	f := newGenerationWithDesignFakes(t)
	doc := store.KnowledgeDoc{ProjectID: f.project.ID, Title: "登录按钮规范", ContentMd: "登录按钮点击后必须展示加载状态并防止重复提交。", CreatedBy: f.identity.UserID}
	if err := f.db.Create(&doc).Error; err != nil {
		t.Fatal(err)
	}
	detail, err := f.service.CreateGeneration(context.Background(), f.identity, f.project.ID, GenerationInput{
		Source: PRDSourceNone, DesignRef: testGenerationDesignURL, ModelID: 9,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.adoptFirstPlan(t, detail)
	if _, err := f.service.GenerateCases(context.Background(), f.identity, detail.Session.ID); err != nil {
		t.Fatal(err)
	}
	calls := f.provider.Calls()
	if len(calls) != 2 || !strings.Contains(calls[1][1].Content, "登录按钮规范") {
		t.Fatalf("design-only RAG 未使用设计文本: %+v", calls)
	}
}

func TestCreateGenerationDesignRAGLongPRDFairKeywords(t *testing.T) {
	f := newGenerationWithDesignFakes(t)
	longPRD := strings.Repeat("账号安全策略需要覆盖密码错误锁定和会话过期处理。", 20)
	if len([]rune(longPRD)) <= ragKeywordScanRunes {
		t.Fatalf("PRD 长度应超过关键词扫描窗口: %d", len([]rune(longPRD)))
	}
	// 文档只命中设计文本中的「琉璃按钮」，长 PRD 不含该词，且会把拼接文本的扫描窗口占满。
	f.fetcher.snapshot.Content = "琉璃按钮位于紫黛交互面板，点击后呈现青瓷加载状态。"
	doc := store.KnowledgeDoc{
		ProjectID: f.project.ID, Title: "琉璃按钮规范",
		ContentMd: "琉璃按钮点击后必须展示青瓷加载状态并防止重复提交。", CreatedBy: f.identity.UserID,
	}
	if err := f.db.Create(&doc).Error; err != nil {
		t.Fatal(err)
	}
	detail, err := f.service.CreateGeneration(context.Background(), f.identity, f.project.ID, GenerationInput{
		Source: PRDSourceText, Content: longPRD, DesignRef: testGenerationDesignURL, ModelID: 9,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.adoptFirstPlan(t, detail)
	if _, err := f.service.GenerateCases(context.Background(), f.identity, detail.Session.ID); err != nil {
		t.Fatal(err)
	}
	calls := f.provider.Calls()
	if len(calls) != 2 {
		t.Fatalf("Provider 调用次数 = %d, 期望 2", len(calls))
	}
	userPrompt := calls[1][1].Content
	if !strings.Contains(userPrompt, "## 项目知识库参考") || !strings.Contains(userPrompt, "琉璃按钮规范") {
		t.Fatalf("长 PRD 不应挤掉设计关键词对应的知识注入:\n%s", userPrompt)
	}
}

func TestGenerationDesignQueryCounts(t *testing.T) {
	callbackID := 0
	countQueries := func(t *testing.T, f *generationDesignFixture, operation func()) int {
		t.Helper()
		count := 0
		callbackID++
		name := fmt.Sprintf("test:count_design_queries:%s:%d", strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()), callbackID)
		if err := f.db.Callback().Query().After("gorm:query").Register(name, func(tx *gorm.DB) {
			if tx.Statement.Table == "ai_generation_designs" {
				count++
			}
		}); err != nil {
			t.Fatalf("注册查询计数器失败: %v", err)
		}
		operation()
		return count
	}
	createDesignSession := func(t *testing.T, f *generationDesignFixture) *GenerationDetail {
		t.Helper()
		detail, err := f.service.CreateGeneration(context.Background(), f.identity, f.project.ID, GenerationInput{
			Source: PRDSourceNone, DesignRef: testGenerationDesignURL, ModelID: 9,
		})
		if err != nil {
			t.Fatal(err)
		}
		return detail
	}

	t.Run("create reuses fetched snapshot", func(t *testing.T) {
		f := newGenerationWithDesignFakes(t)
		var detail *GenerationDetail
		var err error
		queries := countQueries(t, f, func() {
			detail, err = f.service.CreateGeneration(context.Background(), f.identity, f.project.ID, GenerationInput{
				Source: PRDSourceNone, DesignRef: testGenerationDesignURL, ModelID: 9,
			})
		})
		if err != nil {
			t.Fatal(err)
		}
		if detail.Design == nil {
			t.Fatal("创建详情应包含设计快照")
		}
		if queries != 0 {
			t.Errorf("CreateGeneration design 查询次数 = %d, 期望 0", queries)
		}
	})

	t.Run("generate cases", func(t *testing.T) {
		f := newGenerationWithDesignFakes(t)
		detail := createDesignSession(t, f)
		f.adoptFirstPlan(t, detail)
		var err error
		queries := countQueries(t, f, func() {
			_, err = f.service.GenerateCases(context.Background(), f.identity, detail.Session.ID)
		})
		if err != nil {
			t.Fatal(err)
		}
		if queries != 1 {
			t.Errorf("GenerateCases design 查询次数 = %d, 期望 1", queries)
		}
	})

	t.Run("regenerate plan", func(t *testing.T) {
		f := newGenerationWithDesignFakes(t)
		detail := createDesignSession(t, f)
		var err error
		queries := countQueries(t, f, func() {
			_, err = f.service.Regenerate(context.Background(), f.identity, detail.Session.ID, RegenerateTargetPlan)
		})
		if err != nil {
			t.Fatal(err)
		}
		if queries != 1 {
			t.Errorf("Regenerate plan design 查询次数 = %d, 期望 1", queries)
		}
	})

	t.Run("regenerate cases", func(t *testing.T) {
		f := newGenerationWithDesignFakes(t)
		detail := createDesignSession(t, f)
		f.adoptFirstPlan(t, detail)
		if _, err := f.service.GenerateCases(context.Background(), f.identity, detail.Session.ID); err != nil {
			t.Fatal(err)
		}
		var err error
		queries := countQueries(t, f, func() {
			_, err = f.service.Regenerate(context.Background(), f.identity, detail.Session.ID, RegenerateTargetCases)
		})
		if err != nil {
			t.Fatal(err)
		}
		if queries != 1 {
			t.Errorf("Regenerate cases design 查询次数 = %d, 期望 1", queries)
		}
	})

	t.Run("get loads once and list does not load", func(t *testing.T) {
		f := newGenerationWithDesignFakes(t)
		detail := createDesignSession(t, f)
		var err error
		queries := countQueries(t, f, func() {
			_, err = f.service.GetGeneration(f.identity, detail.Session.ID)
		})
		if err != nil {
			t.Fatal(err)
		}
		if queries != 1 {
			t.Errorf("GetGeneration design 查询次数 = %d, 期望 1", queries)
		}
		queries = countQueries(t, f, func() {
			_, err = f.service.ListGenerations(f.identity, f.project.ID)
		})
		if err != nil {
			t.Fatal(err)
		}
		if queries != 0 {
			t.Errorf("ListGenerations design 查询次数 = %d, 期望 0", queries)
		}
	})
}

func TestCreateGenerationDesignDeleteCascade(t *testing.T) {
	f := newGenerationWithDesignFakes(t)
	detail, err := f.service.CreateGeneration(context.Background(), f.identity, f.project.ID, GenerationInput{
		Source: PRDSourceNone, DesignRef: testGenerationDesignURL, ModelID: 9,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.service.DeleteGeneration(f.identity, detail.Session.ID); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := f.db.Model(&store.AIGenerationDesign{}).Where("session_id = ?", detail.Session.ID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("删除会话后设计快照仍存在: %d", count)
	}
}
