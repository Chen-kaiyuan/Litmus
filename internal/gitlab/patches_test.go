package gitlab

import (
	"strings"
	"testing"
)

// multiDiff 构造三文件 git diff 全文：新增 feature.txt（+++ b/ 取路径）、删除
// old.txt（+++ /dev/null → 回退 --- a/）、修改 README.md。
const multiDiff = "diff --git a/README.md b/README.md\n" +
	"index 111..222 100644\n" +
	"--- a/README.md\n" +
	"+++ b/README.md\n" +
	"@@ -1 +1 @@\n" +
	"-旧内容\n" +
	"+新内容\n" +
	"diff --git a/feature.txt b/feature.txt\n" +
	"new file mode 100644\n" +
	"index 000..333\n" +
	"--- /dev/null\n" +
	"+++ b/feature.txt\n" +
	"@@ -0,0 +1 @@\n" +
	"+新文件内容\n" +
	"diff --git a/old.txt b/old.txt\n" +
	"deleted file mode 100644\n" +
	"index 444..000\n" +
	"--- a/old.txt\n" +
	"+++ /dev/null\n" +
	"@@ -1 +0,0 @@\n" +
	"-被删除内容\n"

// TestSplitUnifiedDiff 按文件切分：段落数/顺序/patch 边界/路径解析（+++ b/ 与删除
// 文件的 --- a/ 回退）。
func TestSplitUnifiedDiff(t *testing.T) {
	files := splitUnifiedDiff(multiDiff)
	if len(files) != 3 {
		t.Fatalf("段落数 = %d, 期望 3", len(files))
	}
	wantPaths := []string{"README.md", "feature.txt", "old.txt"}
	for i, want := range wantPaths {
		if files[i].Path != want {
			t.Fatalf("第 %d 段路径 = %q, 期望 %q", i, files[i].Path, want)
		}
		if files[i].Truncated {
			t.Fatalf("第 %d 段不应标记截断", i)
		}
	}
	if !strings.HasPrefix(files[0].Patch, "diff --git a/README.md b/README.md\n") ||
		!strings.HasSuffix(files[0].Patch, "+新内容") {
		t.Fatalf("README 段 patch 边界异常:\n%s", files[0].Patch)
	}
	if !strings.Contains(files[1].Patch, "+++ b/feature.txt\n") ||
		strings.Contains(files[1].Patch, "被删除内容") {
		t.Fatalf("feature 段 patch 内容异常:\n%s", files[1].Patch)
	}
	if !strings.Contains(files[2].Patch, "-被删除内容\n") {
		t.Fatalf("删除文件段 patch 内容异常:\n%s", files[2].Patch)
	}
}

// TestSplitUnifiedDiffRenameQuoted 纯重命名（无 ---/+++ 行，rename to 取路径）与
// C 风格引号路径（quotePath 下中文文件名八进制转义）解析。
func TestSplitUnifiedDiffRenameQuoted(t *testing.T) {
	rename := "diff --git a/old-name.go b/new-name.go\n" +
		"similarity index 100%\n" +
		"rename from old-name.go\n" +
		"rename to new-name.go\n"
	files := splitUnifiedDiff(rename)
	if len(files) != 1 || files[0].Path != "new-name.go" {
		t.Fatalf("重命名路径解析异常: %+v", files)
	}

	// "b/\346\265\213\350\257\225.txt" = "b/测试.txt"（git quotePath 默认形态）
	quoted := "diff --git \"a/\\346\\265\\213\\350\\257\\225.txt\" \"b/\\346\\265\\213\\350\\257\\225.txt\"\n" +
		"index 111..222 100644\n" +
		"--- \"a/\\346\\265\\213\\350\\257\\225.txt\"\n" +
		"+++ \"b/\\346\\265\\213\\350\\257\\225.txt\"\n" +
		"@@ -1 +1 @@\n" +
		"-旧\n" +
		"+新\n"
	files = splitUnifiedDiff(quoted)
	if len(files) != 1 || files[0].Path != "测试.txt" {
		t.Fatalf("引号路径还原异常: %+v", files)
	}
}

