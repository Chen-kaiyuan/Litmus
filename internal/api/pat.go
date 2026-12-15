package api

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// CreatePat POST /api/v1/pat：生成 litmus_<32位随机> 明文令牌（仅本次返回），库内只存 SHA-256 哈希。
func (s *Server) CreatePat(c *gin.Context) {
	if !middleware.RequireIdentity(c) {
		return
	}
	var req CreatePatRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	scopes := []string{}
	if req.Scopes != nil {
		scopes = *req.Scopes
	}
	id := middleware.GetIdentity(c)
	if id.Source != service.SourceWeb {
		c.JSON(http.StatusForbidden, Error{Message: "PAT 不能用于签发新令牌"})
		return
	}
	pat, token, err := s.Auth.CreatePAT(id.UserID, req.Name, scopes)
	if err != nil {
		if errors.Is(err, service.ErrInvalidArgument) || errors.Is(err, service.ErrInvalidScope) {
			c.JSON(http.StatusBadRequest, Error{Message: err.Error()})
			return
		}
		s.internalError(c, err)
		return
	}
	c.JSON(http.StatusCreated, PatCreated{
		Id: store.ID(pat.ID), Name: pat.Name, Scopes: scopes, Token: token, CreatedAt: pat.CreatedAt,
	})
}

// ListPats GET /api/v1/pat：当前用户 PAT 列表（不含明文）。
func (s *Server) ListPats(c *gin.Context) {
	if !middleware.RequireIdentity(c) {
		return
	}
	id := middleware.GetIdentity(c)
	pats, err := s.Auth.ListPATs(id.UserID)
	if err != nil {
		s.internalError(c, err)
		return
	}
	out := make([]PatInfo, 0, len(pats))
	for _, p := range pats {
		out = append(out, PatInfo{
			Id: store.ID(p.ID), Name: p.Name, Scopes: p.Scopes,
			LastUsedAt: p.LastUsedAt, RevokedAt: p.RevokedAt, CreatedAt: p.CreatedAt,
		})
	}
	c.JSON(http.StatusOK, out)
}

// RevokePat DELETE /api/v1/pat/{id}：吊销（置 revoked_at，已吊销幂等，之后不可再用于鉴权）。
func (s *Server) RevokePat(c *gin.Context, id string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	patID, err := store.ParseID(id)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "PAT ID 格式非法"})
		return
	}
	ident := middleware.GetIdentity(c)
	if err := s.Auth.RevokePAT(ident.UserID, patID); err != nil {
		if errors.Is(err, service.ErrNotFound) {
			c.JSON(http.StatusNotFound, Error{Message: "PAT 不存在或不属于当前用户"})
			return
		}
		s.internalError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
