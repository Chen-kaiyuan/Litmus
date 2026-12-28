package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Chen-kaiyuan/Litmus/internal/store"
	"gorm.io/gorm"
)

var watchActiveStatuses = []string{"starting", "running", "precheck", "fixing", "retesting", "publishing"}

type WatchPlanInput struct {
	ProjectID      int64    `json:"project_id,string"`
	AgentID        int64    `json:"agent_id,string"`
	TestEnvID      int64    `json:"test_env_id,string"`
	Name           string   `json:"name"`
	TriggerType    string   `json:"trigger_type"`
	ScheduleType   string   `json:"schedule_type"`
	CronExpression string   `json:"cron_expression"`
	Timezone       string   `json:"timezone"`
	WindowStart    string   `json:"window_start"`
	WindowEnd      string   `json:"window_end"`
	WorkerLabels   []string `json:"worker_labels"`
	QualityGate    bool     `json:"quality_gate"`
	Enabled        *bool    `json:"enabled"`
}
type WatchPlanView struct {
	store.WatchPlan
	WorkerLabels []string `json:"worker_labels"`
}
type WatchTriggerInput struct {
	TriggerType string          `json:"trigger_type"`
	EventKey    string          `json:"event_key"`
	Input       json.RawMessage `json:"input"`
}
type WatchCompleteInput struct {
	Success      bool            `json:"success"`
	ErrorMessage string          `json:"error_message"`
	Evidence     json.RawMessage `json:"evidence"`
}
type WatchAdvanceInput struct {
	Phase            string          `json:"phase"`
	Success          bool            `json:"success"`
	CandidateVersion int             `json:"candidate_version"`
	ErrorMessage     string          `json:"error_message"`
	Evidence         json.RawMessage `json:"evidence"`
}
type WatchRunView struct {
	store.WatchRun
	AgentRunID *string           `json:"agent_run_id"`
	Input      json.RawMessage   `json:"input"`
	Evidence   []json.RawMessage `json:"evidence"`
}

type WatchPlanService struct {
	db       *gorm.DB
	sessions *AgentSessionService
	runs     *AgentRunService
	agents   *AgentService
	workers  *WorkerService
	now      func() time.Time
}

