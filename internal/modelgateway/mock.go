package modelgateway

import (
	"context"
	"errors"
	"sync"
)

type Mock struct {
	mu       sync.Mutex
	scripts  []Script
	next     int
	requests []Request
}

func NewMock(scripts []Script) *Mock {
	cloned := cloneSlice(scripts)
	for i, script := range scripts {
		cloned[i] = cloneScript(script)
	}
	return &Mock{scripts: cloned}
}

func (m *Mock) Stream(ctx context.Context, req Request, emit func(StreamEvent) error) error {
	if err := req.Validate(); err != nil {
		return err
	}
	if emit == nil {
		return errors.New("modelgateway: nil emit callback")
	}
	m.mu.Lock()
	if m.next >= len(m.scripts) {
		m.mu.Unlock()
		return errors.New("modelgateway: mock script exhausted")
	}
	script := m.scripts[m.next]
	m.next++
	m.requests = append(m.requests, cloneRequest(req))
	m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	for _, event := range script.Events {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := event.Validate(); err != nil {
			return err
		}
		if err := emit(cloneStreamEvent(event)); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return script.Err
}

func (m *Mock) Requests() []Request {
	m.mu.Lock()
	defer m.mu.Unlock()
	cloned := cloneSlice(m.requests)
	for i, request := range m.requests {
		cloned[i] = cloneRequest(request)
	}
	return cloned
}

func cloneScript(script Script) Script {
	cloned := Script{Err: script.Err, Events: cloneSlice(script.Events)}
	for i, event := range script.Events {
		cloned.Events[i] = cloneStreamEvent(event)
	}
	return cloned
}

func cloneStreamEvent(event StreamEvent) StreamEvent {
	cloned := event
	if event.ToolCall != nil {
		toolCall := *event.ToolCall
		toolCall.Arguments = cloneBytes(event.ToolCall.Arguments)
		cloned.ToolCall = &toolCall
	}
	if event.Usage != nil {
		usage := *event.Usage
		cloned.Usage = &usage
	}
	return cloned
}

func cloneRequest(request Request) Request {
	cloned := request
	cloned.Messages = cloneSlice(request.Messages)
	for i, message := range request.Messages {
		cloned.Messages[i].Content = cloneSlice(message.Content)
		for j, part := range message.Content {
			cloned.Messages[i].Content[j].Data = cloneBytes(part.Data)
		}
		cloned.Messages[i].ToolCalls = cloneSlice(message.ToolCalls)
		for j, toolCall := range message.ToolCalls {
			cloned.Messages[i].ToolCalls[j].Arguments = cloneBytes(toolCall.Arguments)
		}
		if message.ToolResult != nil {
			toolResult := *message.ToolResult
			cloned.Messages[i].ToolResult = &toolResult
		}
	}
	cloned.Tools = cloneSlice(request.Tools)
	for i, tool := range request.Tools {
		cloned.Tools[i].InputSchema = cloneBytes(tool.InputSchema)
	}
	return cloned
}

func cloneSlice[T any](values []T) []T {
	if values == nil {
		return nil
	}
	cloned := make([]T, len(values))
	copy(cloned, values)
	return cloned
}

func cloneBytes(value []byte) []byte {
	if value == nil {
		return nil
	}
	cloned := make([]byte, len(value))
	copy(cloned, value)
	return cloned
}
