package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Chen-kaiyuan/Litmus/internal/ai"
	"github.com/Chen-kaiyuan/Litmus/internal/gitlab"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// 分块审查的 Mock 响应样本（两块各自一条 finding，归并响应只含 summary）。
const (
	chunkRespA = `{"summary":"块A摘要","findings":[{"severity":"P1","file":"a.go","line":1,"category":"正确性","title":"块A问题","description":"d","suggestion":"s"}]}`
	chunkRespB = `{"summary":"块B摘要","findings":[{"severity":"P3","file":"b.go","line":2,"category":"规范","title":"块B问题","description":"d","suggestion":"s"}]}`
	reduceResp = `{"summary":"归并后的整体结论"}`
	// 分支 fixture（README.md 改写 + feature.txt 新增）的块响应：finding 文件对齐实际
	// 变更文件，供集成测试断言两块 findings 均落库。
	chunkRespR = `{"summary":"块R摘要","findings":[{"severity":"P2","file":"README.md","line":1,"category":"规范","title":"块R问题","description":"d","suggestion":"s"}]}`
	chunkRespF = `{"summary":"块F摘要","findings":[{"severity":"P3","file":"feature.txt","line":1,"category":"规范","title":"块F问题","description":"d","suggestion":"s"}]}`
)

// chunkMR runAIReview 测试用的 MR 元信息样本。
func chunkMR() gitlab.MergeRequest {
	return gitlab.MergeRequest{
		Title: "分块审查 MR", Author: "karl",
		SourceBranch: "feat/chunk", TargetBranch: "main", State: "opened",
	}
}

// fp 构造单文件 patch。
func fp(path, patch string) gitlab.FilePatch {
	return gitlab.FilePatch{Path: path, Patch: patch}
}

// chunkPaths 取块内文件路径列表（顺序断言用）。
func chunkPaths(chunks [][]gitlab.FilePatch) []string {
	paths := []string{}
	for _, c := range chunks {
		for _, f := range c {
			paths = append(paths, f.Path)
		}
	}
	return paths
}

// TestBuildDiffChunks 贪心装箱：bytes/lines 任一预算触顶开新块；单文件超预算独立成块
//（永不跨块）；顺序保持；空输入零块。
func TestBuildDiffChunks(t *testing.T) {
	if got := buildDiffChunks(nil, 10, 2); len(got) != 0 {
		t.Fatalf("空输入应得 0 块: %v", got)
	}

	// lines 触顶（行数口径：\n 计数 +1，含末尾换行）：无尾换行 patch 各计 1 行，
	// p1+p2 达预算 2 行，p3 开新块
	files := []gitlab.FilePatch{fp("p1", "+a"), fp("p2", "+b"), fp("p3", "+c")}
	chunks := buildDiffChunks(files, 10, 2)
	if len(chunks) != 2 {
		t.Fatalf("lines 触顶应分 2 块: %v", chunkPaths(chunks))
	}
	if got := chunkPaths(chunks); strings.Join(got, ",") != "p1,p2,p3" {
		t.Fatalf("块内文件顺序应保持: %v", got)
	}

	// bytes 触顶：3 字节 patch 两两相加超 5 字节预算 → 每文件一块
	bFiles := []gitlab.FilePatch{fp("p1", "+a\n"), fp("p2", "+b\n"), fp("p3", "+c\n")}
	chunks = buildDiffChunks(bFiles, 5, 100)
	if len(chunks) != 3 {
		t.Fatalf("bytes 触顶应分 3 块: %v", chunkPaths(chunks))
	}

	// 单文件超预算（cur 为空也入块）→ 独立成块不跨块切割
	big := fp("big", strings.Repeat("+x\n", 10))
	chunks = buildDiffChunks([]gitlab.FilePatch{big, fp("p2", "+b\n")}, 10, 2)
	if len(chunks) != 2 || len(chunks[0]) != 1 || chunks[0][0].Path != "big" {
		t.Fatalf("超预算单文件应独立成块: %v", chunkPaths(chunks))
	}
}