// TestSplitUnifiedDiffPreamble diff 正文前导行（git 版本头）忽略，不影响首段。
func TestSplitUnifiedDiffPreamble(t *testing.T) {
	text := "diff --git a/x b/x\nindex 111..222 100644\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n"
	files := splitUnifiedDiff(text)
	if len(files) != 1 || files[0].Path != "x" {
		t.Fatalf("单文件切分异常: %+v", files)
	}
}

// TestAccumulateMRDiffs 累积语义：全量统计（含丢弃文件）、总量上限丢弃计数、Text
// 顺序拼接（预算恰容纳前两个文件，第三个被丢弃）。
func TestAccumulateMRDiffs(t *testing.T) {
	files := splitUnifiedDiff(multiDiff)
	old := maxTotalDiffBytes
	maxTotalDiffBytes = int64(len(files[0].Patch) + len(files[1].Patch) + 2) // 两文件 + 各自 \n 分隔
	t.Cleanup(func() { maxTotalDiffBytes = old })

	out := accumulateMRDiffs(files)
	if out.Files != 3 || out.Dropped != 1 || !out.Truncated {
		t.Fatalf("统计异常: files=%d dropped=%d truncated=%v", out.Files, out.Dropped, out.Truncated)
	}
	if len(out.Patches) != 2 {
		t.Fatalf("保留 patch 数 = %d, 期望 2", len(out.Patches))
	}
	if !strings.Contains(out.Text, "新文件内容") || strings.Contains(out.Text, "被删除内容") {
		t.Fatal("Text 应含保留文件、不含被丢弃文件内容")
	}
	if out.Lines != 22 { // 7 行 README 段 + 7 行 feature 段 + 8 行 old 段（countLines 口径）
		t.Fatalf("行数统计 = %d, 期望 22", out.Lines)
	}
}

// TestAccumulateMRDiffsPerFileTruncate 单文件超 500KB 内部截断：Truncated 透传该文件
// 标记，后续文件不受影响。
func TestAccumulateMRDiffsPerFileTruncate(t *testing.T) {
	big := strings.Repeat("a", 600*1024) // 单行 600KB
	files := []FilePatch{
		{Path: "big.go", Patch: big},
		{Path: "ok.go", Patch: "+ok\n"},
	}
	out := accumulateMRDiffs(files)
	if !out.Truncated || out.Dropped != 0 {
		t.Fatalf("单文件超限应 truncated 且不计数丢弃: truncated=%v dropped=%d", out.Truncated, out.Dropped)
	}
	if len(out.Patches) != 2 || !out.Patches[0].Truncated || out.Patches[1].Truncated {
		t.Fatalf("截断标记异常: %+v", out.Patches)
	}
	if len(out.Patches[0].Patch) != maxDiffBytes {
		t.Fatalf("big.go patch = %d 字节, 期望截到 %d", len(out.Patches[0].Patch), maxDiffBytes)
	}
	if !strings.Contains(out.Text, "+ok\n") {
		t.Fatal("ok.go 不应受 big.go 截断影响")
	}
}

// TestTruncatePatch 截断不产生残缺 UTF-8 码点（中文 patch 按字节截断后仍为合法文本）。
func TestTruncatePatch(t *testing.T) {
	patch := strings.Repeat("填充行\n", 60000) // ~600KB 多字节文本
	got, over := truncatePatch(patch, maxDiffBytes)
	if !over {
		t.Fatal("超限应返回 over=true")
	}
	if len(got) > int(maxDiffBytes) {
		t.Fatalf("截断长度 = %d, 应 ≤ %d", len(got), maxDiffBytes)
	}
	for i, r := range got {
		if r == '�' {
			t.Fatalf("截断边界产生残缺码点 @%d", i)
		}
	}
}
