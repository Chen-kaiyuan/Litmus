// 代码分析分块全量审查（map-reduce）：fetch 侧已把 diff 按文件 patch 化
// （gitlab.MRDiffs.Patches），本文件把文件聚合为体积可控的块（单文件 patch 保持完整
// 不跨块切割；单文件超限已在 fetch 侧内部截断并独立成块），每块独立渲染 prompt 送审
// （小并发控速），任一块失败整体失败（错误带块序号）；全部成功后块级 findings 顺序
// 合并，块数 > 1 时再调一次 AI 把各块 summary 归并为整体结论（归并失败降级为顺序
// 拼接，不失败整体分析）。执行超时随块数伸缩（外层另有硬上限兜底）。
package service

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/Chen-kaiyuan/Litmus/internal/ai/prompts"
	"github.com/Chen-kaiyuan/Litmus/internal/gitlab"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// 分块与执行参数。chunkMaxBytes/chunkMaxLines 为 var 仅供单测收窄注入多块场景。
var (
	chunkMaxBytes = 120 << 10 // 每块 patch 字节预算（120KB：单块 prompt 轻量、总耗时可控）
	chunkMaxLines = 2000      // 每块 patch 行数预算（与字节任一触顶即开新块）
)

const (
	chunkConcurrency      = 3                // 并发送审块数（控 AI 限速）
	chunkTimeoutBase      = 5 * time.Minute  // 归并调用与元信息拉取的固定预算
	chunkTimeoutPerChunk  = 3 * time.Minute  // 每块送审追加预算（实测单块大 diff 为分钟级）
	minAnalysisRunTimeout = 10 * time.Minute // 与原单次全量分析一致的最低预算
	maxAnalysisRunTimeout = 45 * time.Minute // 异步执行硬上限（兜底防 goroutine 悬挂）
	maxReduceSummaryLen   = 4000             // 归并失败降级拼接各块 summary 的字符截断上限
)

// chunkedAnalysisTimeout 按块数伸缩的分析执行超时（嵌套在外层硬上限 ctx 内取较小值）。
func chunkedAnalysisTimeout(chunks int) time.Duration {
	d := chunkTimeoutBase + time.Duration(chunks)*chunkTimeoutPerChunk
	if d < minAnalysisRunTimeout {
		d = minAnalysisRunTimeout
	}
	if d > maxAnalysisRunTimeout {
		d = maxAnalysisRunTimeout
	}
	return d
}

// buildDiffChunks 把按文件 patch 顺序贪心装箱为送审块：bytes/lines 任一预算触顶即开
// 新块；单文件 patch 保持完整、永不跨块（单文件超预算时独立成块——fetch 侧已把单文件
// 截到 500KB 内，prompt 体积仍可控）。
func buildDiffChunks(files []gitlab.FilePatch, maxBytes, maxLines int) [][]gitlab.FilePatch {
	chunks := [][]gitlab.FilePatch{}
	var cur []gitlab.FilePatch
	curBytes, curLines := 0, 0
	flush := func() {
		if len(cur) > 0 {
			chunks = append(chunks, cur)
			cur = nil
			curBytes, curLines = 0, 0
		}
	}
	for _, fp := range files {
		b, l := len(fp.Patch), countPatchLines(fp.Patch)
		if len(cur) > 0 && (curBytes+b > maxBytes || curLines+l > maxLines) {
			flush()
		}
		cur = append(cur, fp)
		curBytes += b
		curLines += l
	}
	flush()
	return chunks
}