func NewWatchPlanService(db *gorm.DB) *WatchPlanService {
	return &WatchPlanService{db: db, sessions: NewAgentSessionService(db), runs: NewAgentRunService(db), agents: NewAgentService(db), workers: NewWorkerService(db), now: func() time.Time { return time.Now().UTC() }}
}
func (s *WatchPlanService) authorize(actor *Identity, projectID int64) error {
	if actor == nil {
		return ErrUnauthenticated
	}
	return authorizeProjectResource(s.db, actor, projectID, ResCases, ScopeWrite)
}
func (s *WatchPlanService) getPlan(projectID, id int64) (*store.WatchPlan, error) {
	var plan store.WatchPlan
	query := s.db.Where("id = ?", id)
	if projectID > 0 {
		query = query.Where("project_id = ?", projectID)
	}
	if err := query.First(&plan).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &plan, nil
}
func planView(plan store.WatchPlan) *WatchPlanView {
	labels := []string{}
	_ = json.Unmarshal([]byte(plan.WorkerLabelsJSON), &labels)
	return &WatchPlanView{WatchPlan: plan, WorkerLabels: labels}
}
func runView(run store.WatchRun) *WatchRunView {
	input := json.RawMessage(`{}`)
	if json.Valid([]byte(run.InputJSON)) {
		input = json.RawMessage(run.InputJSON)
	}
	evidence := []json.RawMessage{}
	_ = json.Unmarshal([]byte(run.EvidenceJSON), &evidence)
	view := &WatchRunView{WatchRun: run, Input: input, Evidence: evidence}
	if run.AgentRunID != nil {
		value := strconv.FormatInt(*run.AgentRunID, 10)
		view.AgentRunID = &value
	}
	return view
}
func (s *WatchPlanService) validatePlan(actor *Identity, in WatchPlanInput) (*store.Agent, *time.Time, error) {
	if err := s.authorize(actor, in.ProjectID); err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(in.Name) == "" {
		return nil, nil, fmt.Errorf("%w: name 必填", ErrInvalidArgument)
	}
	var agent store.Agent
	if err := s.db.Where("id = ? AND project_id = ?", in.AgentID, in.ProjectID).First(&agent).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, err
	}
	if !agent.Enabled {
		return nil, nil, fmt.Errorf("%w: Agent 已停用", ErrConflict)
	}
	var env store.TestEnv
	if err := s.db.Where("id = ? AND project_id = ?", in.TestEnvID, in.ProjectID).First(&env).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, err
	}
	switch in.TriggerType {
	case "cron", "webhook", "file", "git_hook", "manual":
	default:
		return nil, nil, fmt.Errorf("%w: trigger_type", ErrInvalidArgument)
	}
	now := s.now()
	var next *time.Time
	switch in.ScheduleType {
	case "cron":
		schedule, err := parseCron(in.CronExpression, in.Timezone)
		if err != nil {
			return nil, nil, err
		}
		value := schedule.Next(now)
		next = &value
	case "fixed":
		start, err := time.Parse(time.RFC3339, in.WindowStart)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: window_start 必须为 RFC3339", ErrInvalidArgument)
		}
		end, err := time.Parse(time.RFC3339, in.WindowEnd)
		if err != nil || !end.After(start) {
			return nil, nil, fmt.Errorf("%w: window_end 必须晚于 window_start", ErrInvalidArgument)
		}
		if _, err := time.LoadLocation(in.Timezone); err != nil {
			return nil, nil, fmt.Errorf("%w: 无效时区", ErrInvalidArgument)
		}
		if now.Before(start) {
			next = &start
		}
	default:
		return nil, nil, fmt.Errorf("%w: schedule_type", ErrInvalidArgument)
	}
	return &agent, next, nil
}
func (s *WatchPlanService) Create(actor *Identity, in WatchPlanInput) (*WatchPlanView, error) {
	_, next, err := s.validatePlan(actor, in)
	if err != nil {
		return nil, err
	}
	labels, _ := json.Marshal(in.WorkerLabels)
	enabled := true
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	principal, err := PrincipalRefFromIdentity(actor)
	if err != nil {
		return nil, err
	}
	principalJSON, err := json.Marshal(principal)
	if err != nil {
		return nil, err
	}
	plan := store.WatchPlan{ProjectID: in.ProjectID, AgentID: in.AgentID, TestEnvID: in.TestEnvID, Name: strings.TrimSpace(in.Name), TriggerType: in.TriggerType, ScheduleType: in.ScheduleType, CronExpression: in.CronExpression, Timezone: in.Timezone, WindowStart: in.WindowStart, WindowEnd: in.WindowEnd, WorkerLabelsJSON: string(labels), QualityGate: in.QualityGate, Enabled: enabled, NextRunAt: next, CreatedBy: actor.UserID, CreatorPrincipalJSON: string(principalJSON)}
	if err := s.db.Create(&plan).Error; err != nil {
		if isUniqueViolation(err) {
			return nil, fmt.Errorf("%w: 同名值守计划已存在", ErrConflict)
		}
		return nil, err
	}
	return planView(plan), nil
}
func (s *WatchPlanService) Update(actor *Identity, id int64, in WatchPlanInput) (*WatchPlanView, error) {
	if in.ProjectID <= 0 {
		var existing store.WatchPlan
		if err := s.db.Where("id = ?", id).First(&existing).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, ErrNotFound
			}
			return nil, err
		}
		if err := s.authorize(actor, existing.ProjectID); err != nil {
			return nil, err
		}
		in.ProjectID = existing.ProjectID
	}
	plan, err := s.getPlan(in.ProjectID, id)
	if err != nil {
		return nil, err
	}
	_, next, err := s.validatePlan(actor, in)
	if err != nil {
		return nil, err
	}
	labels, _ := json.Marshal(in.WorkerLabels)
	enabled := plan.Enabled
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	values := map[string]any{"agent_id": in.AgentID, "test_env_id": in.TestEnvID, "name": strings.TrimSpace(in.Name), "trigger_type": in.TriggerType, "schedule_type": in.ScheduleType, "cron_expression": in.CronExpression, "timezone": in.Timezone, "window_start": in.WindowStart, "window_end": in.WindowEnd, "worker_labels_json": string(labels), "quality_gate": in.QualityGate, "enabled": enabled, "next_run_at": next, "updated_at": s.now()}
	if err := s.db.Model(&store.WatchPlan{}).Where("id = ?", id).Updates(values).Error; err != nil {
		return nil, classifyWatchWriteError(err)
	}
	plan, err = s.getPlan(in.ProjectID, id)
	if err != nil {
		return nil, err
	}
	return planView(*plan), nil
}
func classifyWatchWriteError(err error) error {
	if isUniqueViolation(err) {
		return fmt.Errorf("%w: 同名值守计划已存在", ErrConflict)
	}
	return err
}
func (s *WatchPlanService) Get(actor *Identity, projectID, id int64) (*WatchPlanView, error) {
	if err := s.authorize(actor, projectID); err != nil {
		return nil, err
	}
	plan, err := s.getPlan(projectID, id)
	if err != nil {
		return nil, err
	}
	return planView(*plan), nil
}
func (s *WatchPlanService) List(actor *Identity, projectID int64) ([]WatchPlanView, error) {
	if err := s.authorize(actor, projectID); err != nil {
		return nil, err
	}
	var plans []store.WatchPlan
	if err := s.db.Where("project_id = ?", projectID).Order("created_at DESC").Find(&plans).Error; err != nil {
		return nil, err
	}
	result := make([]WatchPlanView, 0, len(plans))
	for _, plan := range plans {
		result = append(result, *planView(plan))
	}
	return result, nil
}
func (s *WatchPlanService) SetEnabled(actor *Identity, id int64, enabled bool) error {
	var plan store.WatchPlan
	if err := s.db.First(&plan, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNotFound
		}
		return err
	}
	if err := s.authorize(actor, plan.ProjectID); err != nil {
		return err
	}
	return s.db.Model(&store.WatchPlan{}).Where("id = ?", id).Updates(map[string]any{"enabled": enabled, "updated_at": s.now()}).Error
}

