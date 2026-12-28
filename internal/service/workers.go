package service

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
	"gorm.io/gorm"
)

type WorkerService struct {
	db  *gorm.DB
	now func() time.Time
}

func NewWorkerService(db *gorm.DB) *WorkerService { return &WorkerService{db: db, now: time.Now} }

type CreateWorkerInput struct {
	ProjectID int64    `json:"project_id"`
	Name      string   `json:"name"`
	Labels    []string `json:"labels"`
	AgentIDs  []int64  `json:"agent_ids"`
}

type WorkerView struct {
	store.Worker
	RegistrationToken string            `json:"registration_token,omitempty"`
	EnvironmentInfo   map[string]string `json:"environment_info"`
	Capabilities      []string          `json:"capabilities"`
	Labels            []string          `json:"labels"`
	AgentIDs          []int64           `json:"agent_ids"`
}

type WorkerRegistrationInput struct {
	Hostname        string            `json:"hostname"`
	Version         string            `json:"version"`
	EnvironmentInfo map[string]string `json:"environment_info"`
	Capabilities    []string          `json:"capabilities"`
	CallbackURL     string            `json:"callback_url"`
}

type WorkerHeartbeatInput struct {
	RunningTasks int    `json:"running_tasks"`
	WaitingTasks int    `json:"waiting_tasks"`
	Status       string `json:"status"`
	Version      string `json:"version"`
}

func (s *WorkerService) CreateWorker(actor *Identity, in CreateWorkerInput) (*WorkerView, error) {
	if err := authorizeProjectResource(s.db, actor, in.ProjectID, ResEnvs, ScopeWrite); err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Name) == "" {
		return nil, fmt.Errorf("%w: worker name required", ErrInvalidArgument)
	}
	if err := s.validateAgentIDs(in.ProjectID, in.AgentIDs); err != nil {
		return nil, err
	}
	token, hash, err := workerToken()
	if err != nil {
		return nil, err
	}
	worker := store.Worker{ProjectID: in.ProjectID, Name: strings.TrimSpace(in.Name), LabelsJSON: string(vaultJSON(cleanStrings(in.Labels))), AgentIDsJSON: string(vaultJSON(in.AgentIDs)), RegistrationTokenHash: hash, Enabled: true, Status: "pending", UpgradeStatus: "idle", EnvironmentInfoJSON: "{}", CapabilitiesJSON: "[]", CreatedBy: actor.UserID}
	if err := s.db.Create(&worker).Error; err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return nil, fmt.Errorf("%w: worker name already exists", ErrConflict)
		}
		return nil, err
	}
	if err := s.audit(actor, worker.ProjectID, "worker.created", worker.ID, map[string]any{"labels": cleanStrings(in.Labels), "agent_ids": in.AgentIDs}); err != nil {
		return nil, err
	}
	view := workerView(worker)
	view.RegistrationToken = token
	return view, nil
}

func (s *WorkerService) RegisterWorker(token string, in WorkerRegistrationInput) (*WorkerView, error) {
	worker, err := s.workerByToken(token)
	if err != nil {
		return nil, err
	}
	if !worker.Enabled {
		return nil, fmt.Errorf("%w: worker disabled", ErrConflict)
	}
	if in.CallbackURL != "" {
		parsed, parseErr := url.Parse(in.CallbackURL)
		if parseErr != nil || parsed.Hostname() == "" || parsed.User != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") {
			return nil, fmt.Errorf("%w: invalid callback URL", ErrInvalidArgument)
		}
	}
	now := s.timestamp()
	updates := map[string]any{"hostname": strings.TrimSpace(in.Hostname), "version": strings.TrimSpace(in.Version), "environment_info_json": string(vaultJSON(in.EnvironmentInfo)), "capabilities_json": string(vaultJSON(cleanStrings(in.Capabilities))), "callback_url": in.CallbackURL, "status": "online", "last_heartbeat_at": now, "updated_at": now}
	if in.EnvironmentInfo == nil {
		updates["environment_info_json"] = "{}"
	}
	if in.Capabilities == nil {
		updates["capabilities_json"] = "[]"
	}
	if err := s.db.Model(&store.Worker{}).Where("id = ?", worker.ID).Updates(updates).Error; err != nil {
		return nil, err
	}
	if err := s.audit(nil, worker.ProjectID, "worker.registered", worker.ID, map[string]any{"hostname": in.Hostname, "version": in.Version}); err != nil {
		return nil, err
	}
	return s.workerByID(worker.ID)
}

