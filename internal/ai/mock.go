package ai

import (
	"context"
	"errors"
	"sync"
)

// Mock 队列式 Provider，供浏览器冒烟与流程测试使用。
//
// 调用次序语义：先按次序返回注入的 errors（耗尽后不循环），之后按次序返回
// 注入的 responses（耗尽后从头循环）；两者皆未配置时返回明确错误。
type Mock struct {
	mu        sync.Mutex
	responses []string
	errors    []error
	errIdx    int
	respIdx   int
	calls     [][]Message
}

// NewMock 构造 Mock；responses 按调用次序返回（耗尽后循环），errors 可选、
// 用于注入失败（按次序返回，耗尽后回落到 responses 队列）。
func NewMock(responses []string, errors ...error) *Mock {
	return &Mock{
		responses: responses,
		errors:    errors,
	}
}

// ChatCompletion 实现 Provider 接口。
func (m *Mock) ChatCompletion(_ context.Context, messages []Message) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	snapshot := make([]Message, len(messages))
	copy(snapshot, messages)
	m.calls = append(m.calls, snapshot)

	if m.errIdx < len(m.errors) {
		err := m.errors[m.errIdx]
		m.errIdx++
		return "", err
	}
	if len(m.responses) == 0 {
		return "", errors.New("mock provider 未配置响应（mock_responses 为空）")
	}
	resp := m.responses[m.respIdx%len(m.responses)]
	m.respIdx++
	return resp, nil
}

// Calls 返回历次调用收到的消息快照，供测试断言实际发往 Provider 的 prompt 内容。
func (m *Mock) Calls() [][]Message {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([][]Message, len(m.calls))
	copy(out, m.calls)
	return out
}
