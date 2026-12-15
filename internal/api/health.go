package api

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// GetHealth GET /api/v1/health
func (s *Server) GetHealth(c *gin.Context) {
	c.JSON(http.StatusOK, Health{Status: "ok"})
}
