package service

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
)

type AuditQuery struct {
	From   *time.Time
	To     *time.Time
	Search string
	Status string
	Source string
	Limit  int
	Offset int
}
type AuditSourceCount struct {
	Source     string `json:"source"`
	Succeeded  int    `json:"succeeded"`
	Failed     int    `json:"failed"`
	Waiting    int    `json:"waiting"`
	RolledBack int    `json:"rolled_back"`
	Total      int    `json:"total"`
}
type AuditOverview struct {
	Succeeded  int                `json:"succeeded"`
	Failed     int                `json:"failed"`
	Waiting    int                `json:"waiting"`
	RolledBack int                `json:"rolled_back"`
	Total      int                `json:"total"`
	BySource   []AuditSourceCount `json:"by_source"`
}
type AuditEventView struct {
	ID            string         `json:"id"`
	Source        string         `json:"source"`
	Action        string         `json:"action"`
	ActorID       string         `json:"actor_id"`
	ActorName     string         `json:"actor_name"`
	ResourceType  string         `json:"resource_type"`
	ResourceID    string         `json:"resource_id"`
	BeforeSummary string         `json:"before_summary"`
	AfterSummary  string         `json:"after_summary"`
	Details       map[string]any `json:"details"`
	RequestID     string         `json:"request_id"`
	Status        string         `json:"status"`
	SessionID     string         `json:"session_id,omitempty"`
	RunID         string         `json:"run_id,omitempty"`
	OccurredAt    time.Time      `json:"occurred_at"`
}
type AuditEventPage struct {
	Items  []AuditEventView `json:"items"`
	Total  int              `json:"total"`
	Limit  int              `json:"limit"`
	Offset int              `json:"offset"`
}
type AuditService struct{ db *gorm.DB }

func NewAuditService(db *gorm.DB) *AuditService { return &AuditService{db: db} }

type auditRow struct {
	ID, Action, ActorID, ActorName, ResourceType, ResourceID    string
	BeforeSummary, AfterSummary, DetailsJSON, RequestID, Status string
	SessionID, RunID                                            string
	OccurredAt                                                  time.Time
}

var auditSources = []string{"http", "security", "agent", "watch", "evaluation", "iteration"}

func normalizeAuditQuery(in AuditQuery) (AuditQuery, error) {
	if in.From != nil && in.To != nil && !in.To.After(*in.From) {
		return in, fmt.Errorf("%w: to 必须晚于 from", ErrInvalidArgument)
	}
	if in.Limit == 0 {
		in.Limit = 50
	}
	if in.Limit < 1 || in.Limit > 200 || in.Offset < 0 || in.Offset > 100000 {
		return in, fmt.Errorf("%w: 非法分页", ErrInvalidArgument)
	}
	if len([]rune(in.Search)) > 200 {
		return in, fmt.Errorf("%w: search 过长", ErrInvalidArgument)
	}
	if in.Source != "" {
		valid := false
		for _, source := range auditSources {
			if source == in.Source {
				valid = true
			}
		}
		if !valid {
			return in, fmt.Errorf("%w: 未知审计来源", ErrInvalidArgument)
		}
	}
	return in, nil
}
func (s *AuditService) authorize(actor *Identity, projectID int64) error {
	if actor == nil {
		return ErrUnauthenticated
	}
	return authorizeProjectResource(s.db, actor, projectID, ResCases, ScopeRead)
}
func (s *AuditService) Events(actor *Identity, projectID int64, in AuditQuery) (*AuditEventPage, error) {
	if err := s.authorize(actor, projectID); err != nil {
		return nil, err
	}
	query, err := normalizeAuditQuery(in)
	if err != nil {
		return nil, err
	}
	sources := auditSources
	if query.Source != "" {
		sources = []string{query.Source}
	}
	all := make([]AuditEventView, 0)
	for _, source := range sources {
		rows, err := s.queryAuditSource(projectID, source, query)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			all = append(all, auditEventFromRow(source, row))
		}
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].OccurredAt.Equal(all[j].OccurredAt) {
			return all[i].ID > all[j].ID
		}
		return all[i].OccurredAt.After(all[j].OccurredAt)
	})
	items := make([]AuditEventView, 0)
	if query.Offset < len(all) {
		end := query.Offset + query.Limit
		if end > len(all) {
			end = len(all)
		}
		items = append(items, all[query.Offset:end]...)
	}
	return &AuditEventPage{Items: items, Total: len(all), Limit: query.Limit, Offset: query.Offset}, nil
}

