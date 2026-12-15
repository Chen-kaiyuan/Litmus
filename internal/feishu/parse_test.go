package feishu

import (
	"errors"
	"testing"
)

func TestParseRef(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		want    DocumentRef
		wantErr bool
	}{
		// 合法：链接
		{"docx 链接", "https://example.feishu.cn/docx/doccNq7fDB", DocumentRef{Type: TypeDocx, Token: "doccNq7fDB"}, false},
		{"wiki 链接", "https://example.feishu.cn/wiki/wikcnW1Ab", DocumentRef{Type: TypeWiki, Token: "wikcnW1Ab"}, false},
		{"官方开放平台域名", "https://open.feishu.cn/docx/doccNq7fDB", DocumentRef{Type: TypeDocx, Token: "doccNq7fDB"}, false},
		{"查询参数容忍", "https://example.feishu.cn/wiki/wikcnW1Ab?from=from_copylink&suite=im", DocumentRef{Type: TypeWiki, Token: "wikcnW1Ab"}, false},
		{"多级路径容忍", "https://example.feishu.cn/docx/doccNq7fDB/extra/segments", DocumentRef{Type: TypeDocx, Token: "doccNq7fDB"}, false},
		{"尾部斜杠", "https://example.feishu.cn/docx/doccNq7fDB/", DocumentRef{Type: TypeDocx, Token: "doccNq7fDB"}, false},
		{"token 含 - _", "https://example.feishu.cn/docx/do-cnW1_ab", DocumentRef{Type: TypeDocx, Token: "do-cnW1_ab"}, false},
		// 合法：裸 token
		{"裸 token 默认 docx", "doccNq7fDB", DocumentRef{Type: TypeDocx, Token: "doccNq7fDB"}, false},
		{"裸 token 含 - _", "do-cnW1_ab", DocumentRef{Type: TypeDocx, Token: "do-cnW1_ab"}, false},
		{"首尾空白容忍", "  doccNq7fDB\n", DocumentRef{Type: TypeDocx, Token: "doccNq7fDB"}, false},
		// 非法
		{"空字符串", "", DocumentRef{}, true},
		{"纯空白", "   ", DocumentRef{}, true},
		{"含空格的裸输入", "not a token", DocumentRef{}, true},
		{"含点号的域名输入（无协议）", "example.feishu.cn/docx/abc", DocumentRef{}, true},
		{"未知类型段 sheets", "https://example.feishu.cn/sheets/shtcnW1", DocumentRef{}, true},
		{"旧版 docs 类型段", "https://example.feishu.cn/docs/doxcnW1", DocumentRef{}, true},
		{"docx 后无 token", "https://example.feishu.cn/docx/", DocumentRef{}, true},
		{"仅类型段 wiki", "https://example.feishu.cn/wiki", DocumentRef{}, true},
		{"仅域名", "https://example.feishu.cn/", DocumentRef{}, true},
		{"token 段含 URL 编码空格", "https://example.feishu.cn/docx/not%20valid", DocumentRef{}, true},
		{"token 段含中文", "https://example.feishu.cn/docx/文档", DocumentRef{}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseRef(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("输入 %q 应返回错误, 实际得到 %+v", tc.input, got)
				}
				if !errors.Is(err, ErrInvalidLink) {
					t.Errorf("错误类别应为 ErrInvalidLink, 实际: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("输入 %q 不应报错: %v", tc.input, err)
			}
			if got != tc.want {
				t.Errorf("解析结果 = %+v, 期望 %+v", got, tc.want)
			}
		})
	}
}