func (s *WorkerService) RotateWorkerToken(actor *Identity, id int64) (*WorkerView, error) {
	worker, err := s.workerByID(id)
	if err != nil {
		return nil, err
	}
	if err := authorizeProjectResource(s.db, actor, worker.ProjectID, ResEnvs, ScopeWrite); err != nil {
		return nil, err
	}
	token, hash, err := workerToken()
	if err != nil {
		return nil, err
	}
	if err := s.db.Model(&store.Worker{}).Where("id = ?", id).Updates(map[string]any{"registration_token_hash": hash, "updated_at": s.timestamp()}).Error; err != nil {
		return nil, err
	}
	if err := s.audit(actor, worker.ProjectID, "worker.token_rotated", id, map[string]any{}); err != nil {
		return nil, err
	}
	view, err := s.workerByID(id)
	if err != nil {
		return nil, err
	}
	view.RegistrationToken = token
	return view, nil
}

func (s *WorkerService) HeartbeatWorker(token string, in WorkerHeartbeatInput) (*WorkerView, error) {
	worker, err := s.workerByToken(token)
	if err != nil {
		return nil, err
	}
	if !worker.Enabled {
		return nil, fmt.Errorf("%w: worker disabled", ErrConflict)
	}
	if in.RunningTasks < 0 || in.WaitingTasks < 0 {
		return nil, fmt.Errorf("%w: negative task count", ErrInvalidArgument)
	}
	if in.Status == "" {
		in.Status = "online"
	}
	if in.Status != "online" && in.Status != "idle" && in.Status != "executing" {
		return nil, fmt.Errorf("%w: invalid heartbeat status", ErrInvalidArgument)
	}
	now := s.timestamp()
	updates := map[string]any{"status": in.Status, "running_tasks": in.RunningTasks, "waiting_tasks": in.WaitingTasks, "last_heartbeat_at": now, "updated_at": now}
	if in.Version != "" {
		updates["version"] = in.Version
	}
	upgradeCompleted := worker.UpgradeStatus == "rolling" && worker.UpgradeTargetVersion != "" && in.Version == worker.UpgradeTargetVersion
	if upgradeCompleted {
		updates["upgrade_status"] = "completed"
	}
	if err := s.db.Model(&store.Worker{}).Where("id = ?", worker.ID).Updates(updates).Error; err != nil {
		return nil, err
	}
	if err := s.audit(nil, worker.ProjectID, "worker.heartbeat", worker.ID, map[string]any{"status": in.Status, "running_tasks": in.RunningTasks, "waiting_tasks": in.WaitingTasks}); err != nil {
		return nil, err
	}
	if upgradeCompleted {
		if err := s.audit(nil, worker.ProjectID, "worker.upgrade_completed", worker.ID, map[string]any{"version": in.Version}); err != nil {
			return nil, err
		}
	}
	_ = NewWatchPlanService(s.db).StartNextWorker(worker.ID)
	return s.workerByID(worker.ID)
}

