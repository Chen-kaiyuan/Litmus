package service

import (
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

type ExecutionEnvInput struct {
	ProjectID    int64
	Name         string
	EnvType      string
	Host         string
	Port         int
	Username     string
	Status       string
	ExecutorType string
	VaultRef     string
	Network      []string
	OnlineStatus string
}

type EnvUsage struct {
	AgentIDs   []int64 `json:"agent_ids"`
	PlanIDs    []int64 `json:"plan_ids"`
	CanArchive bool    `json:"can_archive"`
}

func normalizeExecutionEnvInput(in ExecutionEnvInput) (ExecutionEnvInput, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.EnvType = strings.TrimSpace(in.EnvType)
	in.ExecutorType = strings.TrimSpace(in.ExecutorType)
	if in.Name == "" || len([]rune(in.Name)) > 128 {
		return in, fmt.Errorf("%w: 环境名称非法", ErrInvalidArgument)
	}
	if map[string]bool{"ssh": true, "winrm": true, "browser": true, "mobile": true, "http": true}[in.EnvType] == false {
		return in, fmt.Errorf("%w: 环境类型非法", ErrInvalidArgument)
	}
	if in.ExecutorType == "" {
		in.ExecutorType = map[string]string{"ssh": "ssh", "winrm": "winrm", "browser": "playwright", "mobile": "appium", "http": "http"}[in.EnvType]
	}
	if map[string]bool{"ssh": true, "winrm": true, "playwright": true, "appium": true, "http": true}[in.ExecutorType] == false {
		return in, fmt.Errorf("%w: 执行器类型非法", ErrInvalidArgument)
	}
	if strings.ContainsAny(in.Host, "\r\n") || strings.Contains(in.Host, "@") || strings.Contains(in.Host, "://") || len(in.Host) > 512 {
		return in, fmt.Errorf("%w: Host 必须是裸主机地址，禁止 URL 或内嵌凭据", ErrInvalidArgument)
	}
	if in.Port < 0 || in.Port > 65535 {
		return in, fmt.Errorf("%w: 端口非法", ErrInvalidArgument)
	}
	if in.Status == "" {
		in.Status = "ready"
	}
	if map[string]bool{"ready": true, "offline": true, "error": true, "maintenance": true}[in.Status] == false {
		return in, fmt.Errorf("%w: 环境状态非法", ErrInvalidArgument)
	}
	if in.OnlineStatus == "" {
		in.OnlineStatus = "unknown"
	}
	if map[string]bool{"online": true, "offline": true, "unknown": true}[in.OnlineStatus] == false {
		return in, fmt.Errorf("%w: 在线状态非法", ErrInvalidArgument)
	}
	if len(in.VaultRef) > 512 || strings.ContainsAny(in.VaultRef, "\r\n") {
		return in, fmt.Errorf("%w: Vault 引用非法", ErrInvalidArgument)
	}
	if len([]rune(in.Username)) > 128 {
		return in, fmt.Errorf("%w: 用户名过长", ErrInvalidArgument)
	}
	for i, host := range in.Network {
		host = strings.TrimSpace(host)
		if host == "" || len(host) > 253 || strings.ContainsAny(host, "\r\n") {
			return in, fmt.Errorf("%w: 网络白名单非法", ErrInvalidArgument)
		}
		in.Network[i] = host
	}
	return in, nil
}

func (s *AgentService) CreateEnv(actor *Identity, in ExecutionEnvInput) (*store.TestEnv, error) {
	if err := authorizeProjectResource(s.db, actor, in.ProjectID, ResPlans, ScopeWrite); err != nil {
		return nil, err
	}
	if _, err := loadAgentProject(s.db, in.ProjectID); err != nil {
		return nil, err
	}
	in, err := normalizeExecutionEnvInput(in)
	if err != nil {
		return nil, err
	}
	var count int64
	if err := s.db.Model(&store.TestEnv{}).Where("project_id = ? AND name = ?", in.ProjectID, in.Name).Count(&count).Error; err != nil {
		return nil, err
	}
	if count > 0 {
		return nil, fmt.Errorf("%w: 环境名称已存在", ErrConflict)
	}
	now := s.timestamp()
	env := store.TestEnv{ID: store.NewID(), ProjectID: in.ProjectID, Name: in.Name, EnvType: in.EnvType, Host: in.Host,
		Port: in.Port, Username: in.Username, Status: in.Status, ExecutorType: in.ExecutorType,
		VaultRef: in.VaultRef, Network: store.ScopeList(in.Network), OnlineStatus: in.OnlineStatus, CreatedBy: actor.UserID, CreatedAt: now}
	if err := s.db.Create(&env).Error; err != nil {
		return nil, err
	}
	return &env, nil
}

func (s *AgentService) loadEnv(actor *Identity, envID int64, scope string) (*store.TestEnv, error) {
	var env store.TestEnv
	if err := s.db.First(&env, envID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if _, err := loadAgentProject(s.db, env.ProjectID); err != nil {
		return nil, err
	}
	if err := authorizeProjectResource(s.db, actor, env.ProjectID, ResPlans, scope); err != nil {
		return nil, err
	}
	return &env, nil
}

func (s *AgentService) UpdateEnv(actor *Identity, envID int64, in ExecutionEnvInput) (*store.TestEnv, error) {
	env, err := s.loadEnv(actor, envID, ScopeWrite)
	if err != nil {
		return nil, err
	}
	if in.ProjectID == 0 {
		in.ProjectID = env.ProjectID
	}
	if in.ProjectID != env.ProjectID {
		return nil, ErrNotFound
	}
	in, err = normalizeExecutionEnvInput(in)
	if err != nil {
		return nil, err
	}
	var count int64
	if err := s.db.Model(&store.TestEnv{}).Where("project_id = ? AND name = ? AND id <> ?", env.ProjectID, in.Name, env.ID).Count(&count).Error; err != nil {
		return nil, err
	}
	if count > 0 {
		return nil, fmt.Errorf("%w: 环境名称已存在", ErrConflict)
	}
	updates := map[string]any{"name": in.Name, "env_type": in.EnvType, "host": in.Host, "port": in.Port,
		"username": in.Username, "status": in.Status, "executor_type": in.ExecutorType, "vault_ref": in.VaultRef, "network": store.ScopeList(in.Network), "online_status": in.OnlineStatus}
	if err := s.db.Model(&store.TestEnv{}).Where("id = ? AND project_id = ?", env.ID, env.ProjectID).Updates(updates).Error; err != nil {
		return nil, err
	}
	return s.loadEnv(actor, envID, ScopeWrite)
}

func (s *AgentService) ListEnvs(actor *Identity, projectID int64) ([]store.TestEnv, error) {
	if err := authorizeProjectResource(s.db, actor, projectID, ResPlans, ScopeRead); err != nil {
		return nil, err
	}
	if _, err := loadAgentProject(s.db, projectID); err != nil {
		return nil, err
	}
	var rows []store.TestEnv
	if err := s.db.Where("project_id = ?", projectID).Order("id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *AgentService) SetEnvArchived(actor *Identity, envID int64, archived bool) (*store.TestEnv, error) {
	env, err := s.loadEnv(actor, envID, ScopeWrite)
	if err != nil {
		return nil, err
	}
	if env.Archived == archived {
		return nil, fmt.Errorf("%w: 环境已处于目标归档状态", ErrConflict)
	}
	if err := s.db.Transaction(func(tx *gorm.DB) error {
		var locked store.TestEnv
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&locked, envID).Error; err != nil {
			return err
		}
		return tx.Model(&store.TestEnv{}).Where("id = ?", envID).Update("archived", archived).Error
	}); err != nil {
		return nil, err
	}
	return s.loadEnv(actor, envID, ScopeWrite)
}

func (s *AgentService) GetEnvUsage(actor *Identity, envID int64) (*EnvUsage, error) {
	env, err := s.loadEnv(actor, envID, ScopeRead)
	if err != nil {
		return nil, err
	}
	usage := &EnvUsage{AgentIDs: []int64{}, PlanIDs: []int64{}}
	if err := s.db.Model(&store.AgentSession{}).Distinct("agent_id").Where("project_id = ? AND test_env_id = ?", env.ProjectID, env.ID).Order("agent_id").Scan(&usage.AgentIDs).Error; err != nil {
		return nil, err
	}
	if err := s.db.Model(&store.TestPlan{}).Distinct("id").Where("project_id = ? AND test_env_id = ?", env.ProjectID, env.ID).Order("id").Scan(&usage.PlanIDs).Error; err != nil {
		return nil, err
	}
	usage.CanArchive = len(usage.AgentIDs) == 0 && len(usage.PlanIDs) == 0
	return usage, nil
}
