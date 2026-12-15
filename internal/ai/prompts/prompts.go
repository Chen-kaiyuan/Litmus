// Package prompts 集中管理 AI 生成的 Prompt 模板（M2-3）：
// 计划生成、用例生成、缺陷分析与代码审查各一对 system/user 模板，参数化注入（text/template），
// 禁止在业务代码里散落拼接 prompt 字符串。
//
// 模板文件说明：
//   - *_system.txt：system 消息全文（纯文本，无变量）
//   - *_user.tmpl：user 消息模板（text/template 渲染）
package prompts

import (
	"embed"
	"fmt"
	"strings"
	"text/template"

	"github.com/Chen-kaiyuan/Litmus/internal/ai"
)

//go:embed plan_system.txt plan_user.tmpl cases_system.txt cases_user.tmpl defect_system.txt defect_user.tmpl code_review_system.txt code_review_chunk_user.tmpl code_review_reduce_user.tmpl
var files embed.FS

// PlanItemPrompt 用例生成 prompt 中的已采纳计划行（含该行归属模块的已有用例样本）。
// Seq 为供模型引用的计划行编号（1..n），AI 输出的 plan_item_id 即该编号，
// 服务层负责把编号映射回真实计划行 ID——雪花 ID 无法预知，编号对模型与测试都可控。
type PlanItemPrompt struct {
	Seq         int
	ModuleName  string
	Scope       string
	Priority    string
	Notes       string
	SamplesJSON string // 该行归属模块的已有用例样本（≤3 条的 JSON 数组文本；无样本为空串）
}

// DesignPrompt Figma 设计快照的文本与截图；截图随同一 user 消息发送。
type DesignPrompt struct {
	Text  string
	Image ai.Image
}

// planPromptData plan_user.tmpl 的渲染参数。
type planPromptData struct {
	PRD    string
	Design *DesignPrompt
}

// casePromptData cases_user.tmpl 的渲染参数。
type casePromptData struct {
	PRD        string
	Design     *DesignPrompt
	PlanItems  []PlanItemPrompt
	HasSamples bool
	// Knowledge RAG 注入的知识库上下文段（service 层按 PRD 关键词检索组装的
	//「标题：snippet」行集；空串=检索无命中，模板跳过整段渲染）
	Knowledge string
}

// DefectPromptStep 缺陷分析 prompt 中的关联用例步骤（与 store.CaseStep 同构——独立定义以保持
// prompts 包依赖最小，由 service 层完成映射）。
type DefectPromptStep struct {
	No       int
	Step     string
	Expected string
}

// DefectPromptCase 缺陷分析 prompt 中的关联用例（M4-1 的 case_links：discovered=发现自该用例 /
// regression=衍生回归用例；内容取用例当前内容——M5 知识库检索落地前的最简上下文）。
type DefectPromptCase struct {
	LinkType     string
	CaseNo       string
	Title        string
	Precondition string
	Priority     string
	Steps        []DefectPromptStep
}

// DefectPrompt defect_user.tmpl 的渲染参数（缺陷全文 + 关联用例）。ImpactEnds 为预拼接文本
//（顿号连接），模板内做空值兜底显示。
type DefectPrompt struct {
	Title       string
	Description string
	Severity    string
	Priority    string
	Status      string
	ImpactEnds  string
	Cases       []DefectPromptCase
}

// DimensionPrompt 代码审查 prompt 中的维度快照（与 store.DimensionSnapshot 同构——独立定义
// 以保持 prompts 包依赖最小，由 service 层完成映射）。
type DimensionPrompt struct {
	Key   string
	Label string
	Value string
}

// CodeReviewChunkPrompt code_review_chunk_user.tmpl 的渲染参数（MR 元信息 + 维度 +
// 单块文件清单与 patch 全文）。分块全量审查（M7）：diff 按文件聚合为多块独立送审，
// Index/Total 标注块序（单块时 Total=1，模板省略分块说明段）；Truncated 表示本块存在
// 被单文件安全上限截断的 patch。
type CodeReviewChunkPrompt struct {
	Title        string
	Author       string
	SourceBranch string
	TargetBranch string
	State        string
	WebURL       string
	Dimensions   []DimensionPrompt
	Index        int      // 当前块序号（1..Total）
	Total        int      // 总块数
	Files        []string // 本块包含的文件路径
	Diff         string   // 本块 patch 全文（按 \n 顺序拼接）
	Truncated    bool
}

// CodeReviewReducePrompt code_review_reduce_user.tmpl 的渲染参数（归并各块 summary 为
// 整体结论；findings 已在块级合并，无需二次归并）。
type CodeReviewReducePrompt struct {
	Title        string
	SourceBranch string
	TargetBranch string
	Chunks       int
	Summaries    []string // 各块 summary（顺序同块序）
}

