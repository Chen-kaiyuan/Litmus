// PRD 来源：AI 生成会话的输入来源抽象（M2-2 定义，M2-3 生成会话流程消费）。
// 放在 service 层而非 internal/feishu 的原因：来源是生成域的领域概念，
// feishu/upload/text 三者中仅 feishu 依赖飞书客户端，upload/text 的内容直通属 API 层职责。
package service

import "fmt"

// PRDSource PRD 来源类型。
type PRDSource string

// PRD 来源常量（与 ai_generation_sessions.prd_source 的取值一致）。
const (
	// PRDSourceFeishu 飞书文档链接（后端直调飞书开放 API 读取，见 internal/feishu）
	PRDSourceFeishu PRDSource = "feishu"
	// PRDSourceUpload 本地文件上传（MD/TXT，内容直通）
	PRDSourceUpload PRDSource = "upload"
	// PRDSourceText 纯文本粘贴（内容直通）
	PRDSourceText PRDSource = "text"
	// PRDSourceNone 无 PRD，仅使用 Figma 设计快照
	PRDSourceNone PRDSource = "none"
)

// ValidatePRDSource 校验来源字符串并返回对应常量；非法取值返回明确错误。
func ValidatePRDSource(s string) (PRDSource, error) {
	switch PRDSource(s) {
	case PRDSourceFeishu, PRDSourceUpload, PRDSourceText:
		return PRDSource(s), nil
	default:
		return "", fmt.Errorf("不支持的 PRD 来源 %q（可选 feishu/upload/text）", s)
	}
}
