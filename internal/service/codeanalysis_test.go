package service

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/Chen-kaiyuan/Litmus/internal/ai"
	"github.com/Chen-kaiyuan/Litmus/internal/gitlab"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// newCodeAnalysisService 构造被测服务（私有函数测试不触碰 AI/GitLab 容器，nil Holder
// 安全：aiRuntime/gitlabClient 均有 nil 守卫）。
func newCodeAnalysisService(db *gorm.DB) *CodeAnalysisService {
	return NewCodeAnalysisService(db, nil, nil)
}

// codeAnalysisDB 建库 + 迁移 + 管理员（created_by 外键引用用）+ 一个已绑定
// gitlab_project_id=42 的项目（IID 模式用）。
func codeAnalysisDB(t *testing.T) (*CodeAnalysisService, int64, int64) {
	t.Helper()
	admin, db := newSettingsDB(t)
	if err := db.Create(&store.Project{ID: 3001, Name: "代码分析项目", Code: "CA01", CreatedBy: admin.ID}).Error; err != nil {
		t.Fatalf("建项目失败: %v", err)
	}
	if err := db.Model(&store.Project{}).Where("id = ?", int64(3001)).Update("gitlab_project_id", int64(42)).Error; err != nil {
		t.Fatalf("绑定项目 GitLab 映射失败: %v", err)
	}
	return newCodeAnalysisService(db), 3001, admin.ID
}

// TestResolveMRRefURL MR URL 形态表格驱动（不依赖项目映射，异步按路径定位）。
func TestResolveMRRefURL(t *testing.T) {
	svc, _, _ := codeAnalysisDB(t)
	cases := []struct {
		name     string
		ref      string
		wantPath string
		wantIID  int64
		wantErr  bool // 期望 ErrInvalidArgument
	}{
		{"标准 URL", "https://gitlab.example.com/karl/litmus/-/merge_requests/123", "karl/litmus", 123, false},
		{"嵌套 group 路径", "https://gitlab.example.com/group/sub/deep/proj/-/merge_requests/7", "group/sub/deep/proj", 7, false},
		{"IID 后尾斜杠", "https://gitlab.example.com/karl/litmus/-/merge_requests/123/", "karl/litmus", 123, false},
		{"容忍尾随 /diffs 段", "https://gitlab.example.com/karl/litmus/-/merge_requests/123/diffs", "karl/litmus", 123, false},
		{"容忍 query 串", "https://gitlab.example.com/karl/litmus/-/merge_requests/123?diff_refs=abc", "karl/litmus", 123, false},
		{"http 前缀", "http://gitlab.example.com/karl/litmus/-/merge_requests/9", "karl/litmus", 9, false},
		{"首尾空白被 trim", "  https://gitlab.example.com/karl/litmus/-/merge_requests/5  ", "karl/litmus", 5, false},
		{"非 MR 路径（issues）应报错", "https://gitlab.example.com/karl/litmus/-/issues/123", "", 0, true},
		{"缺 IID 应报错", "https://gitlab.example.com/karl/litmus/-/merge_requests/", "", 0, true},
		{"iid 非数字应报错", "https://gitlab.example.com/karl/litmus/-/merge_requests/abc", "", 0, true},
		{"仅 host 缺项目路径段应报错", "https://gitlab.example.com/-/merge_requests/1", "", 0, true},
		{"空输入应报错", "", "", 0, true},
		{"超 2048 字符应报错", "https://gitlab.example.com/karl/litmus/-/merge_requests/1" + strings.Repeat("x", 2100), "", 0, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path, iid, branch, projectRef, err := svc.resolveMRRef(3001, c.ref)
			if c.wantErr {
				if err == nil || !errors.Is(err, ErrInvalidArgument) {
					t.Fatalf("resolveMRRef(%q) 错误 = %v, 期望 ErrInvalidArgument", c.ref, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveMRRef(%q) 不应报错: %v", c.ref, err)
			}
			if path != c.wantPath || iid != c.wantIID {
				t.Fatalf("resolveMRRef(%q) = (%q, %d), 期望 (%q, %d)", c.ref, path, iid, c.wantPath, c.wantIID)
			}
			if branch != "" {
				t.Fatalf("MR URL 模式 branch 应为空: %q", branch)
			}
			if projectRef != nil {
				t.Fatalf("URL 模式 projectRef 应为 nil（异步按路径解析）: %v", projectRef)
			}
		})
	}
}

// TestResolveMRRefBranch 分支 URL 形态表格驱动（tree/commits 两形态、多级分支名、剥
// query；iid=0 + branch 记录）。文件浏览器形态（/-/tree/<branch>/<path>）按「路径剩余
// 全部」语义整体作为分支名——发起提示已说明粘贴分支页地址。
func TestResolveMRRefBranch(t *testing.T) {
	svc, _, _ := codeAnalysisDB(t)
	cases := []struct {
		name       string
		ref        string
		wantPath   string
		wantBranch string
		wantErr    bool
	}{
		{"tree 形态", "https://gitlab.example.com/karl/litmus/-/tree/main", "karl/litmus", "main", false},
		{"commits 形态", "https://gitlab.example.com/karl/litmus/-/commits/main", "karl/litmus", "main", false},
		{"多级分支名 version/1.2.0", "https://gitlab.example.com/karl/litmus/-/tree/version/1.2.0", "karl/litmus", "version/1.2.0", false},
		{"剥 query 串", "https://gitlab.example.com/karl/litmus/-/tree/version/1.2.0?ref_type=heads", "karl/litmus", "version/1.2.0", false},
		{"commits 形态剥 query", "https://gitlab.example.com/karl/litmus/-/commits/develop?ref_type=heads&page=2", "karl/litmus", "develop", false},
		{"嵌套 group + 多级分支", "https://gitlab.example.com/group/sub/proj/-/tree/release/1.2.0", "group/sub/proj", "release/1.2.0", false},
		{"尾斜杠剥除", "https://gitlab.example.com/karl/litmus/-/tree/main/", "karl/litmus", "main", false},
		{"http 前缀", "http://gitlab.example.com/karl/litmus/-/tree/dev", "karl/litmus", "dev", false},
		{"首尾空白 trim", "  https://gitlab.example.com/karl/litmus/-/tree/main  ", "karl/litmus", "main", false},
		{"文件浏览器形态整体当分支名（已知语义）", "https://gitlab.example.com/karl/litmus/-/tree/main/README.md", "karl/litmus", "main/README.md", false},
		{"分支名空应报错", "https://gitlab.example.com/karl/litmus/-/tree/", "", "", true},
		{"缺项目路径段应报错", "https://gitlab.example.com/-/tree/main", "", "", true},
		{"hash 剥除", "https://gitlab.example.com/karl/litmus/-/tree/main#L1", "karl/litmus", "main", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			path, iid, branch, projectRef, err := svc.resolveMRRef(3001, c.ref)
			if c.wantErr {
				if err == nil || !errors.Is(err, ErrInvalidArgument) {
					t.Fatalf("resolveMRRef(%q) 错误 = %v, 期望 ErrInvalidArgument", c.ref, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("resolveMRRef(%q) 不应报错: %v", c.ref, err)
			}
			if path != c.wantPath || branch != c.wantBranch {
				t.Fatalf("resolveMRRef(%q) = (%q, %q), 期望 (%q, %q)", c.ref, path, branch, c.wantPath, c.wantBranch)
			}
			if iid != 0 {
				t.Fatalf("分支模式 iid 应为 0: %d", iid)
			}
			if projectRef != nil {
				t.Fatalf("分支 URL 模式 projectRef 应为 nil（异步按路径解析）: %v", projectRef)
			}
		})
	}
}

// TestResolveMRRefIID 纯 IID 形态：走项目绑定的 gitlab_project_id 映射。
func TestResolveMRRefIID(t *testing.T) {
	svc, projectID, _ := codeAnalysisDB(t)

	// 纯 IID 且项目已绑定 → 用映射，path 为空
	path, iid, branch, projectRef, err := svc.resolveMRRef(projectID, "51")
	if err != nil {
		t.Fatalf("纯 IID 解析不应报错: %v", err)
	}
	if path != "" || iid != 51 || branch != "" {
		t.Fatalf("纯 IID 解析 = (%q, %d, %q), 期望 (\"\", 51, \"\")", path, iid, branch)
	}
	if projectRef == nil || *projectRef != 42 {
		t.Fatalf("纯 IID 应返回项目映射 42: %v", projectRef)
	}

	// 带空格的纯 IID（trim 后可解析）
	if _, iid, _, _, err := svc.resolveMRRef(projectID, "  51  "); err != nil || iid != 51 {
		t.Fatalf("带空格纯 IID = (%d, %v), 期望 (51, nil)", iid, err)
	}

	// 负数 IID 应报错（正整数校验）
	if _, _, _, _, err := svc.resolveMRRef(projectID, "-5"); err == nil || !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("负数 IID 错误 = %v, 期望 ErrInvalidArgument", err)
	}
	// 0 应报错
	if _, _, _, _, err := svc.resolveMRRef(projectID, "0"); err == nil || !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("IID 0 错误 = %v, 期望 ErrInvalidArgument", err)
	}
	// 超 2048 字符（纯数字形态）应报错
	if _, _, _, _, err := svc.resolveMRRef(projectID, strings.Repeat("9", 2049)); err == nil || !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("超长 IID 错误 = %v, 期望 ErrInvalidArgument", err)
	}
	// 纯 IID 超 2048 报错文案应含长度限制提示
	_, _, _, _, err = svc.resolveMRRef(projectID, strings.Repeat("9", 2049))
	if !strings.Contains(err.Error(), "2048") {
		t.Fatalf("超长报错应含 2048 限制说明: %s", err.Error())
	}

	// 项目未映射 → 400（提示绑定 gitlab_project_id）
	db := svc.db
	db.Model(&store.Project{}).Where("id = ?", projectID).Update("gitlab_project_id", nil)
	if _, _, _, _, err := svc.resolveMRRef(projectID, "51"); err == nil || !errors.Is(err, ErrInvalidArgument) ||
		!strings.Contains(err.Error(), "gitlab_project_id") {
		t.Fatalf("未映射项目错误 = %v, 期望含 gitlab_project_id 提示的 ErrInvalidArgument", err)
	}

	// 项目不存在 → 404
	if _, _, _, _, err := svc.resolveMRRef(99999, "51"); err == nil || !errors.Is(err, ErrNotFound) {
		t.Fatalf("项目不存在错误 = %v, 期望 ErrNotFound", err)
	}
}

