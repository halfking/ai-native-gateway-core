package api

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/kaixuan/llm-gateway-go/internal/version"
)

// HealthResponse 表示健康检查响应
type HealthResponse struct {
	Status  string `json:"status"`
	Version string `json:"version"`
	Uptime  string `json:"uptime"`
}

// healthStatus 返回服务状态、版本和运行时长
// GET /api/v1/health
func (s *Server) healthStatus(c *gin.Context) {
	// 获取版本信息
	versionStr := version.GetVersion()
	if versionStr == "" {
		// 优雅降级：如果 version 未加载，使用 "unknown"
		versionStr = "unknown"
	}

	// 计算运行时长
	uptime := time.Since(s.startTime)

	// 返回响应
	c.JSON(http.StatusOK, HealthResponse{
		Status:  "ok",
		Version: versionStr,
		Uptime:  uptime.String(),
	})
}
