package service

import "testing"

func TestValidatePRDSource(t *testing.T) {
	for _, s := range []string{"feishu", "upload", "text"} {
		got, err := ValidatePRDSource(s)
		if err != nil {
			t.Errorf("合法来源 %q 不应报错: %v", s, err)
			continue
		}
		if got != PRDSource(s) {
			t.Errorf("来源 %q 解析结果 = %q, 期望原值", s, got)
		}
	}

	for _, s := range []string{"", "link", "FEISHU", "飞书", "feishu "} {
		if _, err := ValidatePRDSource(s); err == nil {
			t.Errorf("非法来源 %q 应返回错误", s)
		}
	}
}