// TestParseReviewOutput 宽松解析模型审查输出（表格驱动：围栏剥除 / 前后杂文 / 坏 JSON /
// severity 归一 / 缺省容错）。
func TestParseReviewOutput(t *testing.T) {
	const oneFinding = `{"severity":"P1","file":"a.go","line":42,"category":"正确性","title":"t","description":"d","suggestion":"s"}`
	cases := []struct {
		name        string
		raw         string
		wantSummary string
		wantFinding store.Finding // 单条用例的期望（wantCount=1 时比对）
		wantCount   int
		wantErr     bool
	}{
		{
			name:        "正常 JSON",
			raw:         `{"summary":"整体可控","findings":[` + oneFinding + `]}`,
			wantSummary: "整体可控",
			wantFinding: store.Finding{Severity: "P1", File: "a.go", Line: 42, Category: "正确性", Title: "t", Description: "d", Suggestion: "s"},
			wantCount:   1,
		},
		{
			name:        "```json 围栏包裹",
			raw:         "```json\n" + `{"summary":"围栏输出","findings":[]}` + "\n```",
			wantSummary: "围栏输出",
			wantCount:   0,
		},
		{
			name:        "无语言标记围栏",
			raw:         "```\n" + `{"summary":"裸围栏","findings":[]}` + "\n```",
			wantSummary: "裸围栏",
			wantCount:   0,
		},
		{
			name:        "围栏外前后杂文（截取首个 { 到末个 }）",
			raw:         `好的，以下是审查结果：` + "\n```json\n" + `{"summary":"杂文包裹","findings":[]}` + "\n```\n以上。",
			wantSummary: "杂文包裹",
			wantCount:   0,
		},
		{
			name:    "坏 JSON（无对象）应报错",
			raw:     `这不是一段 JSON 输出`,
			wantErr: true,
		},
		{
			name:    "坏 JSON（对象截断）应报错",
			raw:     `{"summary":"被截断的输出","findings":[`,
			wantErr: true,
		},
		{
			name:    "空输出应报错",
			raw:     ``,
			wantErr: true,
		},
		{
			name:    "纯空围栏应报错",
			raw:     "```\n```",
			wantErr: true,
		},
		{
			name:        "缺 summary 容错（空串）",
			raw:         `{"findings":[` + oneFinding + `]}`,
			wantSummary: "",
			wantFinding: store.Finding{Severity: "P1", File: "a.go", Line: 42, Category: "正确性", Title: "t", Description: "d", Suggestion: "s"},
			wantCount:   1,
		},
		{
			name:        "findings 空数组",
			raw:         `{"summary":"无问题","findings":[]}`,
			wantSummary: "无问题",
			wantCount:   0,
		},
		{
			name:        "findings 字段缺失归空切片",
			raw:         `{"summary":"无字段"}`,
			wantSummary: "无字段",
			wantCount:   0,
		},
		{
			name:        "severity P4 归一 P3",
			raw:         `{"summary":"s","findings":[{"severity":"P4","file":"b.go","title":"t"}]}`,
			wantSummary: "s",
			wantFinding: store.Finding{Severity: "P3", File: "b.go", Title: "t"},
			wantCount:   1,
		},
		{
			name:        "severity 小写 p0 归一 P3",
			raw:         `{"summary":"s","findings":[{"severity":"p0","file":"b.go","title":"t"}]}`,
			wantSummary: "s",
			wantFinding: store.Finding{Severity: "P3", File: "b.go", Title: "t"},
			wantCount:   1,
		},
		{
			name:        "未知 severity 字段（S1）归一 P3",
			raw:         `{"summary":"s","findings":[{"severity":"S1","file":"b.go","title":"t"}]}`,
			wantSummary: "s",
			wantFinding: store.Finding{Severity: "P3", File: "b.go", Title: "t"},
			wantCount:   1,
		},
		{
			name:        "line 缺省为 0",
			raw:         `{"summary":"s","findings":[{"severity":"P2","file":"c.go","title":"t"}]}`,
			wantSummary: "s",
			wantFinding: store.Finding{Severity: "P2", File: "c.go", Title: "t"},
			wantCount:   1,
		},
		{
			name:        "多余字段忽略",
			raw:         `{"summary":"s","findings":[{"severity":"P1","file":"a.go","line":42,"title":"t","extra":123,"ignored":"x"}],"extra2":true}`,
			wantSummary: "s",
			wantFinding: store.Finding{Severity: "P1", File: "a.go", Line: 42, Title: "t"},
			wantCount:   1,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			summary, findings, err := parseReviewOutput(c.raw)
			if c.wantErr {
				if err == nil {
					t.Fatalf("parseReviewOutput(%q) 应报错", c.raw)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseReviewOutput(%q) 不应报错: %v", c.raw, err)
			}
			if summary != c.wantSummary {
				t.Fatalf("summary = %q, 期望 %q", summary, c.wantSummary)
			}
			if len(findings) != c.wantCount {
				t.Fatalf("findings 数 = %d, 期望 %d: %+v", len(findings), c.wantCount, findings)
			}
			if c.wantCount == 1 {
				if findings[0] != c.wantFinding {
					t.Fatalf("finding = %+v, 期望 %+v", findings[0], c.wantFinding)
				}
			}
			if findings == nil {
				t.Fatal("findings 应归一为非 nil 空切片")
			}
		})
	}
}

