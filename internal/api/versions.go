package api

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// 版本链接口（MR-5）：列表/详情/diff 读=任意项目成员；restore 写=project_manager+tester
// （同用例矩阵，权限在 service 层判定，handler 只做参数解析与错误映射）。

// respondVersionConflict 乐观锁冲突 → 409 + current_version + 字段级差异数据
// （PATCH 与 restore 共用；冲突响应体见 OpenAPI CaseVersionConflict）。
func respondVersionConflict(c *gin.Context, err error) bool {
	var vc *service.VersionConflictError
	if !errors.As(err, &vc) {
		return false
	}
	conflicts := make([]CaseConflictItem, 0, len(vc.Conflicts))
	for _, d := range vc.Conflicts {
		conflicts = append(conflicts, CaseConflictItem{Field: d.Field, Current: d.Old, Submitted: d.New})
	}
	c.JSON(http.StatusConflict, CaseVersionConflict{
		Message:        "用例已被他人修改，请对比差异后基于当前版本重试",
		CurrentVersion: vc.CurrentVersion,
		Conflicts:      conflicts,
	})
	return true
}

// ListCaseVersions GET /api/v1/cases/{caseId}/versions：版本概要列表（按版本号降序）。
func (s *Server) ListCaseVersions(c *gin.Context, caseId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	caseID, err := store.ParseID(caseId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "用例 ID 格式非法"})
		return
	}
	items, err := s.Cases.ListVersions(middleware.GetIdentity(c), caseID)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	out := make([]CaseVersionInfo, 0, len(items))
	for _, it := range items {
		out = append(out, CaseVersionInfo{
			Version: it.Version, CreatedBy: store.ID(it.CreatedBy), CreatedAt: it.CreatedAt, Title: it.Title,
		})
	}
	c.JSON(http.StatusOK, out)
}

// GetCaseVersion GET /api/v1/cases/{caseId}/versions/{version}：版本详情（完整快照）。
func (s *Server) GetCaseVersion(c *gin.Context, caseId string, version int) {
	if !middleware.RequireIdentity(c) {
		return
	}
	caseID, err := store.ParseID(caseId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "用例 ID 格式非法"})
		return
	}
	detail, err := s.Cases.GetVersion(middleware.GetIdentity(c), caseID, version)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, CaseVersionDetail{
		Version: detail.Version, CreatedBy: store.ID(detail.CreatedBy),
		CreatedAt: detail.CreatedAt, Snapshot: detail.Snapshot,
	})
}

// DiffCaseVersions GET /api/v1/cases/{caseId}/versions/{version}/diff?base={version}：
// 两版本字段级 diff（字段/旧值/新值，只返回差异字段）。
func (s *Server) DiffCaseVersions(c *gin.Context, caseId string, version int, params DiffCaseVersionsParams) {
	if !middleware.RequireIdentity(c) {
		return
	}
	caseID, err := store.ParseID(caseId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "用例 ID 格式非法"})
		return
	}
	changes, err := s.Cases.DiffVersions(middleware.GetIdentity(c), caseID, params.Base, version)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	items := make([]CaseDiffChange, 0, len(changes))
	for _, ch := range changes {
		items = append(items, CaseDiffChange{Field: ch.Field, Old: ch.Old, New: ch.New})
	}
	c.JSON(http.StatusOK, CaseVersionDiff{BaseVersion: params.Base, TargetVersion: version, Changes: items})
}

// RestoreCaseVersion POST /api/v1/cases/{caseId}/restore：回滚到指定版本（生成新版本，历史不改写）。
func (s *Server) RestoreCaseVersion(c *gin.Context, caseId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	caseID, err := store.ParseID(caseId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "用例 ID 格式非法"})
		return
	}
	var req RestoreCaseRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	if req.Version == nil || req.ExpectedVersion == nil {
		c.JSON(http.StatusBadRequest, Error{Message: "缺少必填字段 version / expected_version"})
		return
	}
	tc, err := s.Cases.RestoreVersion(middleware.GetIdentity(c), caseID, *req.Version, *req.ExpectedVersion)
	if err != nil {
		if respondVersionConflict(c, err) {
			return
		}
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, caseInfoOf(tc))
}
