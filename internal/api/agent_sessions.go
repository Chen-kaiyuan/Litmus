package api

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

func normalizedAgentSessionStatus(status string) string {
	if status == "succeeded" {
		return "completed"
	}
	return status
}

func agentSessionInfoOf(view *service.AgentSessionView) AgentSessionInfo {
	envSnapshot := make([]EnvironmentSnapshotEntry, 0, len(view.EnvSnapshot))
	for _, entry := range view.EnvSnapshot {
		envSnapshot = append(envSnapshot, EnvironmentSnapshotEntry{Key: entry.Key, IsSensitive: entry.IsSensitive, Remark: entry.Remark})
	}
	prdSource := view.PRDSource
	if prdSource == "" {
		prdSource = "none"
	}
	info := AgentSessionInfo{
		ActiveRunId:        (*Id)(view.ActiveRunID),
		AgentId:            store.ID(view.AgentID),
		AgentVersion:       view.AgentVersion,
		AgentName:          view.AgentName,
		Title:              view.Title,
		Model:              view.Model,
		MessageCount:       int(view.MessageCount),
		AgentVersionId:     store.ID(view.AgentVersionID),
		ContextSnapshotted: view.ContextSnapshotted,
		CreatedAt:          view.CreatedAt,
		CreatedBy:          store.ID(view.CreatedBy),
		EnvId:              (*Id)(view.EnvID),
		EnvSnapshot:        envSnapshot,
		Id:                 store.ID(view.ID),
		LastRunId:          (*Id)(view.LastRunID),
		LastSeq:            view.LastSeq,
		PrdSource:          AgentSessionInfoPrdSource(prdSource),
		ProjectId:          store.ID(view.ProjectID),
		Source:             "agent",
		Status:             AgentSessionStatus(normalizedAgentSessionStatus(view.Status)),
		UpdatedAt:          view.UpdatedAt,
	}
	if view.ContextSHA256 != "" {
		sha := view.ContextSHA256
		info.ContextSnapshotSha256 = &sha
	}
	if view.EnvironmentSHA256 != "" {
		sha := view.EnvironmentSHA256
		info.EnvSnapshotSha256 = &sha
	}
	if view.PRDRef != "" {
		ref := view.PRDRef
		info.PrdRef = &ref
	}
	if view.DesignRef != "" {
		ref := view.DesignRef
		info.DesignRef = &ref
	}
	return info
}

func legacyGenerationSessionInfoOf(view *service.AgentSessionView) LegacyGenerationSessionInfo {
	return LegacyGenerationSessionInfo{Id: store.ID(view.ID), LegacyId: store.ID(*view.LegacyID), ProjectId: store.ID(view.ProjectID), CreatedBy: store.ID(view.CreatedBy),
		Source: "generation", Status: AgentSessionStatus(view.Status), LastSeq: view.LastSeq, CreatedAt: view.CreatedAt, UpdatedAt: view.UpdatedAt}
}

func legacyCodeAnalysisSessionInfoOf(view *service.AgentSessionView) LegacyCodeAnalysisSessionInfo {
	return LegacyCodeAnalysisSessionInfo{Id: store.ID(view.ID), LegacyId: store.ID(*view.LegacyID), ProjectId: store.ID(view.ProjectID), CreatedBy: store.ID(view.CreatedBy),
		Source: "code_analysis", Status: AgentSessionStatus(view.Status), LastSeq: view.LastSeq, CreatedAt: view.CreatedAt, UpdatedAt: view.UpdatedAt}
}