func (s *WorkerService) ListWorkers(actor *Identity, projectID int64) ([]WorkerView, error) {
	if err := authorizeProjectResource(s.db, actor, projectID, ResEnvs, ScopeRead); err != nil {
		return nil, err
	}
	if err := s.markOffline(); err != nil {
		return nil, err
	}
	var rows []store.Worker
	if err := s.db.Where("project_id = ?", projectID).Order("created_at DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	views := make([]WorkerView, 0, len(rows))
	for _, row := range rows {
		views = append(views, *workerView(row))
	}
	return views, nil
}

func (s *WorkerService) GetWorker(actor *Identity, id int64) (*WorkerView, error) {
	if err := s.markOffline(); err != nil {
		return nil, err
	}
	worker, err := s.workerByID(id)
	if err != nil {
		return nil, err
	}
	if err := authorizeProjectResource(s.db, actor, worker.ProjectID, ResEnvs, ScopeRead); err != nil {
		return nil, err
	}
	return worker, nil
}

func (s *WorkerService) SetWorkerEnabled(actor *Identity, id int64, enabled bool) (*WorkerView, error) {
	worker, err := s.workerByID(id)
	if err != nil {
		return nil, err
	}
	if err := authorizeProjectResource(s.db, actor, worker.ProjectID, ResEnvs, ScopeWrite); err != nil {
		return nil, err
	}
	status := "stopped"
	action := "worker.stopped"
	if enabled {
		status, action = "offline", "worker.started"
	}
	if err := s.db.Model(&store.Worker{}).Where("id = ?", id).Updates(map[string]any{"enabled": enabled, "status": status, "updated_at": s.timestamp()}).Error; err != nil {
		return nil, err
	}
	if err := s.audit(actor, worker.ProjectID, action, id, map[string]any{"enabled": enabled}); err != nil {
		return nil, err
	}
	return s.workerByID(id)
}

func (s *WorkerService) StartWorkerUpgrade(actor *Identity, id int64, targetVersion string) (*WorkerView, error) {
	worker, err := s.workerByID(id)
	if err != nil {
		return nil, err
	}
	if err := authorizeProjectResource(s.db, actor, worker.ProjectID, ResEnvs, ScopeWrite); err != nil {
		return nil, err
	}
	if !worker.Enabled {
		return nil, fmt.Errorf("%w: worker disabled", ErrConflict)
	}
	if strings.TrimSpace(targetVersion) == "" || targetVersion == worker.Version {
		return nil, fmt.Errorf("%w: target version must differ", ErrInvalidArgument)
	}
	if err := s.db.Model(&store.Worker{}).Where("id = ?", id).Updates(map[string]any{"upgrade_status": "rolling", "upgrade_target_version": targetVersion, "updated_at": s.timestamp()}).Error; err != nil {
		return nil, err
	}
	if err := s.audit(actor, worker.ProjectID, "worker.upgrade_started", id, map[string]any{"target_version": targetVersion}); err != nil {
		return nil, err
	}
	return s.workerByID(id)
}

func (s *WorkerService) ListAvailableWorkers(actor *Identity, projectID, agentID int64, labels []string) ([]WorkerView, error) {
	workers, err := s.ListWorkers(actor, projectID)
	if err != nil {
		return nil, err
	}
	required := map[string]bool{}
	for _, label := range cleanStrings(labels) {
		required[label] = true
	}
	result := []WorkerView{}
	for _, worker := range workers {
		if !worker.Enabled || worker.Status == "offline" || worker.Status == "stopped" || worker.Status == "pending" {
			continue
		}
		if agentID != 0 && len(worker.AgentIDs) > 0 && !workerHasAgent(worker, agentID) {
			continue
		}
		owned := map[string]bool{}
		for _, label := range worker.Labels {
			owned[label] = true
		}
		matched := true
		for label := range required {
			if !owned[label] {
				matched = false
				break
			}
		}
		if matched {
			result = append(result, worker)
		}
	}
	return result, nil
}

func (s *WorkerService) validateAgentIDs(projectID int64, ids []int64) error {
	for _, id := range ids {
		var count int64
		if err := s.db.Model(&store.Agent{}).Where("id = ? AND project_id = ? AND enabled = ?", id, projectID, true).Count(&count).Error; err != nil {
			return err
		}
		if count == 0 {
			return fmt.Errorf("%w: worker agent not in project or disabled", ErrInvalidArgument)
		}
	}
	return nil
}

func (s *WorkerService) workerByToken(token string) (*store.Worker, error) {
	if token == "" {
		return nil, ErrUnauthenticated
	}
	hash := workerTokenHash(token)
	var worker store.Worker
	if err := s.db.Where("registration_token_hash = ?", hash).First(&worker).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrUnauthenticated
		}
		return nil, err
	}
	return &worker, nil
}

func (s *WorkerService) workerByID(id int64) (*WorkerView, error) {
	var worker store.Worker
	if err := s.db.First(&worker, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return workerView(worker), nil
}

func (s *WorkerService) markOffline() error {
	cutoff := s.timestamp().Add(-90 * time.Second)
	return s.db.Model(&store.Worker{}).Where("enabled = ? AND last_heartbeat_at IS NOT NULL AND last_heartbeat_at < ? AND status NOT IN ?", true, cutoff, []string{"offline", "stopped"}).Updates(map[string]any{"status": "offline", "updated_at": s.timestamp()}).Error
}

func (s *WorkerService) audit(actor *Identity, projectID int64, action string, workerID int64, details map[string]any) error {
	return NewVaultService(s.db, nil).audit(actor, projectID, action, "worker", workerID, "", details)
}

func (s *WorkerService) timestamp() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func workerView(worker store.Worker) *WorkerView {
	view := &WorkerView{Worker: worker, EnvironmentInfo: map[string]string{}, Capabilities: []string{}, Labels: []string{}, AgentIDs: []int64{}}
	_ = json.Unmarshal([]byte(worker.EnvironmentInfoJSON), &view.EnvironmentInfo)
	_ = json.Unmarshal([]byte(worker.CapabilitiesJSON), &view.Capabilities)
	_ = json.Unmarshal([]byte(worker.LabelsJSON), &view.Labels)
	_ = json.Unmarshal([]byte(worker.AgentIDsJSON), &view.AgentIDs)
	return view
}

func workerToken() (string, string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	return token, workerTokenHash(token), nil
}

func workerTokenHash(token string) string {
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:])
}

func cleanStrings(values []string) []string {
	result := []string{}
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" && !seen[value] {
			seen[value] = true
			result = append(result, value)
		}
	}
	return result
}

func workerHasAgent(worker WorkerView, agentID int64) bool {
	for _, id := range worker.AgentIDs {
		if id == agentID {
			return true
		}
	}
	return false
}
