package main

import (
	"context"
	"strings"

	"github.com/Chen-kaiyuan/Litmus/internal/ai"
	"github.com/Chen-kaiyuan/Litmus/internal/modelgateway"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
	"gorm.io/gorm"
)

type evaluationJudgeAI struct {
	gateway modelgateway.Gateway
	model   string
}

func (p *evaluationJudgeAI) ChatCompletion(ctx context.Context, messages []ai.Message) (string, error) {
	mapped := make([]modelgateway.Message, 0, len(messages))
	for _, message := range messages {
		mapped = append(mapped, modelgateway.Message{
			Role:    modelgateway.Role(message.Role),
			Content: []modelgateway.ContentPart{{Type: "text", Text: message.Content}},
		})
	}
	var output strings.Builder
	err := p.gateway.Stream(ctx, modelgateway.Request{Model: p.model, Messages: mapped, Temperature: 0}, func(event modelgateway.StreamEvent) error {
		if event.Type == modelgateway.StreamTextDelta {
			output.WriteString(event.Text)
		}
		return nil
	})
	return output.String(), err
}

// evaluationJudgeProvider 独立解析 judge 模型；凭据只留在 ModelGateway 内。
func evaluationJudgeProvider(db *gorm.DB, factory *modelgateway.Factory) service.JudgeResolver {
	return func(modelID int64) (ai.Provider, string, error) {
		gateway, err := factory.Resolve(modelID)
		if err != nil {
			return nil, "", err
		}
		var model store.AIModel
		if err := db.First(&model, modelID).Error; err != nil {
			return nil, "", err
		}
		return &evaluationJudgeAI{gateway: gateway, model: model.ModelID}, model.ModelID, nil
	}
}