// TestChunkedAnalysisTimeout 超时伸缩：单块=最低 10 分钟；线性追加；上限 45 分钟截断。
func TestChunkedAnalysisTimeout(t *testing.T) {
	cases := []struct {
		chunks int
		want   time.Duration
	}{
		{1, 10 * time.Minute},  // 5+3=8min → 低于下限取 10min（与原全量分析一致）
		{2, 11 * time.Minute},  // 5+6
		{13, 44 * time.Minute}, // 5+39
		{14, 45 * time.Minute}, // 5+42=47min → 截到上限
		{50, 45 * time.Minute}, // 远超上限
	}
	for _, c := range cases {
		if got := chunkedAnalysisTimeout(c.chunks); got != c.want {
			t.Fatalf("chunkedAnalysisTimeout(%d) = %v, 期望 %v", c.chunks, got, c.want)
		}
	}
}

// userContent 取第 i 次调用的 user 消息全文（单 user 消息形态）。
func userContent(call []ai.Message) string {
	for _, m := range call {
		if m.Role == "user" {
			return m.Content
		}
	}
	return ""
}

// TestRunAIReviewSingleChunk 单块直接复用块 summary（无归并调用）。
func TestRunAIReviewSingleChunk(t *testing.T) {
	mock := ai.NewMock([]string{chunkRespA})
	rt := AIRuntime{Provider: mock, Type: "mock", Model: "mock"}
	chunks := [][]gitlab.FilePatch{{{Path: "a.go", Patch: "+a\n"}}}
	summary, findings, err := runAIReview(context.Background(), rt, chunkMR(), nil, chunks)
	if err != nil {
		t.Fatalf("单块审查不应报错: %v", err)
	}
	if summary != "块A摘要" {
		t.Fatalf("单块 summary 应直接复用: %q", summary)
	}
	if len(findings) != 1 || findings[0].File != "a.go" {
		t.Fatalf("块级 findings 应落库: %+v", findings)
	}
	if calls := mock.Calls(); len(calls) != 1 {
		t.Fatalf("单块不应触发归并调用: %d", len(calls))
	}
}

// TestRunAIReviewMultiChunk 多块 map-reduce：每块独立送审（prompt 带块序与本块文件）、
// findings 按块序合并、多块触发归并调用且 summary 来自归并响应。
// 注：块间并发，Mock 响应队列按调用次序消费 → 响应与块的对应关系随机，故对 findings
// 内容与 prompt 内容分别按集合断言。
func TestRunAIReviewMultiChunk(t *testing.T) {
	mock := ai.NewMock([]string{chunkRespA, chunkRespB, reduceResp})
	rt := AIRuntime{Provider: mock, Type: "mock", Model: "mock"}
	chunks := [][]gitlab.FilePatch{
		{{Path: "a.go", Patch: "+a\n"}},
		{{Path: "b.go", Patch: "+b\n"}},
	}
	summary, findings, err := runAIReview(context.Background(), rt, chunkMR(), nil, chunks)
	if err != nil {
		t.Fatalf("多块审查不应报错: %v", err)
	}
	if summary != "归并后的整体结论" {
		t.Fatalf("summary 应来自归并响应: %q", summary)
	}
	if len(findings) != 2 {
		t.Fatalf("两块 findings 应合并: %+v", findings)
	}
	got := map[string]bool{}
	for _, f := range findings {
		got[f.File] = true
	}
	if !got["a.go"] || !got["b.go"] {
		t.Fatalf("两块的 findings 均应保留: %v", got)
	}

	// 调用结构：2 块送审 + 1 次归并；块 prompt 各含本块文件与块序标注，不串块
	calls := mock.Calls()
	if len(calls) != 3 {
		t.Fatalf("调用次数 = %d, 期望 3（2 块 + 1 归并）", len(calls))
	}
	chunkCalls := map[string]string{} // 块序标注 → 本块 prompt
	var reducePrompt string
	for _, call := range calls {
		u := userContent(call)
		switch {
		case strings.Contains(u, "本块为第 1 块"):
			chunkCalls["1"] = u
		case strings.Contains(u, "本块为第 2 块"):
			chunkCalls["2"] = u
		case strings.Contains(u, "共 2 块") && strings.Contains(u, "整体评估"):
			reducePrompt = u
		}
	}
	if chunkCalls["1"] == "" || chunkCalls["2"] == "" || reducePrompt == "" {
		t.Fatalf("应各有一次分块送审与一次归并调用: calls=%d", len(calls))
	}
	if !strings.Contains(chunkCalls["1"], "a.go") || strings.Contains(chunkCalls["1"], "b.go") ||
		!strings.Contains(chunkCalls["2"], "b.go") || strings.Contains(chunkCalls["2"], "a.go") {
		t.Fatalf("块 prompt 文件串块:\n第1块:\n%s\n第2块:\n%s", chunkCalls["1"], chunkCalls["2"])
	}
	for _, want := range []string{"块A摘要", "块B摘要", "分块逐块送审"} {
		if !strings.Contains(reducePrompt, want) {
			t.Fatalf("归并 prompt 缺少 %q:\n%s", want, reducePrompt)
		}
	}
}