// TestResolveDimensions 维度选择 → 发起时刻快照（种子字典命中 / 枚举校验 / 重复与上限）。
func TestResolveDimensions(t *testing.T) {
	svc, _, _ := codeAnalysisDB(t)
	if err := EnsureAnalysisDims(svc.db); err != nil {
		t.Fatalf("种子维度失败: %v", err)
	}

	// 空 choices → 空快照（非 nil、长度 0）
	dims, err := svc.resolveDimensions(nil, nil)
	if err != nil || len(dims) != 0 {
		t.Fatalf("空 choices = (%v, %v), 期望空快照", dims, err)
	}

	// 命中字典 + 命中枚举（含 value 空只圈维度）→ 快照固化 label
	dims, err = svc.resolveDimensions(nil, []DimensionChoice{
		{Key: "client", Value: "android"}, {Key: "version", Value: ""},
	})
	if err != nil {
		t.Fatalf("命中字典不应报错: %v", err)
	}
	if len(dims) != 2 {
		t.Fatalf("快照数 = %d, 期望 2: %+v", len(dims), dims)
	}
	if dims[0].Key != "client" || dims[0].Label != "客户端" || dims[0].Value != "android" {
		t.Fatalf("client 快照异常: %+v", dims[0])
	}
	if dims[1].Key != "version" || dims[1].Label != "版本" || dims[1].Value != "" {
		t.Fatalf("version 快照异常: %+v", dims[1])
	}

	// key 未命中字典 → 400
	_, err = svc.resolveDimensions(nil, []DimensionChoice{{Key: "unknown_key", Value: ""}})
	if err == nil || !errors.Is(err, ErrInvalidArgument) || !strings.Contains(err.Error(), "不在字典内") {
		t.Fatalf("key 未命中错误 = %v, 期望含「不在字典内」", err)
	}

	// value 未命中枚举 → 400
	_, err = svc.resolveDimensions(nil, []DimensionChoice{{Key: "client", Value: "windows"}})
	if err == nil || !errors.Is(err, ErrInvalidArgument) || !strings.Contains(err.Error(), "不在枚举内") {
		t.Fatalf("value 未命中错误 = %v, 期望含「不在枚举内」", err)
	}

	// 同 key 重复 → 400
	_, err = svc.resolveDimensions(nil, []DimensionChoice{
		{Key: "client", Value: "android"}, {Key: "client", Value: "iOS"},
	})
	if err == nil || !errors.Is(err, ErrInvalidArgument) || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("重复 key 错误 = %v, 期望含「重复」", err)
	}

	// 超过 16 个上限 → 400
	choices := make([]DimensionChoice, maxAnalysisDimensions+1)
	for i := range choices {
		choices[i] = DimensionChoice{Key: "client"}
	}
	_, err = svc.resolveDimensions(nil, choices)
	if err == nil || !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("超上限错误 = %v, 期望 ErrInvalidArgument", err)
	}
}

// TestFailAnalysisErrorTruncation 失败信息截断：error 超 2048 rune 截断后落库
//（2048 + 省略标记），短文案原样保存，状态置 failed。
func TestFailAnalysisErrorTruncation(t *testing.T) {
	svc, projectID, userID := codeAnalysisDB(t)
	db := svc.db

	long := strings.Repeat("错", 3000)
	analysis := &store.CodeAnalysis{ProjectID: projectID, GitlabMRIID: 51, Status: AnalysisStatusRunning, CreatedBy: userID}
	if err := db.Create(analysis).Error; err != nil {
		t.Fatalf("建分析记录失败: %v", err)
	}
	svc.failAnalysis(analysis.ID, errors.New(long))

	var got store.CodeAnalysis
	if err := db.First(&got, analysis.ID).Error; err != nil {
		t.Fatalf("查询分析记录失败: %v", err)
	}
	if got.Status != AnalysisStatusFailed {
		t.Fatalf("状态 = %s, 期望 failed", got.Status)
	}
	if got.Error == nil {
		t.Fatal("failed 记录应落 error 文案")
	}
	// 截断语义：2048 rune + 「…（截断）」标记，且远短于原文
	wantLen := maxSessionErrorRunes + len([]rune("…（截断）"))
	if n := len([]rune(*got.Error)); n != wantLen {
		t.Fatalf("截断后 error 长度 = %d rune, 期望 %d", n, wantLen)
	}
	if !strings.HasSuffix(*got.Error, "…（截断）") {
		t.Fatalf("截断文案应以省略标记结尾: %q", (*got.Error)[:32]+"...")
	}

	// 短文案不截断原样保存
	short := &store.CodeAnalysis{ProjectID: projectID, GitlabMRIID: 52, Status: AnalysisStatusRunning, CreatedBy: userID}
	db.Create(short)
	svc.failAnalysis(short.ID, errors.New("AI 生成失败: 超时"))
	var got2 store.CodeAnalysis
	db.First(&got2, short.ID)
	if got2.Error == nil || *got2.Error != "AI 生成失败: 超时" {
		t.Fatalf("短 error 应原样保存: %v", got2.Error)
	}
}

// TestSevClassAndRank 严重级 → CSS 类名 / 排序权重（未知级别回退 P3）。
func TestSevClassAndRank(t *testing.T) {
	for sev, want := range map[string]string{
		"P0": "p0", "P1": "p1", "P2": "p2", "P3": "p3",
		"P4": "p3", "": "p3", "X1": "p3", "p0": "p3",
	} {
		if got := sevClass(sev); got != want {
			t.Errorf("sevClass(%q) = %q, 期望 %q", sev, got, want)
		}
	}
	for sev, want := range map[string]int{
		"P0": 0, "P1": 1, "P2": 2, "P3": 3, "P4": 3, "": 3,
	} {
		if got := sevRank(sev); got != want {
			t.Errorf("sevRank(%q) = %d, 期望 %d", sev, got, want)
		}
	}
	// 排序语义：P0 权重必须小于 P1（报告 P0 在前）
	if sevRank("P0") >= sevRank("P1") || sevRank("P2") >= sevRank("P3") {
		t.Error("sevRank 应保证 P0 < P1 < P2 < P3")
	}
}

// TestMrRefOf 报告头定位串拼装：MR 形态已解析仓库带 project 前缀、未解析仅 !IID；
// 分支形态（iid=0）展示「分支分析：{branch}」，不拼 MR URL。
func TestMrRefOf(t *testing.T) {
	pid := int64(42)
	if got := mrRefOf(&store.CodeAnalysis{GitlabProjectID: &pid, GitlabMRIID: 51}); got != "project 42 / !51" {
		t.Fatalf("mrRefOf(带仓库) = %q, 期望 %q", got, "project 42 / !51")
	}
	if got := mrRefOf(&store.CodeAnalysis{GitlabMRIID: 51}); got != "!51" {
		t.Fatalf("mrRefOf(未解析) = %q, 期望 %q", got, "!51")
	}
	if got := mrRefOf(&store.CodeAnalysis{GitlabProjectID: &pid, GitlabMRIID: 0, Branch: "version/1.2.0"}); got != "分支分析：version/1.2.0" {
		t.Fatalf("mrRefOf(分支模式) = %q, 期望 %q", got, "分支分析：version/1.2.0")
	}
}