func (s *WatchPlanService) Delete(actor *Identity, id int64) error {
	plan, err := s.Get(actor, 0, id)
	if err != nil {
		return err
	}
	var active int64
	if err := s.db.Model(&store.WatchRun{}).Where("watch_plan_id = ? AND status IN ?", id, []string{"queued", "running", "precheck", "fixing", "retesting", "publishing"}).Count(&active).Error; err != nil {
		return err
	}
	if active != 0 {
		return fmt.Errorf("%w: 活跃值守运行期间不可删除计划", ErrConflict)
	}
	return s.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("watch_plan_id = ?", id).Delete(&store.WatchRun{}).Error; err != nil {
			return err
		}
		return tx.Where("id = ? AND project_id = ?", id, plan.ProjectID).Delete(&store.WatchPlan{}).Error
	})
}
func (s *WatchPlanService) Trigger(actor *Identity, planID int64, in WatchTriggerInput) (*WatchRunView, error) {
	var plan store.WatchPlan
	if err := s.db.First(&plan, planID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if err := s.authorize(actor, plan.ProjectID); err != nil {
		return nil, err
	}
	if !plan.Enabled {
		return nil, fmt.Errorf("%w: 值守计划已暂停", ErrConflict)
	}
	if in.TriggerType == "" {
		in.TriggerType = "manual"
	}
	switch in.TriggerType {
	case "manual", "cron", "webhook", "file", "git_hook":
	default:
		return nil, fmt.Errorf("%w: trigger_type", ErrInvalidArgument)
	}
	if in.EventKey == "" {
		in.EventKey = strconv.FormatInt(store.NewID(), 10)
	}
	var existing store.WatchRun
	if err := s.db.Where("watch_plan_id = ? AND event_key = ?", plan.ID, in.EventKey).First(&existing).Error; err == nil {
		return runView(existing), nil
	}
	input := []byte(`{}`)
	if len(in.Input) > 0 {
		if !json.Valid(in.Input) {
			return nil, fmt.Errorf("%w: input 必须为 JSON", ErrInvalidArgument)
		}
		input = in.Input
	}
	var agent store.Agent
	if err := s.db.First(&agent, plan.AgentID).Error; err != nil {
		return nil, err
	}
	run := store.WatchRun{WatchPlanID: plan.ID, ProjectID: plan.ProjectID, AgentID: plan.AgentID, TriggerType: in.TriggerType, EventKey: in.EventKey, Status: "queued", InputJSON: string(input), EvidenceJSON: `[]`, StableVersion: agent.LatestVersion, CreatedBy: actor.UserID}
	if err := s.db.Create(&run).Error; err != nil {
		if isUniqueViolation(err) {
			if findErr := s.db.Where("watch_plan_id = ? AND event_key = ?", plan.ID, in.EventKey).First(&existing).Error; findErr == nil {
				return runView(existing), nil
			}
		}
		return nil, err
	}
	now := s.now()
	_ = s.db.Model(&store.WatchPlan{}).Where("id = ?", plan.ID).Update("last_run_at", &now).Error
	if err := s.StartNext(actor, plan.ID); err != nil {
		return nil, err
	}
	if err := s.db.First(&run, run.ID).Error; err != nil {
		return nil, err
	}
	return runView(run), nil
}
func (s *WatchPlanService) StartNext(actor *Identity, planID int64) error {
	var plan store.WatchPlan
	if err := s.db.First(&plan, planID).Error; err != nil {
		return err
	}
	if err := s.authorize(actor, plan.ProjectID); err != nil {
		return err
	}
	var count int64
	if err := s.db.Model(&store.WatchRun{}).Where("watch_plan_id = ? AND status IN ?", plan.ID, watchActiveStatuses).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	var run store.WatchRun
	if err := s.db.Where("watch_plan_id = ? AND status = ?", plan.ID, "queued").Order("created_at ASC").First(&run).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	claim := s.db.Model(&store.WatchRun{}).Where("id = ? AND status = ?", run.ID, "queued").Update("status", "starting")
	if claim.Error != nil {
		return claim.Error
	}
	if claim.RowsAffected != 1 {
		return nil
	}
	var labels []string
	_ = json.Unmarshal([]byte(plan.WorkerLabelsJSON), &labels)
	var workerID *int64
	if len(labels) > 0 {
		workers, err := s.workers.ListAvailableWorkers(actor, plan.ProjectID, plan.AgentID, labels)
		if err != nil {
			return err
		}
		if len(workers) == 0 {
			return s.db.Model(&store.WatchRun{}).Where("id = ?", run.ID).Updates(map[string]any{"status": "queued", "error_message": "no eligible online worker"}).Error
		}
		workerID = &workers[0].ID
	}
	session, err := s.sessions.Create(actor, CreateAgentSessionInput{AgentID: plan.AgentID, TestEnvID: &plan.TestEnvID, ClientRequestID: "watch-session-" + strconv.FormatInt(run.ID, 10), PRDSource: "text", PRDContent: run.InputJSON})
	if err != nil {
		return s.failStart(run.ID, fmt.Errorf("create watch session: %w", err))
	}
	agentRun, err := s.runs.Create(actor, CreateAgentRunInput{SessionID: session.ID, Input: run.InputJSON, ClientRequestID: "watch-run-" + strconv.FormatInt(run.ID, 10)})
	if err != nil {
		return s.failStart(run.ID, fmt.Errorf("create watch agent run: %w", err))
	}
	status := "running"
	if plan.QualityGate {
		status = "precheck"
	}
	now := s.now()
	return s.db.Model(&store.WatchRun{}).Where("id = ?", run.ID).Updates(map[string]any{"status": status, "agent_session_id": session.ID, "agent_run_id": agentRun.ID, "worker_id": workerID, "started_at": &now, "error_message": "", "updated_at": now}).Error
}
func (s *WatchPlanService) failStart(runID int64, cause error) error {
	now := s.now()
	return s.db.Model(&store.WatchRun{}).Where("id = ?", runID).Updates(map[string]any{"status": "failed", "error_message": cause.Error(), "completed_at": &now, "updated_at": now}).Error
}
func (s *WatchPlanService) GetRun(actor *Identity, id int64) (*WatchRunView, error) {
	var run store.WatchRun
	if err := s.db.First(&run, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if err := s.authorize(actor, run.ProjectID); err != nil {
		return nil, err
	}
	return runView(run), nil
}
func (s *WatchPlanService) ListRuns(actor *Identity, planID int64) ([]WatchRunView, error) {
	var plan store.WatchPlan
	if err := s.db.First(&plan, planID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if err := s.authorize(actor, plan.ProjectID); err != nil {
		return nil, err
	}
	var runs []store.WatchRun
	if err := s.db.Where("watch_plan_id = ?", planID).Order("created_at DESC").Find(&runs).Error; err != nil {
		return nil, err
	}
	result := make([]WatchRunView, 0, len(runs))
	for _, run := range runs {
		result = append(result, *runView(run))
	}
	return result, nil
}
func appendWatchEvidence(raw string, evidence json.RawMessage) (string, error) {
	items := []json.RawMessage{}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &items); err != nil {
			return "", err
		}
	}
	if len(evidence) > 0 {
		if !json.Valid(evidence) {
			return "", fmt.Errorf("%w: evidence 必须为 JSON", ErrInvalidArgument)
		}
		items = append(items, evidence)
	}
	encoded, err := json.Marshal(items)
	return string(encoded), err
}
func (s *WatchPlanService) Complete(actor *Identity, runID int64, in WatchCompleteInput) (*WatchRunView, error) {
	run, err := s.GetRun(actor, runID)
	if err != nil {
		return nil, err
	}
	plan, err := s.getPlan(run.ProjectID, run.WatchPlanID)
	if err != nil {
		return nil, err
	}
	if plan.QualityGate {
		return nil, fmt.Errorf("%w: 质量门禁运行必须使用 Advance", ErrConflict)
	}
	if run.Status != "running" {
		return nil, fmt.Errorf("%w: 当前状态不可完成", ErrConflict)
	}
	evidence, err := appendWatchEvidence(run.EvidenceJSON, in.Evidence)
	if err != nil {
		return nil, err
	}
	status := "failed"
	if in.Success {
		status = "succeeded"
	}
	now := s.now()
	if err := s.db.Model(&store.WatchRun{}).Where("id = ?", runID).Updates(map[string]any{"status": status, "error_message": in.ErrorMessage, "evidence_json": evidence, "completed_at": &now, "updated_at": now}).Error; err != nil {
		return nil, err
	}
	if err := s.StartNext(actor, run.WatchPlanID); err != nil {
		return nil, err
	}
	return s.GetRun(actor, runID)
}

func (s *WatchPlanService) Cancel(actor *Identity, runID int64) error {
	run, err := s.GetRun(actor, runID)
	if err != nil {
		return err
	}
	if run.Status != "queued" && run.Status != "running" && run.Status != "precheck" && run.Status != "fixing" && run.Status != "retesting" && run.Status != "publishing" {
		return fmt.Errorf("%w: 当前状态不可取消", ErrConflict)
	}
	if run.AgentSessionID != nil {
		if err := s.runs.Cancel(actor, *run.AgentSessionID); err != nil {
			return err
		}
	}
	now := s.now()
	return s.db.Model(&store.WatchRun{}).Where("id = ?", runID).Updates(map[string]any{"status": "cancelled", "completed_at": &now, "updated_at": now}).Error
}

func (s *WatchPlanService) AppendEvidence(actor *Identity, runID int64, evidence json.RawMessage) error {
	run, err := s.GetRun(actor, runID)
	if err != nil {
		return err
	}
	var stored store.WatchRun
	if err := s.db.Select("evidence_json").Where("id = ?", run.ID).First(&stored).Error; err != nil {
		return err
	}
	combined, err := appendWatchEvidence(stored.EvidenceJSON, evidence)
	if err != nil {
		return err
	}
	return s.db.Model(&store.WatchRun{}).Where("id = ?", runID).Updates(map[string]any{"evidence_json": combined, "updated_at": s.now()}).Error
}
func (s *WatchPlanService) Advance(actor *Identity, runID int64, in WatchAdvanceInput) (*WatchRunView, error) {
	run, err := s.GetRun(actor, runID)
	if err != nil {
		return nil, err
	}
	plan, err := s.getPlan(run.ProjectID, run.WatchPlanID)
	if err != nil {
		return nil, err
	}
	if !plan.QualityGate {
		return nil, fmt.Errorf("%w: 计划未启用质量门禁", ErrConflict)
	}
	expected := map[string]string{"precheck": "precheck", "fixing": "fix", "retesting": "retest", "publishing": "publish"}
	if expected[run.Status] != in.Phase {
		return nil, fmt.Errorf("%w: 门禁阶段顺序错误", ErrConflict)
	}
	evidence, err := appendWatchEvidence(run.EvidenceJSON, in.Evidence)
	if err != nil {
		return nil, err
	}
	if !in.Success {
		agent, getErr := s.agents.GetAgent(actor, run.AgentID)
		if getErr != nil {
			return nil, getErr
		}
		status, errorMessage := "failed", in.ErrorMessage
		if agent.LatestVersion != run.StableVersion {
			rollback, rollbackErr := s.agents.RollbackAgentVersion(actor, run.AgentID, run.StableVersion, "Watch plan "+strconv.FormatInt(plan.ID, 10)+" rollback: "+errorMessage)
			if rollbackErr != nil {
				return nil, rollbackErr
			}
			status = "rolled_back"
			rollbackEvidence, _ := json.Marshal(map[string]any{"phase": "rollback", "stable_version": run.StableVersion, "rollback_version": rollback.Version})
			evidence, _ = appendWatchEvidence(evidence, rollbackEvidence)
		}
		now := s.now()
		if err := s.db.Model(&store.WatchRun{}).Where("id = ?", runID).Updates(map[string]any{"status": status, "candidate_version": in.CandidateVersion, "error_message": errorMessage, "evidence_json": evidence, "completed_at": &now, "updated_at": now}).Error; err != nil {
			return nil, err
		}
		if err := s.StartNext(actor, plan.ID); err != nil {
			return nil, err
		}
		return s.GetRun(actor, runID)
	}
	next := map[string]string{"precheck": "fixing", "fix": "retesting", "retest": "publishing", "publish": "succeeded"}[in.Phase]
	if next == "succeeded" && in.CandidateVersion <= 0 {
		return nil, fmt.Errorf("%w: 发布成功必须提供 candidate_version", ErrInvalidArgument)
	}
	values := map[string]any{"status": next, "candidate_version": in.CandidateVersion, "evidence_json": evidence, "updated_at": s.now()}
	if next == "succeeded" {
		now := s.now()
		values["completed_at"] = &now
	}
	if err := s.db.Model(&store.WatchRun{}).Where("id = ?", runID).Updates(values).Error; err != nil {
		return nil, err
	}
	if next == "succeeded" {
		if err := s.StartNext(actor, plan.ID); err != nil {
			return nil, err
		}
	}
	return s.GetRun(actor, runID)
}
func (s *WatchPlanService) DispatchDue(now time.Time) ([]int64, error) {
	var plans []store.WatchPlan
	if err := s.db.Where("enabled = ? AND next_run_at IS NOT NULL AND next_run_at <= ?", true, now).Order("next_run_at ASC").Find(&plans).Error; err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(plans))
	for _, plan := range plans {
		var ref PrincipalRef
		if json.Unmarshal([]byte(plan.CreatorPrincipalJSON), &ref) != nil {
			continue
		}
		actor, resolveErr := NewIdentityResolver(s.db).Resolve(context.Background(), ref)
		if resolveErr != nil {
			continue
		}
		run, err := s.Trigger(actor, plan.ID, WatchTriggerInput{TriggerType: plan.TriggerType, EventKey: "scheduled-" + strconv.FormatInt(plan.ID, 10) + "-" + plan.NextRunAt.UTC().Format(time.RFC3339)})
		if err != nil {
			continue
		}
		ids = append(ids, run.ID)
		var next *time.Time
		if plan.ScheduleType == "cron" {
			schedule, parseErr := parseCron(plan.CronExpression, plan.Timezone)
			if parseErr == nil {
				value := schedule.Next(now)
				next = &value
			}
		}
		_ = s.db.Model(&store.WatchPlan{}).Where("id = ?", plan.ID).Update("next_run_at", next).Error
	}
	return ids, nil
}

func (s *WatchPlanService) StartNextWorker(workerID int64) error {
	var planIDs []int64
	if err := s.db.Model(&store.WatchRun{}).Distinct().Joins("JOIN watch_plans ON watch_plans.id = watch_runs.watch_plan_id").Where("watch_runs.status = ? AND watch_plans.enabled = ? AND (watch_runs.worker_id = ? OR watch_runs.worker_id IS NULL)", "queued", true, workerID).Pluck("watch_runs.watch_plan_id", &planIDs).Error; err != nil {
		return err
	}
	for _, planID := range planIDs {
		var plan store.WatchPlan
		if err := s.db.Where("id = ?", planID).First(&plan).Error; err != nil {
			return err
		}
		var ref PrincipalRef
		if err := json.Unmarshal([]byte(plan.CreatorPrincipalJSON), &ref); err != nil {
			return err
		}
		actor, err := NewIdentityResolver(s.db).Resolve(context.Background(), ref)
		if err != nil {
			continue
		}
		if err := s.StartNext(actor, plan.ID); err != nil {
			return err
		}
	}
	return nil
}

func (s *WatchPlanService) StartScheduler(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				_, _ = s.DispatchDue(now.UTC())
			}
		}
	}()
}
