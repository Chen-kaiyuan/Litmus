package ai

import (
	"testing"
)

// TestParseJSONArrayLoose 宽松解析：纯数组、```json 围栏、前后杂散文本、语言标记、空输出、无数组。
func TestParseJSONArrayLoose(t *testing.T) {
	type item struct {
		Name string `json:"name"`
	}

	// 纯 JSON 数组
	got, err := ParseJSONArray[item](`[{"name":"a"},{"name":"b"}]`)
	if err != nil || len(got) != 2 || got[1].Name != "b" {
		t.Fatalf("纯数组解析异常: %v, %+v", err, got)
	}

	// ```json 围栏 + 前后杂散文本
	fenced := "好的，以下是结果：\n```json\n[{\"name\":\"x\"}]\n```\n希望对你有帮助。"
	got, err = ParseJSONArray[item](fenced)
	if err != nil || len(got) != 1 || got[0].Name != "x" {
		t.Fatalf("围栏解析异常: %v, %+v", err, got)
	}

	// 无语言标记的围栏
	got, err = ParseJSONArray[item]("```\n[{\"name\":\"y\"}]\n```")
	if err != nil || len(got) != 1 || got[0].Name != "y" {
		t.Fatalf("无语言标记围栏解析异常: %v, %+v", err, got)
	}

	// 前后杂散文本（无围栏）
	got, err = ParseJSONArray[item]("result: [{\"name\":\"z\"}] done")
	if err != nil || len(got) != 1 || got[0].Name != "z" {
		t.Fatalf("杂散文本解析异常: %v, %+v", err, got)
	}

	// 空输出 / 无数组 / 非法 JSON
	if _, err := ParseJSONArray[item](""); err == nil {
		t.Fatal("空输出应报错")
	}
	if _, err := ParseJSONArray[item]("抱歉我不能处理"); err == nil {
		t.Fatal("无数组应报错")
	}
	if _, err := ParseJSONArray[item]("[{\"name\":]"); err == nil {
		t.Fatal("非法 JSON 应报错")
	}
}

// TestStripCodeFences MD 直文剥围栏：整体被 ``` / ```markdown 包裹时剥（含语言标记行）；
// 无围栏原样（仅 TrimSpace）；内嵌代码块的正文不动（非整体包裹）。
func TestStripCodeFences(t *testing.T) {
	// ```markdown 围栏（语言标记行跳过）
	got := StripCodeFences("```markdown\n## 根因假设\n正文一\n## 回归建议\n正文二\n```")
	if got != "## 根因假设\n正文一\n## 回归建议\n正文二" {
		t.Fatalf("语言标记围栏剥除异常: %q", got)
	}
	// 无语言标记围栏 + 前后空白
	got = StripCodeFences("\n```\n## 根因假设\n正文\n```\n")
	if got != "## 根因假设\n正文" {
		t.Fatalf("无标记围栏剥除异常: %q", got)
	}
	// 无围栏：仅 TrimSpace
	got = StripCodeFences("  ## 根因假设\n正文\n ")
	if got != "## 根因假设\n正文" {
		t.Fatalf("无围栏应原样（TrimSpace）: %q", got)
	}
	// 正文内含代码块（非整体包裹）不动（仅 TrimSpace）
	withInner := "## 复现步骤补全\n```bash\nnpm start\n```\n"
	if got := StripCodeFences(withInner); got != "## 复现步骤补全\n```bash\nnpm start\n```" {
		t.Fatalf("内嵌代码块不应被剥: %q", got)
	}
	// 空串与仅围栏
	if got := StripCodeFences(""); got != "" {
		t.Fatalf("空串应原样: %q", got)
	}
}
