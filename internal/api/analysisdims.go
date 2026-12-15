package api

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/Chen-kaiyuan/Litmus/internal/middleware"
	"github.com/Chen-kaiyuan/Litmus/internal/service"
	"github.com/Chen-kaiyuan/Litmus/internal/store"
)

// 代码分析维度字典接口（M7 页面设置）：权限判定均在 service 层（RequireAdmin，全局
// 管理员专用），handler 只做参数解析、错误映射与视图组装。校验/撞名 409/种子语义见
// service/analysisdims.go 文件头。

// codeDimensionInfoOf 字典行 → API 模型（options 保证非 nil；created_by 种子写入为 null）。
func codeDimensionInfoOf(d *store.AnalysisDimension) CodeDimensionInfo {
	info := CodeDimensionInfo{
		Id: store.ID(d.ID), Key: d.Key, Label: d.Label, Sort: d.Sort,
		Options:   dimensionOptionsOf(d.Options),
		CreatedAt: d.CreatedAt, UpdatedAt: d.UpdatedAt,
	}
	if d.CreatedBy != nil {
		by := store.ID(*d.CreatedBy)
		info.CreatedBy = &by
	}
	return info
}

// ListCodeDimensions GET /api/v1/code/dimensions：字典列表（所有登录用户可读，发起分析页下拉数据源；按 sort 升序）。
func (s *Server) ListCodeDimensions(c *gin.Context) {
	if !middleware.RequireIdentity(c) {
		return
	}
	dims, err := s.CodeDims.ListAnalysisDims(middleware.GetIdentity(c))
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	out := make([]CodeDimensionInfo, 0, len(dims))
	for i := range dims {
		out = append(out, codeDimensionInfoOf(&dims[i]))
	}
	c.JSON(http.StatusOK, out)
}

// CreateCodeDimension POST /api/v1/code/dimensions：新增维度（仅全局管理员；
// key 全局唯一撞名 409；枚举值至少 1 个）。
func (s *Server) CreateCodeDimension(c *gin.Context) {
	if !middleware.RequireIdentity(c) {
		return
	}
	var req CreateCodeDimensionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	in := service.AnalysisDimInput{
		Key: req.Key, Label: req.Label,
		Options: append([]store.DimensionOption(nil), req.Options...),
	}
	if req.Sort != nil {
		in.Sort = *req.Sort
	}
	dim, err := s.CodeDims.CreateAnalysisDim(middleware.GetIdentity(c), in)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusCreated, codeDimensionInfoOf(dim))
}

// UpdateCodeDimension PUT /api/v1/code/dimensions/{dimensionId}：修改维度
// （仅全局管理员；key/label/sort/options 至少其一；options 整体替换）。
func (s *Server) UpdateCodeDimension(c *gin.Context, dimensionId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	dimID, err := store.ParseID(dimensionId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "维度 ID 格式非法"})
		return
	}
	var req UpdateCodeDimensionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "请求体格式错误"})
		return
	}
	if req.Key == nil && req.Label == nil && req.Sort == nil && req.Options == nil {
		c.JSON(http.StatusBadRequest, Error{Message: "至少提供 key / label / sort / options 之一"})
		return
	}
	p := service.AnalysisDimPatch{Key: req.Key, Label: req.Label, Sort: req.Sort}
	if req.Options != nil {
		p.Options = append([]store.DimensionOption(nil), *req.Options...)
	}
	dim, err := s.CodeDims.UpdateAnalysisDim(middleware.GetIdentity(c), dimID, p)
	if err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.JSON(http.StatusOK, codeDimensionInfoOf(dim))
}

// DeleteCodeDimension DELETE /api/v1/code/dimensions/{dimensionId}：删除维度
// （仅全局管理员；无被引用外键，删维度不断历史分析）。
func (s *Server) DeleteCodeDimension(c *gin.Context, dimensionId string) {
	if !middleware.RequireIdentity(c) {
		return
	}
	dimID, err := store.ParseID(dimensionId)
	if err != nil {
		c.JSON(http.StatusBadRequest, Error{Message: "维度 ID 格式非法"})
		return
	}
	if err := s.CodeDims.DeleteAnalysisDim(middleware.GetIdentity(c), dimID); err != nil {
		if !respondServiceError(c, err) {
			s.internalError(c, err)
		}
		return
	}
	c.Status(http.StatusNoContent)
}