// TestNonNilDims 维度快照 nil 安全：nil 入参返回非 nil 空切片，非空原样转。
func TestNonNilDims(t *testing.T) {
	if out := nonNilDims(nil); out == nil || len(out) != 0 {
		t.Fatalf("nonNilDims(nil) = %v, 期望非 nil 空切片", out)
	}
	in := store.DimensionList{{Key: "client", Label: "客户端", Value: "android"}}
	out := nonNilDims(in)
	if len(out) != 1 || out[0] != in[0] {
		t.Fatalf("nonNilDims 非空输入应原样转: %+v", out)
	}
}

// TestBuildReportData 报告渲染参数组装：计数统计 / 按文件分组与组内 P0→P3 排序（同级
// 按行号）/ 标题缺省 / findings 空走「未发现问题」分支（ByFile 为空）。
func TestBuildReportData(t *testing.T) {
	pid := int64(42)
	errMsg := "AI 生成失败: 超时"
	a := &store.CodeAnalysis{
		ProjectID: 3001, GitlabProjectID: &pid, GitlabMRIID: 51,
		Dimensions:  store.DimensionList{{Key: "client", Label: "客户端", Value: "android"}},
		Status:      AnalysisStatusDone, Error: &errMsg,
		SummaryMD:   "总结",
		SourceBranch: "feat/login", TargetBranch: "main",
		Findings: store.FindingList{
			{Severity: "P1", File: "a.go", Line: 42, Title: "t1"},
			{Severity: "P0", File: "a.go", Line: 10, Title: "t0"},
			{Severity: "P2", File: "b.go", Line: 5, Title: "t2"},
			{Severity: "P1", File: "a.go", Line: 7, Title: "t1b"}, // 同级按行号排在 42 前
		},
		DiffFiles: 2, DiffLines: 100, Truncated: false,
	}
	data := buildReportData(a)

	if data.Total != 4 || data.Counts["P0"] != 1 || data.Counts["P1"] != 2 || data.Counts["P2"] != 1 || data.Counts["P3"] != 0 {
		t.Fatalf("计数统计异常: total=%d counts=%v", data.Total, data.Counts)
	}
	if data.ErrorMsg != errMsg {
		t.Fatalf("ErrorMsg = %q, 期望 %q", data.ErrorMsg, errMsg)
	}
	if len(data.Dimensions) != 1 || data.Dimensions[0].Key != "client" {
		t.Fatalf("维度快照透传异常: %+v", data.Dimensions)
	}

	// 按文件分组：a.go 在前（首次出现顺序），组内 P0 → P1(行号升序) →
	if len(data.ByFile) != 2 || data.ByFile[0].File != "a.go" || data.ByFile[1].File != "b.go" {
		t.Fatalf("按文件分组异常: %+v", data.ByFile)
	}
	gotOrder := []string{}
	for _, f := range data.ByFile[0].Findings {
		gotOrder = append(gotOrder, f.Severity+":"+strconv.Itoa(f.Line))
	}
	want := []string{"P0:10", "P1:7", "P1:42"}
	if strings.Join(gotOrder, ",") != strings.Join(want, ",") {
		t.Fatalf("a.go 组内排序 = %v, 期望 %v", gotOrder, want)
	}

	// 标题缺省：MRTitle 空 → 「MR !N」；分支与 MRRef 拼装
	empty := &store.CodeAnalysis{GitlabMRIID: 51, SourceBranch: "feat/x", TargetBranch: "main", Findings: store.FindingList{}}
	d2 := buildReportData(empty)
	if d2.Title != "MR !51" {
		t.Fatalf("缺省标题 = %q, 期望 %q", d2.Title, "MR !51")
	}
	if d2.Branch != "feat/x → main" {
		t.Fatalf("分支串 = %q, 期望 %q", d2.Branch, "feat/x → main")
	}
	if d2.MRRef != "!51" {
		t.Fatalf("MRRef = %q, 期望 %q", d2.MRRef, "!51")
	}
	if len(d2.ByFile) != 0 || d2.Total != 0 {
		t.Fatalf("findings 空时应走未发现问题分支: total=%d byFile=%v", d2.Total, d2.ByFile)
	}

	// 分支形态（iid=0）：标题缺省用分支名、MRRef 为「分支分析：{branch}」
	branched := &store.CodeAnalysis{GitlabMRIID: 0, Branch: "version/1.2.0",
		SourceBranch: "version/1.2.0", TargetBranch: "main", Findings: store.FindingList{}}
	d3 := buildReportData(branched)
	if d3.Title != "分支 version/1.2.0" {
		t.Fatalf("分支形态缺省标题 = %q, 期望 %q", d3.Title, "分支 version/1.2.0")
	}
	if d3.MRRef != "分支分析：version/1.2.0" {
		t.Fatalf("分支形态 MRRef = %q, 期望 %q", d3.MRRef, "分支分析：version/1.2.0")
	}
	if d3.Branch != "version/1.2.0 → main" {
		t.Fatalf("分支形态分支串 = %q, 期望 %q", d3.Branch, "version/1.2.0 → main")
	}
}

// —— SSH 数据源通道（代码分析）——
// 独立 fixture：本地 bare 仓库模拟 GitLab（不走既有 codeAnalysisFixture 的 httptest 假
// GitLab——SSH 通道对齐目标部署形态：REST 客户端未配置，仅 SSH 可达）。

// sshReviewJSON Mock 的 SSH 通道审查响应（围栏 JSON，单条 P2 finding）。
const sshReviewJSON = "```json\n" +
	`{"summary":"SSH 通道审查通过","findings":[{"severity":"P2","file":"README.md","line":1,"category":"规范","title":"文档措辞","description":"描述","suggestion":"建议"}]}` +
	"\n```"

// sshGitRun 服务测试内执行 git（固定作者 karl，失败 fatal 附输出）。
func sshGitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=karl", "GIT_AUTHOR_EMAIL=karl@example.com",
		"GIT_COMMITTER_NAME=karl", "GIT_COMMITTER_EMAIL=karl@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s 失败: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

// newSSHBareRepo 构造模拟 GitLab 的本地 bare 仓库（形态同 internal/gitlab/ssh_test.go
// 的 fixture）：main 默认分支一个提交（README 初始内容），feature 在其上改写 README
// 提交（作者 karl、标题固定），预合并提交（parents=[main 头, feature 头]）推到
// refs/merge-requests/1/merge。返回 root（作 SSH BaseURL——本地路径 remote 天然跳过
// 真实 SSH）与 feature 头 8 位短 sha（SourceBranch 期望值）。
func newSSHBareRepo(t *testing.T) (root, sourceShort string) {
	t.Helper()
	root = t.TempDir()
	bare := filepath.Join(root, "karl", "litmus.git")
	if err := os.MkdirAll(filepath.Dir(bare), 0o755); err != nil {
		t.Fatalf("建 bare 父目录失败: %v", err)
	}
	sshGitRun(t, "", "init", "--bare", bare)
	// bare HEAD 指向 main：对齐 GitLab 默认分支语义（ls-remote HEAD 返回 main+sha）
	sshGitRun(t, bare, "symbolic-ref", "HEAD", "refs/heads/main")

	work := t.TempDir()
	sshGitRun(t, work, "init")
	sshGitRun(t, work, "symbolic-ref", "HEAD", "refs/heads/main")
	if err := os.WriteFile(filepath.Join(work, "README.md"), []byte("初始内容\n"), 0o644); err != nil {
		t.Fatalf("写 README 失败: %v", err)
	}
	sshGitRun(t, work, "add", ".")
	sshGitRun(t, work, "commit", "-m", "初始提交")
	sshGitRun(t, work, "checkout", "-b", "feature")
	if err := os.WriteFile(filepath.Join(work, "README.md"), []byte("重构后的内容\n"), 0o644); err != nil {
		t.Fatalf("改写 README 失败: %v", err)
	}
	sshGitRun(t, work, "add", ".")
	sshGitRun(t, work, "commit", "-m", "重构登录服务并修复并发计数")
	sourceFull := strings.TrimSpace(sshGitRun(t, work, "rev-parse", "feature"))

	// 预合并提交：从 main 拉临时分支 merge feature（parents=[main 头, feature 头]），
	// 推到 merge ref；main 分支保持不含预合并提交（对齐真实 GitLab 行为）
	sshGitRun(t, work, "checkout", "-b", "mrpreview", "main")
	sshGitRun(t, work, "merge", "--no-ff", "feature", "-m", "预合并 feature")
	sshGitRun(t, work, "push", bare, "mrpreview:refs/merge-requests/1/merge")
	sshGitRun(t, work, "push", bare, "main")
	return root, sourceFull[:8]
}

