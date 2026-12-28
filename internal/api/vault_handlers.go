package api

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/gin-gonic/gin"
)

func (s *Server) CreateVaultSecret(c *gin.Context, projectID PathProjectId) {
	var body CreateVaultSecretInput
	if !bindVaultBody(c, &body) {
		return
	}
	secret, err := s.Vault.CreateSecret(actorV21(c), service.CreateVaultSecretInput{ProjectID: int64(projectID), Name: body.Name, Type: stringValue((*string)(body.Type)), Scope: stringValue((*string)(body.Scope)), Description: stringValue(body.Description), AllowedPatterns: body.TargetUrlPatterns, Plaintext: stringValue(body.Value), HeaderName: stringValue(body.HeaderName), RotationIntervalDays: body.RotationIntervalDays})
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusCreated, secret)
}

func (s *Server) ListVaultSecrets(c *gin.Context, projectID PathProjectId) {
	rows, err := s.Vault.ListSecrets(actorV21(c), int64(projectID))
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, rows)
}

func (s *Server) GetVaultSecret(c *gin.Context, id IdPathParam) {
	resourceID := vaultWorkerID(c, id)
	if resourceID == 0 {
		return
	}
	secret, err := s.Vault.GetSecret(actorV21(c), resourceID)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, secret)
}

func (s *Server) UpdateVaultSecret(c *gin.Context, id IdPathParam) {
	resourceID := vaultWorkerID(c, id)
	if resourceID == 0 {
		return
	}
	var body struct {
		Name                 string   `json:"name"`
		Description          string   `json:"description"`
		TargetURLPatterns    []string `json:"target_url_patterns"`
		RotationIntervalDays *int     `json:"rotation_interval_days"`
	}
	if !bindVaultBody(c, &body) {
		return
	}
	secret, err := s.Vault.UpdateSecret(actorV21(c), resourceID, service.UpdateVaultSecretInput{Name: &body.Name, Description: &body.Description, AllowedPatterns: &body.TargetURLPatterns, RotationIntervalDays: body.RotationIntervalDays})
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, secret)
}

func (s *Server) DeleteVaultSecret(c *gin.Context, id IdPathParam) {
	resourceID := vaultWorkerID(c, id)
	if resourceID == 0 {
		return
	}
	if err := s.Vault.DeleteSecret(actorV21(c), resourceID); err != nil {
		writeServiceError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *Server) RotateVaultSecret(c *gin.Context, id IdPathParam) {
	resourceID := vaultWorkerID(c, id)
	if resourceID == 0 {
		return
	}
	var body struct {
		Value string `json:"value"`
	}
	if !bindVaultBody(c, &body) {
		return
	}
	secret, err := s.Vault.RotateSecret(actorV21(c), resourceID, body.Value)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, secret)
}

func (s *Server) InjectVaultSecret(c *gin.Context, id IdPathParam) {
	resourceID := vaultWorkerID(c, id)
	if resourceID == 0 {
		return
	}
	var body struct {
		TargetURL string            `json:"target_url"`
		Method    string            `json:"method"`
		Headers   map[string]string `json:"headers"`
		Body      string            `json:"body"`
	}
	if !bindVaultBody(c, &body) {
		return
	}
	if body.Method == "" {
		body.Method = http.MethodGet
	}
	if len(body.Body) > 1<<20 {
		writeServiceError(c, fmt.Errorf("%w: injection body exceeds 1MiB", service.ErrInvalidArgument))
		return
	}
	request, err := http.NewRequestWithContext(c.Request.Context(), body.Method, body.TargetURL, strings.NewReader(body.Body))
	if err != nil {
		writeServiceError(c, fmt.Errorf("%w: invalid injection request: %v", service.ErrInvalidArgument, err))
		return
	}
	for name, value := range body.Headers {
		request.Header.Set(name, value)
	}
	result, err := s.Vault.InjectIntoRequest(actorV21(c), resourceID, request)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, result)
}

func (s *Server) SetVaultGrant(c *gin.Context, id IdPathParam) {
	resourceID := vaultWorkerID(c, id)
	if resourceID == 0 {
		return
	}
	var body struct {
		UserID string `json:"user_id"`
	}
	if !bindVaultBody(c, &body) {
		return
	}
	userID, err := strconv.ParseInt(body.UserID, 10, 64)
	if err != nil {
		writeServiceError(c, fmt.Errorf("%w: invalid user_id", service.ErrInvalidArgument))
		return
	}
	if err := s.Vault.GrantSecret(actorV21(c), resourceID, userID); err != nil {
		writeServiceError(c, err)
		return
	}
	secret, err := s.Vault.GetSecret(actorV21(c), resourceID)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, secret)
}

func (s *Server) DeleteVaultGrant(c *gin.Context, id IdPathParam) {
	resourceID := vaultWorkerID(c, id)
	if resourceID == 0 {
		return
	}
	var body struct {
		UserID string `json:"user_id"`
	}
	if !bindVaultBody(c, &body) {
		return
	}
	userID, err := strconv.ParseInt(body.UserID, 10, 64)
	if err != nil {
		writeServiceError(c, fmt.Errorf("%w: invalid user_id", service.ErrInvalidArgument))
		return
	}
	if err := s.Vault.RevokeSecret(actorV21(c), resourceID, userID); err != nil {
		writeServiceError(c, err)
		return
	}
	secret, err := s.Vault.GetSecret(actorV21(c), resourceID)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, secret)
}