// TestRunAIReviewChunkFailure 任一块送审失败整体失败，错误带块序号（第 N/2 块）。
// 块间并发，先触发的块消耗注入错误 → 块序号随机，按形态断言。
func TestRunAIReviewChunkFailure(t *testing.T) {
	mock := ai.NewMock([]string{chunkRespA, chunkRespB}, errors.New("provider down"))
	rt := AIRuntime{Provider: mock, Type: "mock", Model: "mock"}
	chunks := [][]gitlab.FilePatch{
		{{Path: "a.go", Patch: "+a\n"}},
		{{Path: "b.go", Patch: "+b\n"}},
	}
	_, _, err := runAIReview(context.Background(), rt, chunkMR(), nil, chunks)
	if err == nil {
		t.Fatalf("任一块失败应整体失败")
	}
	if !strings.Contains(err.Error(), "AI 生成失败（第 ") || !strings.Contains(err.Error(), "/2 块）") {
		t.Fatalf("错误应带块序号: %v", err)
	}
}

// TestRunAIReviewReduceFallback 归并调用失败（输出无法解析为 JSON）降级为各块 summary
// 顺序拼接，不失败整体分析。
func TestRunAIReviewReduceFallback(t *testing.T) {
	mock := ai.NewMock([]string{chunkRespA, chunkRespB, "抱歉，我无法输出 JSON"})
	rt := AIRuntime{Provider: mock, Type: "mock", Model: "mock"}
	chunks := [][]gitlab.FilePatch{
		{{Path: "a.go", Patch: "+a\n"}},
		{{Path: "b.go", Patch: "+b\n"}},
	}
	summary, findings, err := runAIReview(context.Background(), rt, chunkMR(), nil, chunks)
	if err != nil {
		t.Fatalf("归并失败应降级而非整体失败: %v", err)
	}
	// 块间并发 → 拼接顺序随机，按集合断言
	if summary != "块A摘要 块B摘要" && summary != "块B摘要 块A摘要" {
		t.Fatalf("降级 summary 应为各块拼接: %q", summary)
	}
	if len(findings) != 2 {
		t.Fatalf("降级不影响 findings 落库: %+v", findings)
	}
	if calls := mock.Calls(); len(calls) != 3 {
		t.Fatalf("降级路径应仍发生归并调用: %d", len(calls))
	}
}