// countPatchLines 统计 patch 文本行数（按 \n 计数，末尾无换行的残行也计一行；与
// gitlab 包统计口径一致）。
func countPatchLines(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

// chunkReview 单块审查产物。
type chunkReview struct {
	Summary  string
	Findings []store.Finding
}

// runAIReview 分块送审 + 归并：每块独立渲染 chunk prompt 调 AI（并发 chunkConcurrency，
// 任一块失败整体失败且错误带块序号）；成功后按块序合并 findings；块数 > 1 时调 AI
// 归并各块 summary 为整体结论（失败降级顺序拼接）。
func runAIReview(ctx context.Context, rt AIRuntime, mr gitlab.MergeRequest, dims []prompts.DimensionPrompt, chunks [][]gitlab.FilePatch) (string, []store.Finding, error) {
	n := len(chunks)
	results := make([]chunkReview, n)
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(chunkConcurrency)
	for i := range chunks {
		files := chunks[i]
		g.Go(func() error {
			paths := make([]string, len(files))
			var buf strings.Builder
			truncated := false
			for j, fp := range files {
				paths[j] = fp.Path
				buf.WriteString(fp.Patch)
				buf.WriteString("\n")
				truncated = truncated || fp.Truncated
			}
			messages, err := prompts.CodeReviewChunkMessages(prompts.CodeReviewChunkPrompt{
				Title: mr.Title, Author: mr.Author, State: mr.State, WebURL: mr.WebURL,
				SourceBranch: mr.SourceBranch, TargetBranch: mr.TargetBranch,
				Dimensions: dims, Index: i + 1, Total: n,
				Files: paths, Diff: buf.String(), Truncated: truncated,
			})
			if err != nil {
				return fmt.Errorf("渲染第 %d/%d 块审查 prompt 失败: %w", i+1, n, err)
			}
			raw, err := rt.Provider.ChatCompletion(gctx, messages)
			if err != nil {
				return fmt.Errorf("AI 生成失败（第 %d/%d 块）: %w", i+1, n, err)
			}
			summary, findings, err := parseReviewOutput(raw)
			if err != nil {
				return fmt.Errorf("解析第 %d/%d 块 AI 输出失败: %w", i+1, n, err)
			}
			results[i] = chunkReview{Summary: summary, Findings: findings}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return "", nil, err
	}
	findings := make([]store.Finding, 0, len(results))
	for _, r := range results {
		findings = append(findings, r.Findings...)
	}
	return reduceSummaries(ctx, rt, mr, results), findings, nil
}

// reduceSummaries 块数 > 1 时调 AI 把各块 summary 归并为整体结论；单块直接复用；归并
// 失败（渲染/调用/解析/空输出）降级为顺序拼接（截断 maxReduceSummaryLen），仅记日志
// 不失败整体分析——归并只是总评文案，块级 findings 已完整落库。
func reduceSummaries(ctx context.Context, rt AIRuntime, mr gitlab.MergeRequest, results []chunkReview) string {
	summaries := make([]string, len(results))
	for i, r := range results {
		summaries[i] = r.Summary
	}
	if len(summaries) == 1 {
		return summaries[0]
	}
	summary, err := aiReduceSummary(ctx, rt, mr, summaries)
	if err == nil {
		return summary
	}
	slog.Warn("代码分析：归并块摘要失败，降级为顺序拼接", "err", err)
	return truncateRunes(strings.Join(summaries, " "), maxReduceSummaryLen)
}

// aiReduceSummary 归并调用本体（渲染 reduce prompt → ChatCompletion → 宽松 JSON 解析，
// 仅取 summary）。
func aiReduceSummary(ctx context.Context, rt AIRuntime, mr gitlab.MergeRequest, summaries []string) (string, error) {
	messages, err := prompts.CodeReviewReduceMessages(prompts.CodeReviewReducePrompt{
		Title: mr.Title, SourceBranch: mr.SourceBranch, TargetBranch: mr.TargetBranch,
		Chunks: len(summaries), Summaries: summaries,
	})
	if err != nil {
		return "", fmt.Errorf("渲染归并 prompt 失败: %w", err)
	}
	raw, err := rt.Provider.ChatCompletion(ctx, messages)
	if err != nil {
		return "", fmt.Errorf("AI 生成失败（归并）: %w", err)
	}
	summary, _, err := parseReviewOutput(raw)
	if err != nil {
		return "", fmt.Errorf("解析归并输出失败: %w", err)
	}
	if strings.TrimSpace(summary) == "" {
		return "", fmt.Errorf("归并输出 summary 为空")
	}
	return summary, nil
}
