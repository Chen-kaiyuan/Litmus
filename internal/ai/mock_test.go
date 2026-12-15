package ai

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestMockResponsesInOrder(t *testing.T) {
	m := NewMock([]string{"第一条", "第二条", "第三条"})
	want := []string{"第一条", "第二条", "第三条"}
	for i, w := range want {
		got, err := m.ChatCompletion(context.Background(), []Message{{Role: "user", Content: "生成计划"}})
		if err != nil {
			t.Fatalf("第 %d 次调用不应报错: %v", i+1, err)
		}
		if got != w {
			t.Errorf("第 %d 次响应 = %q, 期望 %q", i+1, got, w)
		}
	}
}

func TestMockResponsesCycleAfterExhaustion(t *testing.T) {
	m := NewMock([]string{"a", "b"})
	want := []string{"a", "b", "a", "b", "a"}
	for i, w := range want {
		got, err := m.ChatCompletion(context.Background(), nil)
		if err != nil {
			t.Fatalf("第 %d 次调用不应报错: %v", i+1, err)
		}
		if got != w {
			t.Errorf("第 %d 次响应 = %q, 期望 %q（耗尽后应从头循环）", i+1, got, w)
		}
	}
}

func TestMockErrorInjection(t *testing.T) {
	boom := errors.New("接口限流")
	m := NewMock([]string{"ok"}, boom)

	// 第 1 次返回注入错误
	if _, err := m.ChatCompletion(context.Background(), nil); !errors.Is(err, boom) {
		t.Errorf("第 1 次调用应返回注入错误, 实际: %v", err)
	}
	// 错误耗尽后回落到响应队列
	got, err := m.ChatCompletion(context.Background(), nil)
	if err != nil || got != "ok" {
		t.Errorf("错误耗尽后应返回 %q, 实际 (%q, %v)", "ok", got, err)
	}
	// 响应队列耗尽后循环
	got, err = m.ChatCompletion(context.Background(), nil)
	if err != nil || got != "ok" {
		t.Errorf("响应耗尽后应循环返回 %q, 实际 (%q, %v)", "ok", got, err)
	}
}

func TestMockNoResponsesConfigured(t *testing.T) {
	m := NewMock(nil)
	_, err := m.ChatCompletion(context.Background(), []Message{{Role: "user", Content: "hi"}})
	if err == nil {
		t.Fatal("未配置响应时应返回明确错误")
	}
	if !strings.Contains(err.Error(), "未配置响应") {
		t.Errorf("错误信息应说明未配置响应, 实际: %v", err)
	}
}

func TestMockRecordsCalls(t *testing.T) {
	m := NewMock([]string{"r1", "r2"})
	msgs := []Message{
		{Role: "system", Content: "你是资深测试架构师"},
		{Role: "user", Content: "PRD 全文"},
	}
	if _, err := m.ChatCompletion(context.Background(), msgs); err != nil {
		t.Fatalf("调用不应报错: %v", err)
	}
	msgs[1].Content = "被调用方修改也不影响快照"

	calls := m.Calls()
	if len(calls) != 1 {
		t.Fatalf("调用次数 = %d, 期望 1", len(calls))
	}
	if calls[0][0].Role != "system" || calls[0][0].Content != "你是资深测试架构师" {
		t.Errorf("第 1 条消息记录错误: %+v", calls[0][0])
	}
	if calls[0][1].Role != "user" || calls[0][1].Content != "PRD 全文" {
		t.Errorf("第 2 条消息记录错误（应为入参快照）: %+v", calls[0][1])
	}
}