// TestRunAnalysisSSHMultiChunk 集成（SSH 通道分支形态多块全量审查）：收窄分块预算 →
// 分支 fixture 的 2 个文件各成一块 → 2 次块送审 + 1 次归并 → done：summary 来自归并
// 响应、两块 findings 均落库、diff 统计不受分块影响；块 prompt 各含本块文件内容。
func TestRunAnalysisSSHMultiChunk(t *testing.T) {
	oldBytes, oldLines := chunkMaxBytes, chunkMaxLines
	chunkMaxBytes, chunkMaxLines = 1, 1 // 每个文件独立成块
	t.Cleanup(func() { chunkMaxBytes, chunkMaxLines = oldBytes, oldLines })

	root := newSSHBranchBareRepo(t)
	admin, db := newSettingsDB(t)
	if err := db.Create(&store.Project{ID: 3002, Name: "SSH 多块项目", Code: "SM02", CreatedBy: admin.ID}).Error; err != nil {
		t.Fatalf("建项目失败: %v", err)
	}
	mock := ai.NewMock([]string{chunkRespR, chunkRespF, reduceResp})
	svc := NewCodeAnalysisService(db,
		NewHolder(AIRuntime{Provider: mock, Type: "mock", Model: "mock"}),
		NewHolder[*gitlab.Client](nil))
	svc.SetSSHFetchConfig(gitlab.SSHFetchConfig{BaseURL: root, KeyPath: "/dev/null"})
	id := &Identity{UserID: admin.ID, Username: admin.Username, IsAdmin: true}

	analysis, err := svc.CreateAnalysis(id, 3002, CodeAnalysisInput{
		MRRef: "https://gitlab.example.com/karl/litmus/-/tree/version/1.2.0?ref_type=heads",
	})
	if err != nil {
		t.Fatalf("发起不应报错: %v", err)
	}
	done := waitForAnalysisTerminal(t, db, analysis.ID)
	if done.Status != AnalysisStatusDone {
		msg := ""
		if done.Error != nil {
			msg = *done.Error
		}
		t.Fatalf("多块分析应 done 而非 %s: %s", done.Status, msg)
	}
	if done.SummaryMD != "归并后的整体结论" {
		t.Fatalf("summary 应来自归并响应: %q", done.SummaryMD)
	}
	if done.DiffFiles != 2 || done.DiffLines == 0 || done.Truncated {
		t.Fatalf("diff 统计不应受分块影响: files=%d lines=%d truncated=%v",
			done.DiffFiles, done.DiffLines, done.Truncated)
	}
	got := map[string]bool{}
	for _, f := range done.Findings {
		got[f.File] = true
	}
	if len(done.Findings) != 2 || !got["README.md"] || !got["feature.txt"] {
		t.Fatalf("两块 findings 均应落库: %+v", done.Findings)
	}

	// 块 prompt：2 块各含本块文件 diff（不串块）+ 1 次归并
	calls := mock.Calls()
	if len(calls) != 3 {
		t.Fatalf("调用次数 = %d, 期望 3（2 块 + 1 归并）", len(calls))
	}
	var sawChunk1, sawChunk2, sawReduce bool
	for _, call := range calls {
		u := userContent(call)
		switch {
		case strings.Contains(u, "本块为第 1 块"):
			sawChunk1 = true
			if !strings.Contains(u, "重构后的内容") || strings.Contains(u, "分支新文件内容") {
				t.Fatalf("第 1 块 prompt 文件串块:\n%s", u)
			}
		case strings.Contains(u, "本块为第 2 块"):
			sawChunk2 = true
			if !strings.Contains(u, "分支新文件内容") || strings.Contains(u, "重构后的内容") {
				t.Fatalf("第 2 块 prompt 文件串块:\n%s", u)
			}
		case strings.Contains(u, "共 2 块"):
			sawReduce = true
		}
	}
	if !sawChunk1 || !sawChunk2 || !sawReduce {
		t.Fatalf("应含 2 次块送审与 1 次归并调用: chunk1=%v chunk2=%v reduce=%v",
			sawChunk1, sawChunk2, sawReduce)
	}
}
