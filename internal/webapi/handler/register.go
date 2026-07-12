// Package handler 实现 Web Management API endpoint family。共享 ports/DTO
// 由父包 webapi 冻结；本包只做 HTTP 到领域 port 的显式映射。
package handler

import (
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	"github.com/gin-gonic/gin"
)

// Register 返回 route registrar，使 cmd composition root 无需直接 import Gin。
// 各 family 实现后由主 agent 在这里统一注册，避免 sub-agent 并发改路由表。
func Register(deps webapi.Dependencies, cfg webapi.Config, uploadDir string) func(*gin.RouterGroup) {
	return func(group *gin.RouterGroup) {
		RegisterReadRoutes(group, deps)
		// Canonical static prefix must be registered before legacy :skill_ref
		// wildcards so Gin never treats "by-id" as a domain key.
		RegisterSkillByIDReadRoutes(group, deps)
		RegisterSkillByIDTransitionRoute(group, deps, cfg)
		RegisterGovernanceRoutes(group, deps, cfg)
		RegisterDownloadRoutes(group, deps)
		RegisterOptionalRoutes(group, deps, cfg, uploadDir)
	}
}