func (s *Server) ListSecurityAudits(c *gin.Context, projectID PathProjectId, params ListSecurityAuditsParams) {
	filter := service.SecurityAuditFilter{Limit: intValue(params.Limit)}
	if params.ResourceType != nil {
		filter.ResourceType = *params.ResourceType
	}
	if params.ResourceId != nil {
		id, err := strconv.ParseInt(*params.ResourceId, 10, 64)
		if err != nil {
			writeServiceError(c, fmt.Errorf("%w: invalid resource_id", service.ErrInvalidArgument))
			return
		}
		filter.ResourceID = id
	}
	rows, err := s.Vault.ListAudit(actorV21(c), int64(projectID), filter)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, rows)
}

func (s *Server) CreateWorker(c *gin.Context, projectID PathProjectId) {
	var body CreateWorkerInput
	if !bindVaultBody(c, &body) {
		return
	}
	ids := []int64{}
	if body.AgentIds != nil {
		for _, raw := range *body.AgentIds {
			id, err := strconv.ParseInt(raw, 10, 64)
			if err != nil {
				writeServiceError(c, fmt.Errorf("%w: invalid agent id", service.ErrInvalidArgument))
				return
			}
			ids = append(ids, id)
		}
	}
	worker, err := s.Workers.CreateWorker(actorV21(c), service.CreateWorkerInput{ProjectID: int64(projectID), Name: body.Name, Labels: valueStrings(body.Labels), AgentIDs: ids})
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusCreated, worker)
}

func (s *Server) ListWorkers(c *gin.Context, projectID PathProjectId) {
	rows, err := s.Workers.ListWorkers(actorV21(c), int64(projectID))
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, rows)
}

func (s *Server) RegisterWorker(c *gin.Context) {
	var body WorkerRegistrationInput
	if !bindVaultBody(c, &body) {
		return
	}
	worker, err := s.Workers.RegisterWorker(stringValue(body.Token), service.WorkerRegistrationInput{Hostname: stringValue(body.Hostname), Version: stringValue(body.Version), EnvironmentInfo: valueStringMap(body.EnvironmentInfo), Capabilities: valueStrings(body.Capabilities), CallbackURL: stringValue(body.CallbackUrl)})
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, worker)
}

func (s *Server) HeartbeatWorker(c *gin.Context) {
	var body WorkerHeartbeatInput
	if !bindVaultBody(c, &body) {
		return
	}
	worker, err := s.Workers.HeartbeatWorker(stringValue(body.Token), service.WorkerHeartbeatInput{RunningTasks: intValue(body.RunningTasks), WaitingTasks: intValue(body.WaitingTasks), Status: stringValue((*string)(body.Status)), Version: stringValue(body.Version)})
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, worker)
}

func (s *Server) GetWorker(c *gin.Context, id IdPathParam) {
	resourceID := vaultWorkerID(c, id)
	if resourceID == 0 {
		return
	}
	worker, err := s.Workers.GetWorker(actorV21(c), resourceID)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, worker)
}

func (s *Server) SetWorkerEnabled(c *gin.Context, id IdPathParam) {
	resourceID := vaultWorkerID(c, id)
	if resourceID == 0 {
		return
	}
	var body struct {
		Enabled bool `json:"enabled"`
	}
	if !bindVaultBody(c, &body) {
		return
	}
	worker, err := s.Workers.SetWorkerEnabled(actorV21(c), resourceID, body.Enabled)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, worker)
}

func (s *Server) RotateWorkerToken(c *gin.Context, id IdPathParam) {
	resourceID := vaultWorkerID(c, id)
	if resourceID == 0 {
		return
	}
	worker, err := s.Workers.RotateWorkerToken(actorV21(c), resourceID)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, worker)
}

func (s *Server) StartWorkerUpgrade(c *gin.Context, id IdPathParam) {
	resourceID := vaultWorkerID(c, id)
	if resourceID == 0 {
		return
	}
	var body struct {
		TargetVersion string `json:"target_version"`
	}
	if !bindVaultBody(c, &body) {
		return
	}
	worker, err := s.Workers.StartWorkerUpgrade(actorV21(c), resourceID, body.TargetVersion)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	evalWriteJSON(c, http.StatusOK, worker)
}

func bindVaultBody(c *gin.Context, target any) bool {
	if err := c.ShouldBindJSON(target); err != nil {
		writeServiceError(c, fmt.Errorf("%w: invalid JSON body", service.ErrInvalidArgument))
		return false
	}
	return true
}

func vaultWorkerID(c *gin.Context, raw string) int64 {
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		writeServiceError(c, fmt.Errorf("%w: invalid id", service.ErrInvalidArgument))
		return 0
	}
	return id
}

func valueStrings(value *[]string) []string {
	if value == nil {
		return []string{}
	}
	return *value
}
func valueStringMap(value *map[string]string) map[string]string {
	if value == nil {
		return map[string]string{}
	}
	return *value
}
