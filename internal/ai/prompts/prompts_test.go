package prompts

import (
	"strings"
	"testing"

	"github.com/Chen-kaiyuan/Litmus/internal/ai"
)

// TestPlanMessages 计划 prompt：system 角色设定 + user 含 PRD 全文与输出要求。
func TestPlanMessages(t *testing.T) {
	msgs, err := PlanMessages("登录模块 PRD 全文内容", nil)
	if err != nil {
		t.Fatalf("渲染计划 prompt 失败: %v", err)
	}
	if len(msgs) != 2 || msgs[0].Role != "system" || msgs[1].Role != "user" {
		t.Fatalf("消息结构异常: %+v", msgs)
	}
	if !strings.Contains(msgs[0].Content, "测试架构师") {
		t.Fatalf("system 消息缺少角色设定: %q", msgs[0].Content)
	}
	for _, want := range []string{"登录模块 PRD 全文内容", "module_name", "priority", "P0 / P1 / P2 / P3", "纯 JSON 数组"} {
		if !strings.Contains(msgs[1].Content, want) {
			t.Fatalf("user 消息缺少 %q:\n%s", want, msgs[1].Content)
		}
	}
}

// TestCaseMessages 用例 prompt：PRD 全文 + 计划行（编号/module_name）+ 模块样本用例；
// 无样本时输出通用规范提示。
func TestCaseMessages(t *testing.T) {
	items := []PlanItemPrompt{
		{Seq: 1, ModuleName: "登录", Scope: "登录范围", Priority: "P0", Notes: "备注一",
			SamplesJSON: `[{"title":"样本用例A"}]`},
		{Seq: 2, ModuleName: "支付", Scope: "支付范围", Priority: "P1", Notes: ""},
	}
	msgs, err := CaseMessages("PRD 全文", nil, items, "")
	if err != nil {
		t.Fatalf("渲染用例 prompt 失败: %v", err)
	}
	user := msgs[1].Content
	for _, want := range []string{
		"PRD 全文", "编号 1", "登录", "登录范围", "备注一", "编号 2", "支付范围",
		"样本用例A", "plan_item_id", "precondition", "expected",
	} {
		if !strings.Contains(user, want) {
			t.Fatalf("user 消息缺少 %q:\n%s", want, user)
		}
	}

	// 无任何样本：出现通用规范提示，且不渲染样本段
	msgs, err = CaseMessages("PRD 全文", nil, []PlanItemPrompt{{Seq: 1, ModuleName: "登录", Scope: "s", Priority: "P0", Notes: ""}}, "")
	if err != nil {
		t.Fatalf("渲染无样本 prompt 失败: %v", err)
	}
	if !strings.Contains(msgs[1].Content, "项目暂无既有用例") {
		t.Fatalf("无样本时应输出通用规范提示:\n%s", msgs[1].Content)
	}
	if strings.Contains(msgs[1].Content, "的样本：") {
		t.Fatalf("无样本时不应渲染样本段:\n%s", msgs[1].Content)
	}

	// RAG 注入段（M5-1）：knowledge 非空 → 渲染「项目知识库参考」段与内容；空 → 整段跳过
	msgs, err = CaseMessages("PRD 全文", nil, items, "- 登录模块设计：…用户登录功能说明…")
	if err != nil {
		t.Fatalf("渲染知识库注入 prompt 失败: %v", err)
	}
	if !strings.Contains(msgs[1].Content, "## 项目知识库参考") || !strings.Contains(msgs[1].Content, "登录模块设计") {
		t.Fatalf("knowledge 非空时应渲染知识库参考段:\n%s", msgs[1].Content)
	}
	msgs, err = CaseMessages("PRD 全文", nil, items, "")
	if err != nil {
		t.Fatalf("渲染空知识库 prompt 失败: %v", err)
	}
	if strings.Contains(msgs[1].Content, "项目知识库参考") {
		t.Fatalf("knowledge 为空时不应渲染知识库参考段:\n%s", msgs[1].Content)
	}
}