func (s *Server) ListAgentSessions(c *gin.Context, projectID Id, params ListAgentSessionsParams) {
	includeLegacy := params.IncludeLegacy == nil || *params.IncludeLegacy
	views, err := s.Sessions.List(middleware.GetIdentity(c), int64(projectID), includeLegacy)
	if err != nil {
		respondAgentError(c, s, err)
		return
	}
	if params.Status != nil {
		filtered := views[:0]
		for i := range views {
			if normalizedAgentSessionStatus(views[i].Status) == string(*params.Status) {
				filtered = append(filtered, views[i])
			}
		}
		views = filtered
	}
	items := make([]AgentSessionListItem, 0, len(views))
	for i := range views {
		var item AgentSessionListItem
		switch views[i].Source {
		case "agent":
			err = item.FromAgentSessionInfo(agentSessionInfoOf(&views[i]))
		case "legacy":
			switch views[i].LegacyKind {
			case "generation":
				err = item.FromLegacyGenerationSessionInfo(legacyGenerationSessionInfoOf(&views[i]))
			case "code_analysis":
				err = item.FromLegacyCodeAnalysisSessionInfo(legacyCodeAnalysisSessionInfoOf(&views[i]))
			default:
				s.internalError(c, fmt.Errorf("未知 Legacy Session 类别: %s", views[i].LegacyKind))
				return
			}
		default:
			s.internalError(c, fmt.Errorf("未知 Agent Session 来源: %s", views[i].Source))
			return
		}
		if err != nil {
			s.internalError(c, err)
			return
		}
		items = append(items, item)
	}
	total := len(items)
	offset, limit := derefInt(params.Offset, 0), derefInt(params.Limit, 20)
	if offset < 0 || limit < 1 || limit > 100 {
		c.JSON(http.StatusBadRequest, Error{Message: "分页参数非法"})
		return
	}
	if offset > len(items) {
		offset = len(items)
	}
	end := offset + limit
	if end > len(items) {
		end = len(items)
	}
	items = items[offset:end]
	c.JSON(http.StatusOK, AgentSessionListResponse{Items: items, Total: total})
}

func (s *Server) CreateAgentSession(c *gin.Context, projectID Id) {
	var req CreateAgentSessionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "Session 请求参数非法"})
		return
	}
	in := service.CreateAgentSessionInput{AgentID: int64(req.AgentId), ClientRequestID: req.ClientRequestId,
		PRDSource: string(req.PrdSource), PRDRef: agentString(req.PrdRef), PRDContent: agentString(req.PrdContent), DesignRef: agentString(req.DesignRef)}
	if req.EnvId != nil {
		envID := int64(*req.EnvId)
		in.EnvID = &envID
	}
	actor := middleware.GetIdentity(c)
	agent, err := s.CaseDesigner.GetAgent(actor, in.AgentID)
	if err != nil {
		respondAgentError(c, s, err)
		return
	}
	if agent.ProjectID != int64(projectID) {
		respondAgentError(c, s, service.ErrNotFound)
		return
	}
	view, err := s.Sessions.Create(actor, in)
	if err != nil {
		respondAgentError(c, s, err)
		return
	}
	c.JSON(http.StatusCreated, agentSessionInfoOf(view))
}

func (s *Server) GetAgentSession(c *gin.Context, sessionID Id) {
	view, err := s.Sessions.Get(middleware.GetIdentity(c), int64(sessionID))
	if err != nil {
		respondAgentError(c, s, err)
		return
	}
	if view.Source != "agent" {
		c.JSON(http.StatusConflict, Error{Message: "Legacy 详情请使用原 V1 详情接口"})
		return
	}
	c.JSON(http.StatusOK, agentSessionInfoOf(view))
}

func (s *Server) runInfoOf(run *store.AgentRun) (RunInfo, error) {
	var input struct {
		Input              string `json:"input"`
		RevisionOfActionID *int64 `json:"revision_of_action_id"`
	}
	if strings.TrimSpace(run.InputJSON) != "" {
		if err := json.Unmarshal([]byte(run.InputJSON), &input); err != nil {
			return RunInfo{}, err
		}
	}
	startedAt, err := s.CaseDesigner.GetRunStartedAt(run.ID)
	if err != nil {
		return RunInfo{}, err
	}
	info := RunInfo{Id: store.ID(run.ID), SessionId: store.ID(run.SessionID), Attempt: run.Attempt, Status: AgentRunStatus(run.Status),
		Input: input.Input, DryRun: run.DryRun, CancelRequested: run.CancelRequested, ModelRuntimeSnapshot: modelRuntimeSnapshotOf(run.ModelRuntimeSnapshot),
		InputTokens: run.InputTokens, OutputTokens: run.OutputTokens, CreatedBy: store.ID(run.CreatedBy), CreatedAt: run.CreatedAt,
		StartedAt: startedAt, FinishedAt: run.CompletedAt}
	if input.RevisionOfActionID != nil {
		id := store.ID(*input.RevisionOfActionID)
		info.RevisionOfActionId = &id
	}
	if run.ErrorCode != "" {
		info.ErrorCode = &run.ErrorCode
	}
	if run.ErrorMessage != "" {
		info.ErrorMessage = &run.ErrorMessage
	}
	return info, nil
}