// sshAnalysisFixture SSH 通道测试装配：本地 bare 仓库 + Mock AI + SSH 通道配置注入的
// 服务（REST GitLab 客户端为 nil——对齐 HTTPS 不通的目标部署形态）。
func sshAnalysisFixture(t *testing.T, responses []string) (
	svc *CodeAnalysisService, db *gorm.DB, admin *store.User, mock *ai.Mock, sourceShort string) {
	t.Helper()
	root, sourceShort := newSSHBareRepo(t)
	admin, db = newSettingsDB(t)
	if err := db.Create(&store.Project{ID: 3001, Name: "SSH 通道项目", Code: "SS01", CreatedBy: admin.ID}).Error; err != nil {
		t.Fatalf("建项目失败: %v", err)
	}
	mock = ai.NewMock(responses)
	svc = NewCodeAnalysisService(db,
		NewHolder(AIRuntime{Provider: mock, Type: "mock", Model: "mock"}),
		NewHolder[*gitlab.Client](nil))
	svc.SetSSHFetchConfig(gitlab.SSHFetchConfig{BaseURL: root, KeyPath: "/dev/null"})
	return svc, db, admin, mock, sourceShort
}

// waitForAnalysisTerminal 轮询等待分析进入终态（done/failed，最多 5s——本地 bare 与
// Mock 均即时返回，实际亚毫秒级完成）。
func waitForAnalysisTerminal(t *testing.T, db *gorm.DB, analysisID int64) store.CodeAnalysis {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var a store.CodeAnalysis
		if err := db.First(&a, analysisID).Error; err == nil {
			if a.Status == AnalysisStatusDone || a.Status == AnalysisStatusFailed {
				return a
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("分析 %d 未在 5s 内进入终态", analysisID)
	return store.CodeAnalysis{}
}

// TestRunAnalysisSSHChannel SSH 通道全链路（完整 MR URL 发起）：REST 客户端未配置
//（目标部署形态）→ 发起不 400 → SSH 拉取 → done：MR 元信息来自 source 头 commit、
// TargetBranch 经 HEAD 匹配推导、gitlab_project_id 不回填（SSH 无数字 ID）、diff 统计
// 与 findings 正常落库、审查 prompt 含 SSH 拉取的标题与 diff 内容。
func TestRunAnalysisSSHChannel(t *testing.T) {
	svc, db, admin, mock, sourceShort := sshAnalysisFixture(t, []string{sshReviewJSON})
	id := &Identity{UserID: admin.ID, Username: admin.Username, IsAdmin: true}

	// 完整 URL 发起（URL 里的 host 任意——SSH 通道只用项目路径，BaseURL 指向本地 bare）
	analysis, err := svc.CreateAnalysis(id, 3001, CodeAnalysisInput{
		MRRef: "https://gitlab.example.com/karl/litmus/-/merge_requests/1",
	})
	if err != nil {
		t.Fatalf("SSH 通道发起不应报错（REST 未配置但有 SSH 通道）: %v", err)
	}
	done := waitForAnalysisTerminal(t, db, analysis.ID)
	if done.Status != AnalysisStatusDone {
		msg := ""
		if done.Error != nil {
			msg = *done.Error
		}
		t.Fatalf("SSH 通道分析应 done 而非 %s: %s", done.Status, msg)
	}
	if done.GitlabProjectID != nil {
		t.Fatalf("SSH 模式 gitlab_project_id 不应回填: %v", done.GitlabProjectID)
	}
	if done.MRTitle != "重构登录服务并修复并发计数" || done.MRAuthor != "karl" {
		t.Fatalf("MR 元信息应来自 source 头 commit: %+v", done)
	}
	if done.TargetBranch != "main" {
		t.Fatalf("TargetBranch = %q, 期望 main（ls-remote HEAD 匹配推导）", done.TargetBranch)
	}
	if done.SourceBranch != sourceShort {
		t.Fatalf("SourceBranch = %q, 期望 source 头短 sha %q", done.SourceBranch, sourceShort)
	}
	if done.DiffFiles != 1 || done.DiffLines == 0 || done.Truncated {
		t.Fatalf("diff 统计异常: files=%d lines=%d truncated=%v", done.DiffFiles, done.DiffLines, done.Truncated)
	}
	if len(done.Findings) != 1 || done.Findings[0].Severity != "P2" ||
		done.ProviderType != "mock" || done.SummaryMD != "SSH 通道审查通过" {
		t.Fatalf("AI 审查结果异常: %+v", done)
	}

	// prompt 断言：发给 Provider 的消息含 SSH 拉取的 MR 标题与 diff 内容
	calls := mock.Calls()
	if len(calls) != 1 {
		t.Fatalf("Provider 调用次数 = %d, 期望 1", len(calls))
	}
	var prompt strings.Builder
	for _, m := range calls[0] {
		prompt.WriteString(m.Content)
	}
	if !strings.Contains(prompt.String(), "重构登录服务并修复并发计数") ||
		!strings.Contains(prompt.String(), "重构后的内容") {
		t.Fatalf("审查 prompt 应含 MR 标题与 SSH 拉取的 diff 内容:\n%s", prompt.String())
	}
}

// TestRunAnalysisSSHPureIIDRejected SSH 通道 + 纯 IID 输入（项目绑定仅存数字 ID，无
// path 可用）+ REST 客户端未配置：发起允许（通道已配置），异步执行置 failed 并提示改用
// 完整 MR URL；对照组：SSH 未配置时保持原「出向未配置」报错语义。
func TestRunAnalysisSSHPureIIDRejected(t *testing.T) {
	svc, db, admin, _, _ := sshAnalysisFixture(t, []string{sshReviewJSON})
	// 纯 IID 解析依赖项目绑定 gitlab_project_id（SSH 模式下该映射不含 path）
	if err := db.Model(&store.Project{}).Where("id = ?", int64(3001)).
		Update("gitlab_project_id", int64(42)).Error; err != nil {
		t.Fatalf("绑定项目 GitLab 映射失败: %v", err)
	}
	id := &Identity{UserID: admin.ID, Username: admin.Username, IsAdmin: true}

	analysis, err := svc.CreateAnalysis(id, 3001, CodeAnalysisInput{MRRef: "51"})
	if err != nil {
		t.Fatalf("纯 IID 发起应允许（SSH 通道已配置，失败发生在异步阶段）: %v", err)
	}
	done := waitForAnalysisTerminal(t, db, analysis.ID)
	if done.Status != AnalysisStatusFailed {
		t.Fatalf("纯 IID + SSH 模式应 failed 而非 %s", done.Status)
	}
	if done.Error == nil || !strings.Contains(*done.Error, "SSH 通道要求 MR 完整 URL 发起") {
		t.Fatalf("报错应提示改用完整 MR URL 发起: %v", done.Error)
	}

	// 对照：SSH 未配置 + REST 未配置 → 原语义「出向未配置」不被通道选择改坏
	svc.sshCfg = gitlab.SSHFetchConfig{}
	pid := int64(42)
	pending := &store.CodeAnalysis{ProjectID: 3001, GitlabProjectID: &pid, GitlabMRIID: 51,
		Status: AnalysisStatusPending, CreatedBy: admin.ID}
	if err := db.Create(pending).Error; err != nil {
		t.Fatalf("建对照分析记录失败: %v", err)
	}
	svc.runAnalysis(pending.ID, pending.GitlabProjectID, "")
	var got store.CodeAnalysis
	if err := db.First(&got, pending.ID).Error; err != nil {
		t.Fatalf("查询对照记录失败: %v", err)
	}
	if got.Status != AnalysisStatusFailed || got.Error == nil ||
		!strings.Contains(*got.Error, "GitLab 出向未配置") {
		t.Fatalf("无 SSH 无 REST 应保持原「出向未配置」语义: status=%s error=%v", got.Status, got.Error)
	}
}

// —— 分支输入形态（M7 扩展）：SSH 通道 + HTTPS 通道全链路 ——

// newSSHBranchBareRepo 构造分支形态的本地 bare 仓库（形态同 newSSHBareRepo，多两级
// 关键差异）：main 默认分支在分叉后继续前进（新增 main-only.txt——验证 merge-base 定界
// 不受默认分支前进影响，diff 不得混入 main 侧新改动）；目标分支直接用多级名
// version/1.2.0（同时覆盖多级分支名的 fetch refspec），含两个 feature 提交（改写
// README + 新增 feature.txt）。返回 root（作 SSH BaseURL）。
func newSSHBranchBareRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	bare := filepath.Join(root, "karl", "litmus.git")
	if err := os.MkdirAll(filepath.Dir(bare), 0o755); err != nil {
		t.Fatalf("建 bare 父目录失败: %v", err)
	}
	sshGitRun(t, "", "init", "--bare", bare)
	// bare HEAD 指向 main：对齐 GitLab 默认分支语义（ls-remote HEAD 返回 main+sha）
	sshGitRun(t, bare, "symbolic-ref", "HEAD", "refs/heads/main")

	work := t.TempDir()
	sshGitRun(t, work, "init")
	sshGitRun(t, work, "symbolic-ref", "HEAD", "refs/heads/main")
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(work, name), []byte(content), 0o644); err != nil {
			t.Fatalf("写 %s 失败: %v", name, err)
		}
	}
	// main 初始提交（分叉点）→ 切多级分支 version/1.2.0 两个提交（中间锚 version/1.1.8
	// 基线）→ 回 main 追加前进提交
	write("README.md", "初始内容\n")
	sshGitRun(t, work, "add", ".")
	sshGitRun(t, work, "commit", "-m", "初始提交")
	sshGitRun(t, work, "checkout", "-b", "version/1.2.0")
	write("README.md", "分支重构后的内容\n")
	sshGitRun(t, work, "add", ".")
	sshGitRun(t, work, "commit", "-m", "重构登录服务并修复并发计数")
	// 版本线基线分支：version/1.1.8 锚在首个重构提交（1.2.0 后续提交相对它为增量）
	sshGitRun(t, work, "branch", "version/1.1.8")
	write("feature.txt", "分支新文件内容\n")
	sshGitRun(t, work, "add", ".")
	sshGitRun(t, work, "commit", "-m", "新增分支特性文件")
	sshGitRun(t, work, "checkout", "main")
	write("main-only.txt", "默认分支后续前进的改动\n")
	sshGitRun(t, work, "add", ".")
	sshGitRun(t, work, "commit", "-m", "main 前进提交")
	sshGitRun(t, work, "push", bare, "main", "version/1.1.8", "version/1.2.0")
	return root
}