// 渲染缓存（进程启动时解析一次）。
var (
	planUserTmpl         = template.Must(template.ParseFS(files, "plan_user.tmpl"))
	casesUserTmpl        = template.Must(template.ParseFS(files, "cases_user.tmpl"))
	defectUserTmpl       = template.Must(template.ParseFS(files, "defect_user.tmpl"))
	codeReviewChunkTmpl  = template.Must(template.ParseFS(files, "code_review_chunk_user.tmpl"))
	codeReviewReduceTmpl = template.Must(template.ParseFS(files, "code_review_reduce_user.tmpl"))
)

// PlanMessages 构造计划生成的对话消息（system 角色设定 + user 任务、可选 PRD 与设计快照）。
func PlanMessages(prd string, design *DesignPrompt) ([]ai.Message, error) {
	sys, err := files.ReadFile("plan_system.txt")
	if err != nil {
		return nil, fmt.Errorf("读取计划 system 模板: %w", err)
	}
	var user strings.Builder
	if err := planUserTmpl.Execute(&user, planPromptData{PRD: prd, Design: design}); err != nil {
		return nil, fmt.Errorf("渲染计划 user 模板: %w", err)
	}
	return []ai.Message{
		{Role: "system", Content: string(sys)},
		{Role: "user", Content: user.String(), Images: designImages(design)},
	}, nil
}

// CaseMessages 构造用例生成的对话消息（system 角色设定 + user：可选 PRD/设计快照、知识库 RAG
// 上下文（M5-1，命中时渲染「## 项目知识库参考」段）、已采纳计划行、每行归属模块的
// 已有用例样本做风格对齐——即 M2 的"最小 RAG"）。knowledge 为空串时模板跳过知识库段。
func CaseMessages(prd string, design *DesignPrompt, items []PlanItemPrompt, knowledge string) ([]ai.Message, error) {
	sys, err := files.ReadFile("cases_system.txt")
	if err != nil {
		return nil, fmt.Errorf("读取用例 system 模板: %w", err)
	}
	data := casePromptData{PRD: prd, Design: design, PlanItems: items, Knowledge: knowledge}
	for _, it := range items {
		if it.SamplesJSON != "" {
			data.HasSamples = true
			break
		}
	}
	var user strings.Builder
	if err := casesUserTmpl.Execute(&user, data); err != nil {
		return nil, fmt.Errorf("渲染用例 user 模板: %w", err)
	}
	return []ai.Message{
		{Role: "system", Content: string(sys)},
		{Role: "user", Content: user.String(), Images: designImages(design)},
	}, nil
}

func designImages(design *DesignPrompt) []ai.Image {
	if design == nil {
		return nil
	}
	return []ai.Image{design.Image}
}

// DefectMessages 构造缺陷分析的对话消息（system 角色设定 + user：缺陷全文与关联用例当前内容）。
// 输出为 MD 直文（不做 JSON 解析，仅剥围栏容忍——见 ai.StripCodeFences）。
func DefectMessages(p DefectPrompt) ([]ai.Message, error) {
	sys, err := files.ReadFile("defect_system.txt")
	if err != nil {
		return nil, fmt.Errorf("读取缺陷分析 system 模板: %w", err)
	}
	var user strings.Builder
	if err := defectUserTmpl.Execute(&user, p); err != nil {
		return nil, fmt.Errorf("渲染缺陷分析 user 模板: %w", err)
	}
	return []ai.Message{
		{Role: "system", Content: string(sys)},
		{Role: "user", Content: user.String()},
	}, nil
}

// CodeReviewChunkMessages 构造单块代码审查的对话消息（system 角色设定 + user：MR 元
// 信息、维度、本块文件清单与 patch 全文）。输出为严格 JSON 对象
// {"summary":string,"findings":[...]}，宽松解析由 service 层完成（剥围栏 + 截取大括号段，
// 见 service/codeanalysis.go）。
func CodeReviewChunkMessages(p CodeReviewChunkPrompt) ([]ai.Message, error) {
	sys, err := files.ReadFile("code_review_system.txt")
	if err != nil {
		return nil, fmt.Errorf("读取代码审查 system 模板: %w", err)
	}
	var user strings.Builder
	if err := codeReviewChunkTmpl.Execute(&user, p); err != nil {
		return nil, fmt.Errorf("渲染代码审查块 user 模板: %w", err)
	}
	return []ai.Message{
		{Role: "system", Content: string(sys)},
		{Role: "user", Content: user.String()},
	}, nil
}

// CodeReviewReduceMessages 构造块摘要归并的对话消息（system 角色复用代码审查设定 +
// user：各块 summary 清单）。输出为严格 JSON 对象 {"summary":string}，解析同上。
func CodeReviewReduceMessages(p CodeReviewReducePrompt) ([]ai.Message, error) {
	sys, err := files.ReadFile("code_review_system.txt")
	if err != nil {
		return nil, fmt.Errorf("读取代码审查 system 模板: %w", err)
	}
	var user strings.Builder
	if err := codeReviewReduceTmpl.Execute(&user, p); err != nil {
		return nil, fmt.Errorf("渲染代码审查归并 user 模板: %w", err)
	}
	return []ai.Message{
		{Role: "system", Content: string(sys)},
		{Role: "user", Content: user.String()},
	}, nil
}