func (s *Server) CreateAgentRun(c *gin.Context, sessionID Id) {
	var req CreateAgentRunRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "Run 请求参数非法"})
		return
	}
	actor := middleware.GetIdentity(c)
	// 通用 Run 仅依赖 Session 的项目授权与持久化钉版，不再检查 Case Designer 开关。
	in := service.CreateAgentRunInput{SessionID: int64(sessionID), Input: req.Input, DryRun: req.DryRun, ClientRequestID: req.ClientRequestId}
	if req.RevisionOfActionId != nil {
		id := int64(*req.RevisionOfActionId)
		in.RevisionOfActionID = &id
	}
	run, err := s.Runs.Create(actor, in)
	if err != nil {
		respondAgentError(c, s, err)
		return
	}
	if s.OnRunCreated != nil {
		s.OnRunCreated(run.ID)
	}
	info, err := s.runInfoOf(run)
	if err != nil {
		respondAgentError(c, s, err)
		return
	}
	c.JSON(http.StatusAccepted, info)
}

func (s *Server) CancelAgentRun(c *gin.Context, sessionID Id) {
	actor := middleware.GetIdentity(c)
	prior, err := s.CaseDesigner.GetLatestRun(actor, int64(sessionID))
	var priorID int64
	if err == nil && prior != nil {
		priorID = prior.ID
	}
	if err := s.Runs.Cancel(actor, int64(sessionID)); err != nil {
		respondAgentError(c, s, err)
		return
	}
	run, err := s.CaseDesigner.GetCancelledRun(actor, int64(sessionID), priorID)
	if err != nil {
		respondAgentError(c, s, err)
		return
	}
	if s.OnRunCancel != nil {
		s.OnRunCancel(run.ID)
	}
	info, err := s.runInfoOf(run)
	if err != nil {
		respondAgentError(c, s, err)
		return
	}
	c.JSON(http.StatusAccepted, info)
}

func pendingActionInfoOf(action *store.PendingAction, sessionID int64) PendingActionInfo {
	var args map[string]any
	_ = json.Unmarshal([]byte(action.ArgsJSON), &args)
	info := PendingActionInfo{Id: store.ID(action.ID), RunId: store.ID(action.RunID), SessionId: store.ID(sessionID), ToolCallId: action.ToolCallID,
		Revision: action.Revision, ToolName: PendingActionInfoToolName(action.ToolName), Args: args, ArgsSha256: action.ArgsSHA256,
		Status: PendingActionStatus(action.Status), CreatedAt: action.CreatedAt, ExpiresAt: action.ExpiresAt, DecidedAt: action.DecidedAt, ExecutedAt: action.CompletedAt}
	if action.DecidedBy != nil {
		id := store.ID(*action.DecidedBy)
		info.DecidedBy = &id
	}
	if action.DecisionReason != "" {
		info.DecisionReason = &action.DecisionReason
	}
	return info
}

func (s *Server) ListPendingActions(c *gin.Context, sessionID Id) {
	actions, err := s.CaseDesigner.ListPendingActions(middleware.GetIdentity(c), int64(sessionID))
	if err != nil {
		respondAgentError(c, s, err)
		return
	}
	items := make([]PendingActionInfo, 0, len(actions))
	for i := range actions {
		items = append(items, pendingActionInfoOf(&actions[i], int64(sessionID)))
	}
	c.JSON(http.StatusOK, items)
}

func decisionInputOf(req PendingActionDecisionRequest) service.DecisionInput {
	return service.DecisionInput{Decision: string(req.Decision), Revision: req.Revision, ArgsSHA256: req.ArgsSha256, Reason: agentString(req.Reason)}
}

func (s *Server) DecidePendingAction(c *gin.Context, actionID Id) {
	var req PendingActionDecisionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "审批请求参数非法"})
		return
	}
	actor := middleware.GetIdentity(c)
	if err := s.Actions.Decide(actor, int64(actionID), decisionInputOf(req)); err != nil {
		respondAgentError(c, s, err)
		return
	}
	if s.OnActionDecided != nil {
		s.OnActionDecided(int64(actionID))
	}
	action, session, err := s.CaseDesigner.GetPendingAction(actor, int64(actionID))
	if err != nil {
		respondAgentError(c, s, err)
		return
	}
	c.JSON(http.StatusOK, pendingActionInfoOf(action, session.ID))
}

