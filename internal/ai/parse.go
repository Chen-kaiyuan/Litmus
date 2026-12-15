package ai

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ParseJSONArray 宽松解析模型的结构化输出（JSON 数组）：
// 剥 ``` / ```json 围栏、容忍前后杂散文本（先取首个围栏内文本，再截取首个 '[' 到末个 ']' 的子串）。
// 输出为空或不含 JSON 数组时返回明确错误，由调用方落会话 failed。
func ParseJSONArray[T any](raw string) ([]T, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, errors.New("模型输出为空")
	}
	// 剥代码围栏：```json ... ```（若存在，取围栏内文本）
	if i := strings.Index(s, "```"); i >= 0 {
		rest := s[i+3:]
		if j := strings.Index(rest, "```"); j >= 0 {
			inner := rest[:j]
			// 围栏起始行可能是语言标记（```json），跳到首个换行之后
			if k := strings.Index(inner, "\n"); k >= 0 {
				inner = inner[k+1:]
			}
			s = inner
		}
	}
	start, end := strings.Index(s, "["), strings.LastIndex(s, "]")
	if start < 0 || end < start {
		return nil, errors.New("模型输出中未找到 JSON 数组")
	}
	var out []T
	if err := json.Unmarshal([]byte(s[start:end+1]), &out); err != nil {
		return nil, fmt.Errorf("解析模型 JSON 输出失败: %w", err)
	}
	return out, nil
}

// StripCodeFences 剥除模型 MD 直文输出外层的 ``` / ```md 围栏（仅当整体被围栏包裹时剥；
// 无围栏原样返回，前后空白 TrimSpace）。供不做 JSON 解析的输出（如缺陷分析 MD）做围栏容忍。
func StripCodeFences(raw string) string {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "```") || !strings.HasSuffix(s, "```") || len(s) < 6 {
		return s
	}
	s = strings.TrimPrefix(s, "```")
	// 围栏起始行可能是语言标记（```markdown），跳到首个换行之后
	if i := strings.Index(s, "\n"); i >= 0 {
		s = s[i+1:]
	} else {
		s = strings.TrimSpace(s)
	}
	s = strings.TrimSuffix(s, "```")
	return strings.TrimSpace(s)
}