func TestPlanMessagesDesignSections(t *testing.T) {
	design := &DesignPrompt{Text: "登录页包含账号输入框与主要按钮", Image: ai.Image{MIMEType: "image/png", Data: []byte{1, 2, 3}}}

	msgs, err := PlanMessages("", design)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(msgs[1].Content, "## PRD 全文") {
		t.Fatalf("design-only 不应渲染空 PRD 占位:\n%s", msgs[1].Content)
	}
	if !strings.Contains(msgs[1].Content, "## Figma 设计快照") || !strings.Contains(msgs[1].Content, design.Text) {
		t.Fatalf("design-only 缺少设计文本:\n%s", msgs[1].Content)
	}
	if len(msgs[1].Images) != 1 || msgs[1].Images[0].MIMEType != "image/png" || string(msgs[1].Images[0].Data) != string(design.Image.Data) {
		t.Fatalf("截图应与设计文本位于同一 user message: %+v", msgs[1])
	}

	msgs, err = PlanMessages("连续输错三次锁定", design)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"## PRD 全文", "连续输错三次锁定", "## Figma 设计快照", design.Text, "PRD 描述业务规则", "UI 与交互", "互不覆盖"} {
		if !strings.Contains(msgs[1].Content, want) {
			t.Fatalf("PRD+design prompt 缺少 %q:\n%s", want, msgs[1].Content)
		}
	}

	msgs, err = PlanMessages("仅 PRD", nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(msgs[1].Content, "## Figma 设计快照") || len(msgs[1].Images) != 0 {
		t.Fatalf("PRD-only 不应渲染设计段或图片: %+v", msgs[1])
	}
}