// TestRunAnalysisSSHBranchChannel SSH 通道分支全链路（分支 URL 发起）：REST 客户端未
// 配置 → 发起不 400 → SSH 拉取（merge-base 定界）→ done：iid=0、branch/mr 元信息回填
//（标题=分支头 commit、source=分支名、target=main）、diff 不混入 main 前进提交（定界
// 正确）、findings 落库、prompt 含分支 diff 内容；重新分析凭路径存档复用 → 新记录 →
// done（gitlab_project_id 仍为 NULL）。
func TestRunAnalysisSSHBranchChannel(t *testing.T) {
	root := newSSHBranchBareRepo(t)
	admin, db := newSettingsDB(t)
	if err := db.Create(&store.Project{ID: 3001, Name: "SSH 分支项目", Code: "SB01", CreatedBy: admin.ID}).Error; err != nil {
		t.Fatalf("建项目失败: %v", err)
	}
	mock := ai.NewMock([]string{sshReviewJSON})
	svc := NewCodeAnalysisService(db,
		NewHolder(AIRuntime{Provider: mock, Type: "mock", Model: "mock"}),
		NewHolder[*gitlab.Client](nil))
	svc.SetSSHFetchConfig(gitlab.SSHFetchConfig{BaseURL: root, KeyPath: "/dev/null"})
	id := &Identity{UserID: admin.ID, Username: admin.Username, IsAdmin: true}

	// 分支 URL 发起（tree 形态 + 多级分支名 + query；URL host 任意——SSH 通道只用项目路径）
	analysis, err := svc.CreateAnalysis(id, 3001, CodeAnalysisInput{
		MRRef: "https://gitlab.example.com/karl/litmus/-/tree/version/1.2.0?ref_type=heads",
	})
	if err != nil {
		t.Fatalf("SSH 通道分支发起不应报错: %v", err)
	}
	if analysis.GitlabMRIID != 0 || analysis.Branch != "version/1.2.0" {
		t.Fatalf("分支形态发起应 iid=0 且记录 branch: iid=%d branch=%q", analysis.GitlabMRIID, analysis.Branch)
	}
	done := waitForAnalysisTerminal(t, db, analysis.ID)
	if done.Status != AnalysisStatusDone {
		msg := ""
		if done.Error != nil {
			msg = *done.Error
		}
		t.Fatalf("SSH 通道分支分析应 done 而非 %s: %s", done.Status, msg)
	}
	if done.GitlabMRIID != 0 || done.Branch != "version/1.2.0" {
		t.Fatalf("done 后分支标记应保留: iid=%d branch=%q", done.GitlabMRIID, done.Branch)
	}
	if done.GitlabProjectID != nil {
		t.Fatalf("SSH 模式 gitlab_project_id 不应回填: %v", done.GitlabProjectID)
	}
	if done.MRTitle != "新增分支特性文件" || done.MRAuthor != "karl" {
		t.Fatalf("分支元信息应来自分支头 commit: %+v", done)
	}
	if done.SourceBranch != "version/1.2.0" || done.TargetBranch != "main" {
		t.Fatalf("分支模式 source=分支名 target=默认分支: source=%q target=%q", done.SourceBranch, done.TargetBranch)
	}
	if done.DiffFiles != 2 || done.DiffLines == 0 || done.Truncated {
		t.Fatalf("diff 统计异常: files=%d lines=%d truncated=%v", done.DiffFiles, done.DiffLines, done.Truncated)
	}
	if len(done.Findings) != 1 || done.ProviderType != "mock" || done.SummaryMD != "SSH 通道审查通过" {
		t.Fatalf("AI 审查结果异常: %+v", done)
	}

	// prompt 断言：分支 diff 内容入 prompt，且不含 main 前进提交（merge-base 定界正确）
	calls := mock.Calls()
	if len(calls) != 1 {
		t.Fatalf("Provider 调用次数 = %d, 期望 1", len(calls))
	}
	var prompt strings.Builder
	for _, m := range calls[0] {
		prompt.WriteString(m.Content)
	}
	for _, want := range []string{"重构后的内容", "分支新文件内容"} {
		if !strings.Contains(prompt.String(), want) {
			t.Fatalf("审查 prompt 应含分支改动 %q:\n%s", want, prompt.String())
		}
	}
	if strings.Contains(prompt.String(), "main-only.txt") || strings.Contains(prompt.String(), "默认分支后续前进的改动") {
		t.Fatalf("merge-base 定界失效：diff 混入了默认分支前进提交:\n%s", prompt.String())
	}

	// 重新分析：SSH 分支模式无数字项目 ID，但路径已存档 → 复用路径建新记录 → done
	//（gitlab_project_id 保持 NULL，SSH 拉取不需要它）
	again, err := svc.ReanalyzeCodeAnalysis(id, 3001, done.ID)
	if err != nil {
		t.Fatalf("SSH 分支重新分析（路径存档）不应报错: %v", err)
	}
	if again.ID == done.ID || again.Branch != "version/1.2.0" || again.GitlabProjectID != nil {
		t.Fatalf("重新分析应为新记录且复制分支标记: %+v", again)
	}
	done2 := waitForAnalysisTerminal(t, db, again.ID)
	if done2.Status != AnalysisStatusDone || done2.Branch != "version/1.2.0" {
		t.Fatalf("SSH 分支重新分析应 done 且保留分支标记: status=%s branch=%q error=%v",
			done2.Status, done2.Branch, done2.Error)
	}
}

