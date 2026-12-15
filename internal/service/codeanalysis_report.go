// AI 代码分析的自包含 HTML 报告（M7）：go:embed 内嵌模板（html/template），渲染为
// 单文件 HTML（内联 CSS、无外部依赖，可直接浏览器打开或下载归档）。安全：模板变量经
// html/template 自动转义（findings 全部来自模型输出，不做任何 HTML 拼接）。
package service

import (
	"embed"
	"fmt"
	"html/template"
	"sort"
	"strings"
	"time"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

//go:embed code_report.html
var reportFiles embed.FS

// reportTmpl 渲染缓存（进程启动时解析一次）。
var reportTmpl = template.Must(
	template.New("code_report.html").Funcs(template.FuncMap{"sevClass": sevClass}).
		ParseFS(reportFiles, "code_report.html"))

// reportFileGroup 报告模板的按文件分组视图（组内 findings 已按严重级排序）。
type reportFileGroup struct {
	File     string
	Findings []store.Finding
}

// reportData code_report.html 的渲染参数（字段语义见模板）。
type reportData struct {
	Title        string
	Author       string
	Branch       string
	MRRef        string
	Dimensions   []store.DimensionSnapshot
	Status       string
	ErrorMsg     string
	SummaryMd    string
	CreatedAt    time.Time
	UpdatedAt    time.Time
	ProviderType string
	Model        string
	DiffFiles    int
	DiffLines    int
	Truncated    bool
	Total        int
	Counts       map[string]int
	ByFile       []reportFileGroup
	AnalysisID   string
}

// sevClass 严重级 → CSS 类名（P0~P3；未知值已归一 P3）。
func sevClass(sev string) string {
	switch sev {
	case "P0", "P1", "P2", "P3":
		return strings.ToLower(sev)
	default:
		return "p3"
	}
}

// RenderAnalysisReport 渲染分析的自包含 HTML 报告（读=所有登录用户，权限判定同详情；
// 任何状态均可渲染：pending/running 显示进行中横幅、failed 显示错误，done 输出完整报告）。
func (s *CodeAnalysisService) RenderAnalysisReport(id *Identity, projectID, analysisID int64) ([]byte, error) {
	analysis, err := s.loadForAuth(id, projectID, analysisID, ScopeRead)
	if err != nil {
		return nil, err
	}
	data := buildReportData(analysis)
	var b strings.Builder
	if err := reportTmpl.Execute(&b, data); err != nil {
		return nil, fmt.Errorf("渲染分析报告失败: %w", err)
	}
	return []byte(b.String()), nil
}

// buildReportData 组装模板渲染参数（概览统计 + findings 按文件分组，组内按严重级 P0→P3
// 排序、同级别按行号；findings 空时保证 ByFile 为空切片——模板走「未发现问题」分支）。
func buildReportData(a *store.CodeAnalysis) reportData {
	data := reportData{
		Title: a.MRTitle, Author: a.MRAuthor,
		Branch:     a.SourceBranch + " → " + a.TargetBranch,
		MRRef:      mrRefOf(a),
		Dimensions: nonNilDims(a.Dimensions), Status: a.Status,
		SummaryMd: a.SummaryMD,
		CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
		ProviderType: a.ProviderType, Model: a.Model,
		DiffFiles: a.DiffFiles, DiffLines: a.DiffLines, Truncated: a.Truncated,
		Counts:     map[string]int{"P0": 0, "P1": 0, "P2": 0, "P3": 0},
		AnalysisID: store.ID(a.ID).String(),
	}
	if a.Error != nil {
		data.ErrorMsg = *a.Error
	}
	if a.MRTitle == "" {
		// 标题缺省：MR 形态「MR !N」；分支形态（iid=0，元信息尚未回填时）用分支名
		if a.GitlabMRIID <= 0 {
			data.Title = "分支 " + a.Branch
		} else {
			data.Title = fmt.Sprintf("MR !%d", a.GitlabMRIID)
		}
	}
	if len(a.Findings) == 0 {
		return data
	}
	data.Total = len(a.Findings)
	findings := append([]store.Finding(nil), a.Findings...)
	sort.SliceStable(findings, func(i, j int) bool {
		if findings[i].Severity != findings[j].Severity {
			return sevRank(findings[i].Severity) < sevRank(findings[j].Severity)
		}
		return findings[i].Line < findings[j].Line
	})
	for _, f := range findings {
		data.Counts[f.Severity]++
	}
	byFile := make(map[string][]store.Finding)
	order := make([]string, 0)
	for _, f := range findings {
		if _, ok := byFile[f.File]; !ok {
			order = append(order, f.File)
		}
		byFile[f.File] = append(byFile[f.File], f)
	}
	data.ByFile = make([]reportFileGroup, 0, len(order))
	for _, file := range order {
		data.ByFile = append(data.ByFile, reportFileGroup{File: file, Findings: byFile[file]})
	}
	return data
}

// mrRefOf 报告头的定位串：MR 形态 gitlab 项目 ID + !IID（未解析时仅 !IID）；分支形态
//（iid=0）直接展示「分支分析：{branch}」，不拼 MR URL。
func mrRefOf(a *store.CodeAnalysis) string {
	if a.GitlabMRIID <= 0 {
		return "分支分析：" + a.Branch
	}
	ref := fmt.Sprintf("!%d", a.GitlabMRIID)
	if a.GitlabProjectID != nil {
		ref = fmt.Sprintf("project %d / %s", *a.GitlabProjectID, ref)
	}
	return ref
}

// nonNilDims 维度快照保证非 nil（模板 range 空安全兜底）。
func nonNilDims(dims store.DimensionList) []store.DimensionSnapshot {
	out := []store.DimensionSnapshot(dims)
	if out == nil {
		return []store.DimensionSnapshot{}
	}
	return out
}

// sevRank 严重级排序权重（P0 最前；未知值按 P3）。
func sevRank(sev string) int {
	switch sev {
	case "P0":
		return 0
	case "P1":
		return 1
	case "P2":
		return 2
	default:
		return 3
	}
}
