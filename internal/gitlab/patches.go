package gitlab

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// FilePatch 单文件 patch，分块全量审查的分组输入（M7 代码分析）。
type FilePatch struct {
	Path      string // 文件路径（REST 取 new_path 兜底 old_path；SSH 从 patch 段落头解析）
	Patch     string // unified diff patch 文本（经 accumulateMRDiffs 后为截断后内容）
	Truncated bool   // 该文件 patch 被内部截断（超单文件上限）
}

// MRDiffs MR 的变更 patch 数据与统计。
//
// Truncated 语义：存在被内部截断的单文件、或因总量安全上限被丢弃、或 SSH/分页兜底
// 上限导致未拉全——即"有变更内容未能送审"；不再表示"diff 总量超 500KB/3000 行"。
type MRDiffs struct {
	Text      string      // 保留 patch 的顺序拼接（分隔 \n；含单文件截断后的保留部分）
	Patches   []FilePatch // 按文件 patch 列表（分块审查输入；被安全上限丢弃的文件不含）
	Files     int         // 变更文件总数（含被安全上限丢弃内容的文件）
	Lines     int         // patch 行数统计（按单文件截断后的文本累计）
	Truncated bool        // 是否存在未送审/未完整送审的变更内容
	Dropped   int         // 因总量安全上限未保留 patch 内容的文件数
}

// MR diffs 拉取与截断阈值：全量分页拉取（每页 mrDiffsPerPage 条，最多 mrDiffsMaxPages
// 页兜底）；单文件 patch 超 maxDiffBytes（500KB）内部截断；保留内容累计超
// maxTotalDiffBytes（64MB）后仅计数不再保留；diffs/compare 单页响应读取上限放宽到
// diffsMaxResponseBytes（大 MR 的单页响应远超通用 1MB 上限，截断会破坏 JSON 解析）。
// maxTotalDiffBytes/mrDiffsMaxPages 为 var 仅供单测收窄以注入极端场景。
var (
	maxTotalDiffBytes = int64(64 << 20)
	mrDiffsMaxPages   = 50
)

const (
	mrDiffsPerPage        = 100
	maxDiffBytes          = 500 << 10 // 单文件 patch 截断上限（原总量上限，现语义改为单文件）
	diffsMaxResponseBytes = 64 << 20  // diffs/compare 大响应读取上限
)

// truncatePatch 单文件 patch 超上限按字节截断；避免切出残缺 UTF-8 码点（大 prompt
// 含非法字节会被 AI 服务端拒绝）。
func truncatePatch(patch string, limit int64) (string, bool) {
	if int64(len(patch)) <= limit {
		return patch, false
	}
	cut := patch[:limit]
	for i := 0; i < 3 && len(cut) > 0; i++ {
		if r, _ := utf8.DecodeLastRuneInString(cut); r != utf8.RuneError {
			break
		}
		cut = cut[:len(cut)-1]
	}
	return cut, true
}

// accumulateMRDiffs 把按文件 patch 累积为 MRDiffs（SSH 的 git diff 切分与 REST 的
// API 逐条目共用）：统计全量文件数/行数；单文件超限内部截断；保留内容累计超安全
// 上限后不再保留 patch（仅计数，dropped++）；Truncated 反映"有内容未完整送审"。
func accumulateMRDiffs(files []FilePatch) MRDiffs {
	out := MRDiffs{}
	var buf strings.Builder
	for _, fp := range files {
		patch, over := truncatePatch(fp.Patch, maxDiffBytes)
		out.Files++
		out.Lines += countLines(patch)
		if over {
			fp.Truncated = true
			out.Truncated = true
		}
		if int64(buf.Len()+len(patch)) > maxTotalDiffBytes {
			out.Dropped++
			out.Truncated = true
			continue
		}
		fp.Patch = patch
		out.Patches = append(out.Patches, fp)
		buf.WriteString(patch)
		buf.WriteString("\n")
	}
	out.Text = buf.String()
	return out
}