// TestRunAnalysisSSHBranchExplicitBase SSH 通道分支全链路（显式指定基线分支，版本线
// 仓库场景）：发起带 base_branch=version/1.1.8 → done：target=version/1.1.8（不走默认
// 分支推导）、diff 只含相对基线的增量（feature.txt，不含 1.1.8 已含的 README 重构）、
// prompt 同步收窄。
func TestRunAnalysisSSHBranchExplicitBase(t *testing.T) {
	root := newSSHBranchBareRepo(t)
	admin, db := newSettingsDB(t)
	if err := db.Create(&store.Project{ID: 3001, Name: "SSH 显式基线项目", Code: "SB02", CreatedBy: admin.ID}).Error; err != nil {
		t.Fatalf("建项目失败: %v", err)
	}
	mock := ai.NewMock([]string{sshReviewJSON})
	svc := NewCodeAnalysisService(db,
		NewHolder(AIRuntime{Provider: mock, Type: "mock", Model: "mock"}),
		NewHolder[*gitlab.Client](nil))
	svc.SetSSHFetchConfig(gitlab.SSHFetchConfig{BaseURL: root, KeyPath: "/dev/null"})
	id := &Identity{UserID: admin.ID, Username: admin.Username, IsAdmin: true}

	analysis, err := svc.CreateAnalysis(id, 3001, CodeAnalysisInput{
		MRRef:      "https://gitlab.example.com/karl/litmus/-/tree/version/1.2.0",
		BaseBranch: "version/1.1.8",
	})
	if err != nil {
		t.Fatalf("指定基线分支发起不应报错: %v", err)
	}
	if analysis.BaseBranch != "version/1.1.8" {
		t.Fatalf("发起时应落库 base_branch: %q", analysis.BaseBranch)
	}
	done := waitForAnalysisTerminal(t, db, analysis.ID)
	if done.Status != AnalysisStatusDone {
		msg := ""
		if done.Error != nil {
			msg = *done.Error
		}
		t.Fatalf("指定基线的分支分析应 done 而非 %s: %s", done.Status, msg)
	}
	if done.TargetBranch != "version/1.1.8" || done.SourceBranch != "version/1.2.0" {
		t.Fatalf("显式基线 target 应=基线分支名: source=%q target=%q", done.SourceBranch, done.TargetBranch)
	}
	if done.DiffFiles != 1 {
		t.Fatalf("相对基线增量应只 1 个文件（feature.txt）: files=%d", done.DiffFiles)
	}
	calls := mock.Calls()
	if len(calls) != 1 {
		t.Fatalf("Provider 调用次数 = %d, 期望 1", len(calls))
	}
	var prompt strings.Builder
	for _, m := range calls[0] {
		prompt.WriteString(m.Content)
	}
	if !strings.Contains(prompt.String(), "分支新文件内容") {
		t.Fatalf("审查 prompt 应含基线后增量:\n%s", prompt.String())
	}
	if strings.Contains(prompt.String(), "分支重构后的内容") {
		t.Fatalf("prompt 不应混入基线分支已含的 README 重构:\n%s", prompt.String())
	}
}

// TestCreateAnalysisBaseBranchValidation base_branch 入参校验（均不建 pending 记录）：
// MR URL 输入传值 → 400（仅分支 URL 生效）；含 .. / 空白等非法形态 → 400；超长 → 400。
func TestCreateAnalysisBaseBranchValidation(t *testing.T) {
	root := newSSHBranchBareRepo(t)
	admin, db := newSettingsDB(t)
	if err := db.Create(&store.Project{ID: 3001, Name: "基线校验项目", Code: "SB03", CreatedBy: admin.ID}).Error; err != nil {
		t.Fatalf("建项目失败: %v", err)
	}
	svc := NewCodeAnalysisService(db,
		NewHolder(AIRuntime{Provider: ai.NewMock([]string{sshReviewJSON}), Type: "mock", Model: "mock"}),
		NewHolder[*gitlab.Client](nil))
	svc.SetSSHFetchConfig(gitlab.SSHFetchConfig{BaseURL: root, KeyPath: "/dev/null"})
	id := &Identity{UserID: admin.ID, Username: admin.Username, IsAdmin: true}

	branchURL := "https://gitlab.example.com/karl/litmus/-/tree/version/1.2.0"
	mrURL := "https://gitlab.example.com/karl/litmus/-/merge_requests/12"
	cases := []struct {
		name, mrRef, base, wantErr string
	}{
		{"MR 输入传值", mrURL, "version/1.1.8", "仅支持分支 URL"},
		{"含点对", branchURL, "version/../1.1.8", "非法字符或形态"},
		{"含空白", branchURL, "version 1.1.8", "非法字符或形态"},
		{"以斜杠开头", branchURL, "/version/1.1.8", "非法字符或形态"},
		{"超长", branchURL, "b" + strings.Repeat("x", 300), "超长"},
	}
	for _, c := range cases {
		_, err := svc.CreateAnalysis(id, 3001, CodeAnalysisInput{MRRef: c.mrRef, BaseBranch: c.base})
		if err == nil || !errors.Is(err, ErrInvalidArgument) || !strings.Contains(err.Error(), c.wantErr) {
			t.Fatalf("%s: 应 400 且文案含 %q: %v", c.name, c.wantErr, err)
		}
	}
	var n int64
	if err := db.Model(&store.CodeAnalysis{}).Where("project_id = ?", 3001).Count(&n).Error; err != nil || n != 0 {
		t.Fatalf("校验失败不应建 pending 记录: n=%d err=%v", n, err)
	}
}