func caseDraftViewOf(view service.CaseDraftView) (CaseDraftView, error) {
	var draft CreateCaseRequest
	if err := json.Unmarshal([]byte(view.Action.ArgsJSON), &draft); err != nil {
		return CaseDraftView{}, err
	}
	out := CaseDraftView{Action: pendingActionInfoOf(&view.Action, 0), Draft: draft}
	if view.Case != nil {
		id := store.ID(view.Case.ID)
		out.CaseId = &id
		out.CaseNo = &view.Case.CaseNo
	}
	return out, nil
}

func (s *Server) ListCaseDrafts(c *gin.Context, sessionID Id) {
	views, err := s.CaseDesigner.ListCaseDrafts(middleware.GetIdentity(c), int64(sessionID))
	if err != nil {
		respondAgentError(c, s, err)
		return
	}
	items := make([]CaseDraftView, 0, len(views))
	for i := range views {
		item, err := caseDraftViewOf(views[i])
		if err != nil {
			s.internalError(c, err)
			return
		}
		item.Action.SessionId = store.ID(sessionID)
		items = append(items, item)
	}
	c.JSON(http.StatusOK, items)
}

func (s *Server) DecideCaseDraft(c *gin.Context, actionID Id) {
	var req PendingActionDecisionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "审批请求参数非法"})
		return
	}
	actor := middleware.GetIdentity(c)
	if err := s.CaseDesigner.DecideCaseDraft(actor, int64(actionID), decisionInputOf(req)); err != nil {
		respondAgentError(c, s, err)
		return
	}
	if s.OnActionDecided != nil {
		s.OnActionDecided(int64(actionID))
	}
	view, err := s.CaseDesigner.GetCaseDraft(actor, int64(actionID))
	if err != nil {
		respondAgentError(c, s, err)
		return
	}
	_, session, err := s.CaseDesigner.GetPendingAction(actor, int64(actionID))
	if err != nil {
		respondAgentError(c, s, err)
		return
	}
	result, err := caseDraftViewOf(*view)
	if err != nil {
		s.internalError(c, err)
		return
	}
	result.Action.SessionId = store.ID(session.ID)
	c.JSON(http.StatusOK, result)
}

func sessionFileInfoOf(file *store.AgentSessionFile) SessionFileInfo {
	info := SessionFileInfo{Id: store.ID(file.ID), SessionId: store.ID(file.SessionID), Kind: SessionFileInfoKind(file.Kind), FileName: file.FileName,
		Size: file.Size, ContentType: file.ContentType, Sha256: file.SHA256, CreatedBy: store.ID(file.UploadedBy), CreatedAt: file.CreatedAt}
	if file.RunID != nil {
		id := store.ID(*file.RunID)
		info.RunId = &id
	}
	return info
}

func (s *Server) ListSessionFiles(c *gin.Context, sessionID Id) {
	files, err := s.CaseDesigner.ListSessionFiles(middleware.GetIdentity(c), int64(sessionID))
	if err != nil {
		respondAgentError(c, s, err)
		return
	}
	items := make([]SessionFileInfo, 0, len(files))
	for i := range files {
		items = append(items, sessionFileInfoOf(&files[i]))
	}
	c.JSON(http.StatusOK, items)
}

func (s *Server) UploadSessionFile(c *gin.Context, sessionID Id) {
	if err := c.Request.ParseMultipartForm(32 << 20); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "multipart 请求非法"})
		return
	}
	header, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "缺少 file"})
		return
	}
	content, err := header.Open()
	if err != nil {
		s.internalError(c, err)
		return
	}
	defer content.Close()
	file, err := s.Files.SaveUpload(middleware.GetIdentity(c), int64(sessionID), service.SessionFileInput{FileName: header.Filename, Size: header.Size, Content: content})
	if err != nil {
		respondAgentError(c, s, err)
		return
	}
	c.JSON(http.StatusCreated, sessionFileInfoOf(file))
}

func (s *Server) DownloadSessionFile(c *gin.Context, fileID Id) {
	file, content, err := s.Files.Open(middleware.GetIdentity(c), int64(fileID))
	if err != nil {
		respondAgentError(c, s, err)
		return
	}
	defer content.Close()
	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": file.FileName}))
	c.Status(http.StatusOK)
	_, _ = io.Copy(c.Writer, content)
}
