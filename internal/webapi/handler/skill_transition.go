package handler

import (
	"net/http"
	"strings"

	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
	"github.com/gin-gonic/gin"
)

type skillTransitionView struct {
	SkillRef string            `json:"skill_ref"`
	SkillID  string            `json:"skill_id"`
	Version  string            `json:"version"`
	Status   skillpkg.Status   `json:"status"`
	Links    webapi.SkillLinks `json:"links"`
}

func transitionSkill(deps webapi.Dependencies, cfg webapi.Config) gin.HandlerFunc {
	return transitionSkillFor(deps, cfg, legacySkillRef)
}

// RegisterSkillByIDTransitionRoute keeps the canonical mutation on the same
// protected Gin group as every other write route without changing the shared
// governance route table owned by the composition root.
func RegisterSkillByIDTransitionRoute(group *gin.RouterGroup, deps webapi.Dependencies, cfg webapi.Config) {
	group.POST("/skills/by-id/:skill_id/versions/:version/transition", transitionSkillByID(deps, cfg))
}

func transitionSkillByID(deps webapi.Dependencies, cfg webapi.Config) gin.HandlerFunc {
	return transitionSkillFor(deps, cfg, decodedSkillRef)
}

func transitionSkillFor(deps webapi.Dependencies, cfg webapi.Config, resolve skillRefResolver) gin.HandlerFunc {
	return func(c *gin.Context) {
		if deps.SkillCommands == nil || deps.Skills == nil {
			writeFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "skill command capability unavailable", nil)
			return
		}
		if !queryOnly(c) {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid skill transition", map[string]any{"field": "query"})
			return
		}
		version := c.Param("version")
		if !webapi.ValidIdentifier(version) {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid skill transition", map[string]any{"field": "path"})
			return
		}
		skillRef, err := resolve(c)
		if err != nil {
			writeSkillRefFailure(c, deps, err, "invalid skill transition")
			return
		}
		var req webapi.SkillTransitionRequest
		if err := webapi.DecodeStrictJSON(c.Writer, c.Request, cfg.JSONBodyLimit, &req); err != nil {
			writeDecodeFailure(c, deps, err)
			return
		}
		to := skillpkg.Status(req.To)
		if !validSkillStatus(to) {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid skill transition", map[string]any{"field": "to"})
			return
		}
		if req.Evidence != nil {
			if !webapi.ValidIdentifier(req.Evidence.RunRef) {
				writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid skill transition", map[string]any{"field": "evidence.run_ref"})
				return
			}
			if _, hit := skillpkg.ScanStringForSecret(req.Evidence.Summary); hit {
				writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid skill transition", map[string]any{"field": "evidence.summary"})
				return
			}
		}

		current, err := deps.Skills.GetVersion(c.Request.Context(), skillRef, version)
		if err != nil {
			writeDomainFailure(c, deps, err)
			return
		}
		currentReview, err := reviewVersion(current)
		if err != nil {
			writeDomainFailure(c, deps, err)
			return
		}
		currentETag, err := webapi.ETag(redactReadValue(deps, currentReview))
		if err != nil {
			writeDomainFailure(c, deps, err)
			return
		}
		if !ifMatch(c.GetHeader("If-Match"), currentETag) {
			writeFailure(c, deps, http.StatusPreconditionFailed, webapi.CodePreconditionFailed, "skill version changed", nil)
			return
		}

		var evidence *registry.ShadowReplayEvidence
		if req.Evidence != nil {
			evidence = &registry.ShadowReplayEvidence{
				RunRef:        req.Evidence.RunRef,
				AllAssertions: req.Evidence.AllAssertions,
				Summary:       req.Evidence.Summary,
			}
		}
		if err := deps.SkillCommands.TransitionStatus(c.Request.Context(), skillRef, version, to, evidence); err != nil {
			writeDomainFailure(c, deps, err)
			return
		}
		skillID, links, err := skillTransport(skillRef, version)
		if err != nil {
			writeDomainFailure(c, deps, err)
			return
		}
		view := skillTransitionView{SkillRef: skillRef, SkillID: skillID, Version: version, Status: to, Links: links}
		etag, err := webapi.ETag(view)
		if err != nil {
			writeDomainFailure(c, deps, err)
			return
		}
		c.Header("ETag", etag)
		writeSuccess(c, deps, http.StatusOK, view, "")
	}
}

func validSkillStatus(status skillpkg.Status) bool {
	return status == skillpkg.StatusDraft || status == skillpkg.StatusTrialing || status == skillpkg.StatusPublished || status == skillpkg.StatusDeprecated
}

func ifMatch(header, current string) bool {
	if header == "" {
		return false
	}
	for _, candidate := range strings.Split(header, ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "*" || candidate == current {
			return true
		}
	}
	return false
}
