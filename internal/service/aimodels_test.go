package service

import (
	"errors"
	"testing"

	"github.com/Chen-kaiyuan/Litmus/internal/ai"
)

func TestAIRuntimeResolveUsesLegacyDefault(t *testing.T) {
	provider := ai.NewMock([]string{"ok"})
	rt := AIRuntime{Provider: provider, Type: ai.TypeMock, Model: "legacy-model", DefaultVision: true}

	got, err := rt.Resolve(0)
	if err != nil {
		t.Fatalf("Resolve(0) 失败: %v", err)
	}
	if got.Provider != provider || got.Type != ai.TypeMock || got.Model != "legacy-model" || !got.Vision || !got.Enabled {
		t.Fatalf("旧默认运行时解析结果异常: %+v", got)
	}
}

func TestAIRuntimeResolveSelectsRegistryModels(t *testing.T) {
	legacy := ai.NewMock([]string{"legacy"})
	selected := ai.NewMock([]string{"selected"})
	rt := AIRuntime{
		Provider: legacy, Type: ai.TypeMock, Model: "legacy-model",
		DefaultModelID: 7,
		Models: map[int64]AIModelRuntime{
			7: {ID: 7, DisplayName: "默认业务模型", Provider: selected, Type: "openai-chat", Model: "gpt-test", Vision: true, Enabled: true},
		},
	}

	for _, tc := range []struct {
		name string
		id   int64
	}{
		{name: "默认模型", id: 0},
		{name: "显式选择", id: 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := rt.Resolve(tc.id)
			if err != nil {
				t.Fatalf("Resolve(%d) 失败: %v", tc.id, err)
			}
			if got.ID != 7 || got.DisplayName != "默认业务模型" || got.Provider != selected ||
				got.Type != "openai-chat" || got.Model != "gpt-test" || !got.Vision || !got.Enabled {
				t.Fatalf("注册模型解析结果异常: %+v", got)
			}
		})
	}
}

func TestAIRuntimeResolveRejectsDisabledModel(t *testing.T) {
	rt := AIRuntime{Models: map[int64]AIModelRuntime{7: {Enabled: false}}}
	if _, err := rt.Resolve(7); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("err=%v, want ErrInvalidArgument", err)
	}
}

func TestAIRuntimeResolveRejectsUnavailableModel(t *testing.T) {
	for _, tc := range []struct {
		name string
		rt   AIRuntime
	}{
		{name: "不存在", rt: AIRuntime{}},
		{name: "Provider 为空", rt: AIRuntime{Models: map[int64]AIModelRuntime{7: {Enabled: true}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.rt.Resolve(7); !errors.Is(err, ErrInvalidArgument) {
				t.Fatalf("err=%v, want ErrInvalidArgument", err)
			}
		})
	}
}