var auditBearerSecret = regexp.MustCompile(`(?i)(bearer|basic)[ \t]+[A-Za-z0-9._~+/=-]+`)

func redactSecretsJSON(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		result := make(map[string]any, len(typed))
		for key, item := range typed {
			normalized := strings.NewReplacer("-", "_", " ", "_").Replace(strings.ToLower(key))
			sensitive := false
			for _, marker := range []string{"password", "secret", "token", "authorization", "credential", "api_key", "apikey", "private_key", "ciphertext"} {
				if strings.Contains(normalized, marker) {
					sensitive = true
				}
			}
			if sensitive {
				result[key] = "••••••••"
			} else {
				result[key] = redactSecretsJSON(item)
			}
		}
		return result
	case []any:
		result := make([]any, len(typed))
		for i, item := range typed {
			result[i] = redactSecretsJSON(item)
		}
		return result
	case string:
		return auditBearerSecret.ReplaceAllString(typed, `${1}=••••••••`)
	default:
		return value
	}
}
func auditEventFromRow(source string, row auditRow) AuditEventView {
	details := map[string]any{}
	var raw any
	if json.Unmarshal([]byte(row.DetailsJSON), &raw) == nil {
		redacted := redactSecretsJSON(raw)
		if object, ok := redacted.(map[string]any); ok {
			details = object
		} else if redacted != nil {
			details["value"] = redacted
		}
	}
	return AuditEventView{ID: source + ":" + row.ID, Source: source, Action: row.Action, ActorID: row.ActorID, ActorName: row.ActorName, ResourceType: row.ResourceType, ResourceID: row.ResourceID, BeforeSummary: row.BeforeSummary, AfterSummary: row.AfterSummary, Details: details, RequestID: row.RequestID, Status: row.Status, SessionID: row.SessionID, RunID: row.RunID, OccurredAt: row.OccurredAt}
}
func auditLike(value string) string {
	value = strings.ToLower(value)
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `%`, `\%`)
	return "%" + strings.ReplaceAll(value, `_`, `\_`) + "%"
}
func applyAuditFilters(query *gorm.DB, in AuditQuery, timeColumn string, searchColumns []string) *gorm.DB {
	if in.Status != "" {
		query = query.Where("a.status = ?", in.Status)
	}
	if in.From != nil {
		query = query.Where(timeColumn+" >= ?", *in.From)
	}
	if in.To != nil {
		query = query.Where(timeColumn+" <= ?", *in.To)
	}
	if strings.TrimSpace(in.Search) != "" {
		parts := make([]string, 0, len(searchColumns))
		args := make([]any, 0, len(searchColumns))
		for _, column := range searchColumns {
			parts = append(parts, "LOWER(COALESCE("+column+", '')) LIKE ? ESCAPE '\\'")
			args = append(args, auditLike(in.Search))
		}
		query = query.Where("("+strings.Join(parts, " OR ")+")", args...)
	}
	return query
}
func (s *AuditService) queryAuditSource(projectID int64, source string, in AuditQuery) ([]auditRow, error) {
	var query *gorm.DB
	limit := in.Offset + in.Limit
	switch source {
	case "http":
		query = s.db.Table("audit_logs a").Select(`CAST(a.id AS TEXT) AS id, a.action, COALESCE(CAST(a.user_id AS TEXT), '') AS actor_id, COALESCE(u.display_name, '') AS actor_name, 'http_request' AS resource_type, '' AS resource_id, '' AS before_summary, a.method || ' ' || a.path || ' -> ' || CAST(a.status_code AS TEXT) AS after_summary, '{}' AS details_json, a.request_id, CAST(a.status_code AS TEXT) AS status, '' AS session_id, '' AS run_id, a.created_at AS occurred_at`).Joins("LEFT JOIN users u ON u.id = a.user_id").Where("a.project_id = ?", projectID)
		query = applyAuditFilters(query, in, "a.created_at", []string{"a.action", "a.path", "a.request_id", "u.display_name"})
	case "security":
		query = s.db.Table("security_audit_logs a").Select(`CAST(a.id AS TEXT) AS id, a.action, COALESCE(CAST(a.actor_user_id AS TEXT), '') AS actor_id, COALESCE(u.display_name, '') AS actor_name, a.resource_type, COALESCE(CAST(a.resource_id AS TEXT), '') AS resource_id, '' AS before_summary, a.action AS after_summary, a.details_json, a.request_id, 'recorded' AS status, '' AS session_id, '' AS run_id, a.created_at AS occurred_at`).Joins("LEFT JOIN users u ON u.id = a.actor_user_id").Where("a.project_id = ?", projectID)
		query = applyAuditFilters(query, in, "a.created_at", []string{"a.action", "a.resource_type", "CAST(a.resource_id AS TEXT)", "a.request_id", "a.details_json", "u.display_name"})
	case "agent":
		query = s.db.Table("agent_events a").Select(`CAST(a.id AS TEXT) AS id, a.type AS action, COALESCE(CAST(s.created_by AS TEXT), '') AS actor_id, COALESCE(u.display_name, '') AS actor_name, 'agent_session' AS resource_type, CAST(a.session_id AS TEXT) AS resource_id, '' AS before_summary, a.type AS after_summary, a.payload_json AS details_json, '' AS request_id, COALESCE(r.status, 'recorded') AS status, CAST(a.session_id AS TEXT) AS session_id, COALESCE(CAST(a.run_id AS TEXT), '') AS run_id, a.created_at AS occurred_at`).Joins("JOIN agent_sessions s ON s.id = a.session_id").Joins("LEFT JOIN agent_runs r ON r.id = a.run_id").Joins("LEFT JOIN users u ON u.id = s.created_by").Where("s.project_id = ?", projectID)
		query = applyAuditFilters(query, in, "a.created_at", []string{"a.type", "a.payload_json", "CAST(a.session_id AS TEXT)", "u.display_name"})
	case "watch":
		query = s.db.Table("watch_runs a").Select(`CAST(a.id AS TEXT) AS id, 'watch.run.' || a.status AS action, CAST(a.created_by AS TEXT) AS actor_id, COALESCE(u.display_name, '') AS actor_name, 'watch_plan' AS resource_type, CAST(a.watch_plan_id AS TEXT) AS resource_id, '' AS before_summary, a.status AS after_summary, a.evidence_json AS details_json, '' AS request_id, a.status, COALESCE(CAST(a.agent_session_id AS TEXT), '') AS session_id, COALESCE(CAST(a.agent_run_id AS TEXT), '') AS run_id, a.updated_at AS occurred_at`).Joins("LEFT JOIN users u ON u.id = a.created_by").Where("a.project_id = ?", projectID)
		query = applyAuditFilters(query, in, "a.updated_at", []string{"a.status", "a.event_key", "a.evidence_json", "CAST(a.watch_plan_id AS TEXT)", "u.display_name"})
	case "evaluation":
		query = s.db.Table("eval_runs a").Select(`CAST(a.id AS TEXT) AS id, 'evaluation.run.' || a.status AS action, CAST(a.created_by AS TEXT) AS actor_id, COALESCE(u.display_name, '') AS actor_name, 'eval_set' AS resource_type, CAST(a.eval_set_id AS TEXT) AS resource_id, '' AS before_summary, a.status || ' score=' || COALESCE(CAST(a.score AS TEXT), 'null') AS after_summary, COALESCE(a.context_package_json, '{}') AS details_json, '' AS request_id, a.status, '' AS session_id, '' AS run_id, COALESCE(a.completed_at, a.created_at) AS occurred_at`).Joins("LEFT JOIN users u ON u.id = a.created_by").Where("a.project_id = ?", projectID)
		query = applyAuditFilters(query, in, "COALESCE(a.completed_at, a.created_at)", []string{"a.status", "a.context_package_json", "CAST(a.eval_set_id AS TEXT)", "u.display_name"})
	case "iteration":
		query = s.db.Table("iteration_rounds a").Select(`CAST(a.id AS TEXT) AS id, 'iteration.round.' || a.status AS action, CAST(a.created_by AS TEXT) AS actor_id, COALESCE(u.display_name, '') AS actor_name, 'iteration_task' AS resource_type, CAST(a.iteration_task_id AS TEXT) AS resource_id, '' AS before_summary, a.status AS after_summary, a.report_json AS details_json, '' AS request_id, a.status, '' AS session_id, '' AS run_id, a.created_at AS occurred_at`).Joins("JOIN iteration_tasks t ON t.id = a.iteration_task_id").Joins("LEFT JOIN users u ON u.id = a.created_by").Where("t.project_id = ?", projectID)
		query = applyAuditFilters(query, in, "a.created_at", []string{"a.status", "a.report_json", "CAST(a.iteration_task_id AS TEXT)", "u.display_name"})
	default:
		return nil, fmt.Errorf("%w: 未知来源", ErrInvalidArgument)
	}
	var rows []auditRow
	err := query.Order("occurred_at DESC, id DESC").Limit(limit).Scan(&rows).Error
	return rows, err
}
func (s *AuditService) Overview(actor *Identity, projectID int64, in AuditQuery) (*AuditOverview, error) {
	if err := s.authorize(actor, projectID); err != nil {
		return nil, err
	}
	query, err := normalizeAuditQuery(in)
	if err != nil {
		return nil, err
	}
	overview := &AuditOverview{BySource: make([]AuditSourceCount, 0, 4)}
	queries := []struct {
		source     string
		query      *gorm.DB
		timeColumn string
		search     []string
	}{
		{"agent", s.db.Table("agent_runs a").Select("a.status, COUNT(*) AS count").Joins("JOIN agent_sessions s ON s.id = a.session_id").Where("s.project_id = ?", projectID).Group("a.status"), "a.updated_at", []string{"a.status", "a.error_message"}},
		{"evaluation", s.db.Table("eval_runs a").Select("a.status, COUNT(*) AS count").Where("a.project_id = ?", projectID).Group("a.status"), "COALESCE(a.completed_at, a.created_at)", []string{"a.status"}},
		{"iteration", s.db.Table("iteration_rounds a").Select("a.status, COUNT(*) AS count").Joins("JOIN iteration_tasks t ON t.id = a.iteration_task_id").Where("t.project_id = ?", projectID).Group("a.status"), "a.created_at", []string{"a.status", "a.report_json"}},
		{"watch", s.db.Table("watch_runs a").Select("a.status, COUNT(*) AS count").Where("a.project_id = ?", projectID).Group("a.status"), "a.updated_at", []string{"a.status", "a.error_message", "a.event_key"}},
	}
	for _, item := range queries {
		if query.Source != "" && query.Source != item.source {
			continue
		}
		counts := AuditSourceCount{Source: item.source}
		var rows []struct {
			Status string
			Count  int
		}
		q := applyAuditFilters(item.query, query, item.timeColumn, item.search)
		if err := q.Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			counts.Total += row.Count
			switch row.Status {
			case "succeeded", "success", "passed", "completed":
				counts.Succeeded += row.Count
			case "failed", "system_error", "timeout", "cancelled":
				counts.Failed += row.Count
			case "rolled_back":
				counts.RolledBack += row.Count
			default:
				counts.Waiting += row.Count
			}
		}
		overview.Succeeded += counts.Succeeded
		overview.Failed += counts.Failed
		overview.Waiting += counts.Waiting
		overview.RolledBack += counts.RolledBack
		overview.Total += counts.Total
		overview.BySource = append(overview.BySource, counts)
	}
	return overview, nil
}
