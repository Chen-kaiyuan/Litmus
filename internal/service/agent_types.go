package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"gorm.io/gorm"
)

type ToolPolicy string

const (
	PolicyAllow ToolPolicy = "allow"
	PolicyAsk   ToolPolicy = "ask"
	PolicyDeny  ToolPolicy = "deny"
)

// AgentVersionInput 是不可变版本的发布输入，供后续 Run 与审批流程复用。
type AgentVersionInput struct {
	SystemPrompt           string
	ModelID                int64
	ToolPolicies           map[string]ToolPolicy
	MaxSteps               int
	MaxInputTokens         int
	MaxOutputTokens        int
	ApprovalTimeoutSeconds int
}

type AgentInput struct {
	ProjectID   int64
	Name        string
	Description string
	Version     AgentVersionInput
}

// AgentService 只插入新版本，不提供 AgentVersion 更新或删除路径。
type AgentService struct {
	db  *gorm.DB
	now func() time.Time
}

func NewAgentService(db *gorm.DB) *AgentService {
	return &AgentService{db: db, now: time.Now}
}

// CanonicalArguments 只接受单个 JSON object，以 UseNumber 保留数字字面量，
// 通过 json.Marshal 规范化 key 顺序，并返回小写 SHA-256。
func CanonicalArguments(raw json.RawMessage) (json.RawMessage, string, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, "", fmt.Errorf("%w: 工具参数不是有效 JSON", ErrInvalidArgument)
	}
	if _, ok := value.(map[string]any); !ok {
		return nil, "", fmt.Errorf("%w: 工具参数必须是 JSON object", ErrInvalidArgument)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, "", fmt.Errorf("%w: 工具参数不得包含尾随数据", ErrInvalidArgument)
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return nil, "", fmt.Errorf("规范化工具参数: %w", err)
	}
	digest := sha256.Sum256(canonical)
	return json.RawMessage(canonical), hex.EncodeToString(digest[:]), nil
}