// newFakeBranchGitlab 分支输入形态的假 GitLab（照 internal/api 假服务风格）：按路径查
// 项目（id=42）/ 项目详情（default_branch=main）/ 分支头提交（commits）/ compare（含
// 定界验证用的 patch）。diffs 固定为「README 修改」一条（与真值对应）。返回的服务器
// 附带 compareFrom 通道：每次 compare 记录 from 参数（显式基线 vs 默认分支推导的断言用）。
func newFakeBranchGitlab(t *testing.T) (*httptest.Server, <-chan string) {
	t.Helper()
	compareFrom := make(chan string, 16)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/projects/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		escaped := strings.TrimPrefix(r.URL.EscapedPath(), "/api/v4/projects/")
		if strings.Contains(escaped, "%2F") { // 按路径查项目（URL 发起定位）
			path, _ := url.PathUnescape(escaped)
			if path != "karl/litmus" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			fmt.Fprintf(w, `{"id": 42, "name": "litmus", "path_with_namespace": %q, "default_branch": "main"}`, path)
			return
		}
		parts := strings.Split(escaped, "/")
		if len(parts) == 0 || parts[0] != "42" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		switch {
		case len(parts) == 1: // 项目详情：default_branch
			fmt.Fprint(w, `{"id": 42, "default_branch": "main", "name": "litmus"}`)
		case len(parts) == 3 && parts[1] == "repository" && parts[2] == "commits": // 分支头提交
			if r.URL.Query().Get("ref_name") != "version/1.2.0" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			fmt.Fprint(w, `[{"title": "重构登录服务并修复并发计数", "author_name": "karl"}]`)
		case len(parts) == 3 && parts[1] == "repository" && parts[2] == "compare": // compare
			select {
			case compareFrom <- r.URL.Query().Get("from"):
			default: // 缓冲满丢弃（断言只取前几次）
			}
			fmt.Fprintf(w, `{"compare_timeout": false, "diffs": [{"old_path": "README.md", "new_path": "README.md", "diff": "@@ -1 +1 @@\n-初始内容\n+重构后的内容\n"}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, compareFrom
}

// TestRunAnalysisHTTPSBranchChannel HTTPS 通道分支全链路（分支 URL 发起）：按路径定位
// 项目 → default_branch + compare + 分支头元信息 → done：iid=0、branch 回填、元信息
// 来自 commits/compare 响应、gitlab_project_id 回填；重新分析（HTTPS 分支模式有数字
// 项目 ID）→ 新记录复制 branch → done。
func TestRunAnalysisHTTPSBranchChannel(t *testing.T) {
	fake, compareFrom := newFakeBranchGitlab(t)
	admin, db := newSettingsDB(t)
	if err := db.Create(&store.Project{ID: 3001, Name: "HTTPS 分支项目", Code: "HB01", CreatedBy: admin.ID}).Error; err != nil {
		t.Fatalf("建项目失败: %v", err)
	}
	mock := ai.NewMock([]string{sshReviewJSON})
	svc := NewCodeAnalysisService(db,
		NewHolder(AIRuntime{Provider: mock, Type: "mock", Model: "mock"}),
		NewHolder[*gitlab.Client](gitlab.NewClient(fake.URL, "glpat-branch-test")))
	id := &Identity{UserID: admin.ID, Username: admin.Username, IsAdmin: true}

	analysis, err := svc.CreateAnalysis(id, 3001, CodeAnalysisInput{
		MRRef: "https://gitlab.example.com/karl/litmus/-/commits/version/1.2.0",
	})
	if err != nil {
		t.Fatalf("HTTPS 通道分支发起不应报错: %v", err)
	}
	done := waitForAnalysisTerminal(t, db, analysis.ID)
	if done.Status != AnalysisStatusDone {
		msg := ""
		if done.Error != nil {
			msg = *done.Error
		}
		t.Fatalf("HTTPS 通道分支分析应 done 而非 %s: %s", done.Status, msg)
	}
	if done.GitlabMRIID != 0 || done.Branch != "version/1.2.0" {
		t.Fatalf("分支标记应保留: iid=%d branch=%q", done.GitlabMRIID, done.Branch)
	}
	if done.GitlabProjectID == nil || *done.GitlabProjectID != 42 {
		t.Fatalf("HTTPS 模式应回填 gitlab_project_id=42: %v", done.GitlabProjectID)
	}
	if done.MRTitle != "重构登录服务并修复并发计数" || done.MRAuthor != "karl" {
		t.Fatalf("分支元信息应来自 commits 接口: %+v", done)
	}
	if done.SourceBranch != "version/1.2.0" || done.TargetBranch != "main" {
		t.Fatalf("分支模式 source=分支名 target=默认分支: source=%q target=%q", done.SourceBranch, done.TargetBranch)
	}
	if done.DiffFiles != 1 || done.DiffLines == 0 || done.Truncated {
		t.Fatalf("diff 统计异常: files=%d lines=%d truncated=%v", done.DiffFiles, done.DiffLines, done.Truncated)
	}
	if len(done.Findings) != 1 || done.ProviderType != "mock" {
		t.Fatalf("AI 审查结果异常: %+v", done)
	}

	// prompt 断言：compare 拉取的 diff 内容入 prompt
	calls := mock.Calls()
	if len(calls) != 1 {
		t.Fatalf("Provider 调用次数 = %d, 期望 1", len(calls))
	}
	var prompt strings.Builder
	for _, m := range calls[0] {
		prompt.WriteString(m.Content)
	}
	if !strings.Contains(prompt.String(), "重构后的内容") {
		t.Fatalf("审查 prompt 应含 compare 拉取的 diff 内容:\n%s", prompt.String())
	}

	// 重新分析（HTTPS 分支模式有数字项目 ID）：复制 branch 建新记录 → done
	again, err := svc.ReanalyzeCodeAnalysis(id, 3001, done.ID)
	if err != nil {
		t.Fatalf("HTTPS 分支重新分析不应报错: %v", err)
	}
	if again.Branch != "version/1.2.0" || again.GitlabMRIID != 0 || again.ID == done.ID {
		t.Fatalf("重新分析应复制 branch 且为新记录: %+v", again)
	}
	done2 := waitForAnalysisTerminal(t, db, again.ID)
	if done2.Status != AnalysisStatusDone || done2.Branch != "version/1.2.0" {
		t.Fatalf("重新分析应 done 且保留分支标记: status=%s branch=%q error=%v",
			done2.Status, done2.Branch, done2.Error)
	}

	// 显式指定基线（版本线仓库场景）：compare 的 from 直接用 base_branch（不走
	// default_branch 推导）；重新分析复制 base_branch → 再 done 且 from 仍为指定基线
	drainCompareFrom := func() {
		for {
			select {
			case <-compareFrom:
			default:
				return
			}
		}
	}
	drainCompareFrom()
	explicit, err := svc.CreateAnalysis(id, 3001, CodeAnalysisInput{
		MRRef:      "https://gitlab.example.com/karl/litmus/-/tree/version/1.2.0",
		BaseBranch: "version/1.1.8",
	})
	if err != nil {
		t.Fatalf("HTTPS 通道指定基线发起不应报错: %v", err)
	}
	done3 := waitForAnalysisTerminal(t, db, explicit.ID)
	if done3.Status != AnalysisStatusDone || done3.TargetBranch != "version/1.1.8" {
		t.Fatalf("显式基线应 done 且 target=基线分支: status=%s target=%q error=%v",
			done3.Status, done3.TargetBranch, done3.Error)
	}
	if got := <-compareFrom; got != "version/1.1.8" {
		t.Fatalf("显式基线的 compare from = %q, 期望 version/1.1.8", got)
	}
	againBase, err := svc.ReanalyzeCodeAnalysis(id, 3001, done3.ID)
	if err != nil {
		t.Fatalf("显式基线重新分析不应报错: %v", err)
	}
	if againBase.BaseBranch != "version/1.1.8" {
		t.Fatalf("重新分析应复制 base_branch: %q", againBase.BaseBranch)
	}
	done4 := waitForAnalysisTerminal(t, db, againBase.ID)
	if done4.Status != AnalysisStatusDone {
		t.Fatalf("显式基线重新分析应 done: status=%s error=%v", done4.Status, done4.Error)
	}
	if got := <-compareFrom; got != "version/1.1.8" {
		t.Fatalf("重新分析的 compare from = %q, 期望 version/1.1.8（复制基线）", got)
	}
}