// splitUnifiedDiff 把 git diff 全文按 "diff --git " 行切分为单文件 patch（顺序保留）。
// 文件路径优先取 +++ b/<path> 行；删除文件（+++ /dev/null）回退 --- a/<path>；纯重命名
// 回退 rename to <path>；均缺失时回退头行的 b/ 侧路径。diff 正文前导行（版本头）忽略；
// 二进制段（Binary files ... differ）与纯模式变更段按普通段保留。
func splitUnifiedDiff(text string) []FilePatch {
	lines := strings.Split(text, "\n")
	out := make([]FilePatch, 0, 8)
	var cur *FilePatch
	var curLines []string
	flush := func() {
		if cur != nil {
			cur.Patch = strings.Join(curLines, "\n")
			out = append(out, *cur)
			cur = nil
			curLines = nil
		}
	}
	for _, line := range lines {
		if strings.HasPrefix(line, "diff --git ") {
			flush()
			cur = &FilePatch{}
			curLines = []string{line}
			continue
		}
		if cur == nil {
			continue
		}
		curLines = append(curLines, line)
		if cur.Path == "" {
			cur.Path = pathFromMarker(line)
		}
	}
	flush()
	for i := range out {
		if out[i].Path == "" {
			out[i].Path = pathFromDiffHeader(out[i].Patch)
		}
	}
	return out
}

// pathFromMarker 从元数据行解析文件路径：+++ b/<path>（修改/新增）优先；删除文件
// （+++ /dev/null）由调用方回退 --- a/<path>；quotePath 引号形态（+++ "b/<path>"）去
// 引号还原；其余形态返回空串由调用方继续尝试其他行。
func pathFromMarker(line string) string {
	var rest string
	switch {
	case strings.HasPrefix(line, "+++ b/"):
		rest = line[len("+++ b/"):]
	case strings.HasPrefix(line, "--- a/"):
		rest = line[len("--- a/"):]
	case strings.HasPrefix(line, "rename to "):
		rest = line[len("rename to "):]
	case strings.HasPrefix(line, "+++ \""):
		rest = stripRefPrefix(unquoteGitPath(line[len("+++ "):]))
	case strings.HasPrefix(line, "--- \""):
		rest = stripRefPrefix(unquoteGitPath(line[len("--- "):]))
	default:
		return ""
	}
	if rest == "/dev/null" {
		return ""
	}
	return rest
}

// pathFromDiffHeader 从 "diff --git a/X b/Y" 头行提取 b/ 侧路径（兜底：+++ 行为
// /dev/null 且非重命名、或段落缺失元数据行的极简 diff）；引号形态取最后一个引号段。
func pathFromDiffHeader(patch string) string {
	first := strings.SplitN(patch, "\n", 2)[0]
	rest := strings.TrimPrefix(first, "diff --git ")
	if strings.HasPrefix(rest, "\"") {
		if i := strings.LastIndex(rest, "\" \""); i >= 0 {
			return stripRefPrefix(unquoteGitPath(rest[i+3:]))
		}
		return stripRefPrefix(unquoteGitPath(rest))
	}
	if i := strings.LastIndex(rest, " b/"); i >= 0 {
		return unquoteGitPath(rest[i+3:])
	}
	return rest
}

// stripRefPrefix 去掉路径的 a/ 或 b/ 前缀（引号路径去引号后仍带前缀）。
func stripRefPrefix(p string) string {
	p = strings.TrimPrefix(p, "b/")
	return strings.TrimPrefix(p, "a/")
}

// unquoteGitPath 还原 git 的 C 风格引号路径：core.quotePath 默认开启时含非 ASCII/
// 控制字符的路径会整体加引号并按八进制转义；非引号形态原样返回。
func unquoteGitPath(p string) string {
	p = strings.TrimRight(p, "\r")
	if len(p) >= 2 && strings.HasPrefix(p, "\"") && strings.HasSuffix(p, "\"") {
		if u, err := strconv.Unquote(p); err == nil {
			return u
		}
	}
	return p
}
