package feishu

import (
	"fmt"
	"net/url"
	"strings"
)

// 文档来源类型常量。
const (
	// TypeDocx 飞书文档（token 即 document_id）
	TypeDocx = "docx"
	// TypeWiki 飞书知识库节点（token 为 node token，需再调 get_node 解析）
	TypeWiki = "wiki"
)

// DocumentRef 解析后的文档引用。
type DocumentRef struct {
	// Type 来源类型：docx | wiki
	Type string
	// Token docx 时为 document_id；wiki 时为节点 token（待解析出 obj_token）
	Token string
}

// ParseRef 解析飞书文档链接或裸 token：
//   - https://<域名>/docx/<token>
//   - https://<域名>/wiki/<token>
//   - 裸 token（默认按 docx 文档处理）
//
// 查询参数与 token 段之后的额外路径段被容忍（忽略）；域名不限定（官方/企业自建均可）。
// 其余输入（未知类型段、缺 token、非 token 字符等）返回 ErrInvalidLink。
func ParseRef(input string) (DocumentRef, error) {
	s := strings.TrimSpace(input)
	if s == "" {
		return DocumentRef{}, fmt.Errorf("%w: 输入为空", ErrInvalidLink)
	}
	if strings.Contains(s, "://") {
		return parseURL(s)
	}
	if validToken(s) {
		return DocumentRef{Type: TypeDocx, Token: s}, nil
	}
	return DocumentRef{}, fmt.Errorf("%w: %q 不是合法的飞书文档 token", ErrInvalidLink, s)
}

// parseURL 解析 URL 形态的输入：取 path 的前两段（类型段 + token 段）。
func parseURL(s string) (DocumentRef, error) {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return DocumentRef{}, fmt.Errorf("%w: %q 不是合法 URL", ErrInvalidLink, s)
	}
	segments := splitPath(u.Path)
	if len(segments) < 2 || (segments[0] != TypeDocx && segments[0] != TypeWiki) {
		return DocumentRef{}, fmt.Errorf("%w: %q 路径 %q 缺少 docx/wiki 类型段", ErrInvalidLink, s, u.Path)
	}
	token := segments[1]
	if !validToken(token) {
		return DocumentRef{}, fmt.Errorf("%w: %q 的 token 段含非法字符", ErrInvalidLink, s)
	}
	return DocumentRef{Type: segments[0], Token: token}, nil
}

// splitPath 按 "/" 切分路径并过滤空段。
func splitPath(p string) []string {
	parts := strings.Split(p, "/")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

// validToken 校验 token 形态：非空且仅含字母数字与 - _（飞书 token 字符集）。
func validToken(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}