func TestCaseMessagesDesignSections(t *testing.T) {
	items := []PlanItemPrompt{{Seq: 1, ModuleName: "登录", Scope: "登录交互", Priority: "P0"}}
	design := &DesignPrompt{Text: "点击登录后按钮进入加载状态", Image: ai.Image{MIMEType: "image/webp", Data: []byte{4, 5}}}

	msgs, err := CaseMessages("", design, items, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(msgs[1].Content, "## PRD 全文") {
		t.Fatalf("design-only 用例 prompt 不应含空 PRD 段:\n%s", msgs[1].Content)
	}
	if !strings.Contains(msgs[1].Content, "## Figma 设计快照") || !strings.Contains(msgs[1].Content, design.Text) || len(msgs[1].Images) != 1 {
		t.Fatalf("design-only 用例 prompt 缺少文本或截图: %+v", msgs[1])
	}

	msgs, err = CaseMessages("账号锁定规则", design, items, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"账号锁定规则", design.Text, "PRD 描述业务规则", "UI 与交互", "互不覆盖"} {
		if !strings.Contains(msgs[1].Content, want) {
			t.Fatalf("PRD+design 用例 prompt 缺少 %q:\n%s", want, msgs[1].Content)
		}
	}
}

// TestDefectMessages 缺陷分析 prompt：system 角色设定 + user 含缺陷全文、关联用例当前内容
// 与固定四段输出要求；无关联用例时输出占位提示。
func TestDefectMessages(t *testing.T) {
	p := DefectPrompt{
		Title: "登录页验证码不刷新", Description: "复现：连续输错密码后验证码不刷新",
		Severity: "S1", Priority: "P1", Status: "open", ImpactEnds: "Android、Web",
		Cases: []DefectPromptCase{{
			LinkType: "discovered", CaseNo: "P01-TC-001", Title: "连续输错密码账号锁定",
			Precondition: "已注册账号", Priority: "P1",
			Steps: []DefectPromptStep{{No: 1, Step: "连续三次输入错误密码", Expected: "账号锁定 15 分钟"}},
		}},
	}
	msgs, err := DefectMessages(p)
	if err != nil {
		t.Fatalf("渲染缺陷分析 prompt 失败: %v", err)
	}
	if len(msgs) != 2 || msgs[0].Role != "system" || msgs[1].Role != "user" {
		t.Fatalf("消息结构异常: %+v", msgs)
	}
	if !strings.Contains(msgs[0].Content, "测试架构师") {
		t.Fatalf("system 消息缺少角色设定: %q", msgs[0].Content)
	}
	for _, want := range []string{
		"登录页验证码不刷新", "复现：连续输错密码后验证码不刷新", "S1", "P1", "open", "Android、Web",
		"discovered", "P01-TC-001", "连续输错密码账号锁定", "已注册账号",
		"连续三次输入错误密码", "账号锁定 15 分钟",
		"## 根因假设", "## 复现步骤补全", "## 影响面", "## 回归建议",
	} {
		if !strings.Contains(msgs[1].Content, want) {
			t.Fatalf("user 消息缺少 %q:\n%s", want, msgs[1].Content)
		}
	}

	// 无关联用例：占位提示；影响端为空：未填写
	msgs, err = DefectMessages(DefectPrompt{
		Title: "空关联缺陷", Description: "描述", Severity: "S2", Priority: "P2", Status: "confirmed",
	})
	if err != nil {
		t.Fatalf("渲染无关联用例 prompt 失败: %v", err)
	}
	if !strings.Contains(msgs[1].Content, "该缺陷暂无关联用例") {
		t.Fatalf("无关联用例时应输出占位提示:\n%s", msgs[1].Content)
	}
	if !strings.Contains(msgs[1].Content, "未填写") {
		t.Fatalf("影响端为空时应显示未填写:\n%s", msgs[1].Content)
	}
}

// TestCodeReviewChunkMessages 分块代码审查 prompt：多块时渲染分块说明段、文件清单与
// 截断提示；单块（Total=1）退化为无分块语义（兼容原单次全量审查形态）。
func TestCodeReviewChunkMessages(t *testing.T) {
	msgs, err := CodeReviewChunkMessages(CodeReviewChunkPrompt{
		Title: "大重构 MR", Author: "karl",
		SourceBranch: "feat/login", TargetBranch: "main", State: "opened",
		WebURL:      "https://gitlab.example.com/karl/litmus/-/merge_requests/7",
		Dimensions:  []DimensionPrompt{{Key: "security", Label: "安全", Value: "严格"}},
		Index:       2, Total: 3,
		Files:     []string{"internal/service/login.go", "internal/store/user.go"},
		Diff:      "+重构后的登录逻辑\n",
		Truncated: true,
	})
	if err != nil {
		t.Fatalf("渲染分块审查 prompt 失败: %v", err)
	}
	if len(msgs) != 2 || msgs[0].Role != "system" || msgs[1].Role != "user" {
		t.Fatalf("消息结构异常: %+v", msgs)
	}
	if !strings.Contains(msgs[0].Content, "资深代码审查工程师") {
		t.Fatalf("system 消息缺少角色设定: %q", msgs[0].Content)
	}
	for _, want := range []string{
		"大重构 MR", "karl", "源分支：feat/login → 目标分支：main", "opened",
		"https://gitlab.example.com/karl/litmus/-/merge_requests/7",
		"安全：严格", "diff 按文件分块全量审查：本次共 3 块，本块为第 2 块",
		"internal/service/login.go", "internal/store/user.go",
		"500KB", "+重构后的登录逻辑",
	} {
		if !strings.Contains(msgs[1].Content, want) {
			t.Fatalf("user 消息缺少 %q:\n%s", want, msgs[1].Content)
		}
	}

	// 单块（Total=1，未截断）：省略分块说明与截断提示段
	msgs, err = CodeReviewChunkMessages(CodeReviewChunkPrompt{
		Title: "小改动", SourceBranch: "feat/small", TargetBranch: "main",
		Index: 1, Total: 1, Files: []string{"README.md"}, Diff: "+新内容",
	})
	if err != nil {
		t.Fatalf("渲染单块审查 prompt 失败: %v", err)
	}
	user := msgs[1].Content
	if strings.Contains(user, "分块全量审查") || strings.Contains(user, "500KB") {
		t.Fatalf("单块 prompt 不应渲染分块/截断段:\n%s", user)
	}
	if !strings.Contains(user, "README.md") || !strings.Contains(user, "+新内容") {
		t.Fatalf("单块 prompt 应含文件清单与 diff:\n%s", user)
	}
}

// TestCodeReviewReduceMessages 归并 prompt：各块 summary 清单 + 整体评估输出要求。
func TestCodeReviewReduceMessages(t *testing.T) {
	msgs, err := CodeReviewReduceMessages(CodeReviewReducePrompt{
		Title: "大重构 MR", SourceBranch: "feat/login", TargetBranch: "main", Chunks: 2,
		Summaries: []string{"块一：登录逻辑重构无阻塞问题", "块二：用户存储层存在边界风险"},
	})
	if err != nil {
		t.Fatalf("渲染归并 prompt 失败: %v", err)
	}
	if len(msgs) != 2 || msgs[0].Role != "system" || msgs[1].Role != "user" {
		t.Fatalf("消息结构异常: %+v", msgs)
	}
	for _, want := range []string{
		"大重构 MR", "源分支：feat/login → 目标分支：main", "共 2 块",
		"块一：登录逻辑重构无阻塞问题", "块二：用户存储层存在边界风险",
		`{"summary"`, "整体评估",
	} {
		if !strings.Contains(msgs[1].Content, want) {
			t.Fatalf("user 消息缺少 %q:\n%s", want, msgs[1].Content)
		}
	}
}
