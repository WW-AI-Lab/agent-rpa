package handler

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/policy"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
	"github.com/gin-gonic/gin"
)

// RegisterGovernanceRoutes 注册治理查询与命令端点。它不安装安全中间件；
// loopback、same-origin 与 CSRF 门禁由 route group 在调用本函数前统一安装。
func RegisterGovernanceRoutes(group *gin.RouterGroup, deps webapi.Dependencies, cfg webapi.Config) {
	group.POST("/runs", createRun(deps, cfg))
	group.GET("/approvals", listApprovals(deps))
	group.POST("/runs/:run_id/decision", decideRun(deps, cfg))
	group.POST("/skills/:skill_ref/versions/:version/transition", transitionSkill(deps, cfg))
	group.GET("/policies", listPolicies(deps))
	group.GET("/policies/:domain", getPolicy(deps))
	group.PUT("/policies/:domain", updatePolicy(deps, cfg))
	group.GET("/schedules", listSchedules(deps))
	group.GET("/schedules/:id", getSchedule(deps))
	group.PATCH("/schedules/:id", patchSchedule(deps, cfg))
	group.POST("/schedules/:id/fire", fireSchedule(deps))
}

type runCommandView struct {
	RunID           string          `json:"run_id"`
	Status          runmodel.Status `json:"status"`
	Mode            runmodel.Mode   `json:"mode"`
	SkillRef        string          `json:"skill_ref"`
	RejectionReason string          `json:"rejection_reason,omitempty"`
	Escalations     []string        `json:"escalations,omitempty"`
}

func createRun(deps webapi.Dependencies, cfg webapi.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		if deps.RunCommands == nil {
			writeFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "run command capability unavailable", nil)
			return
		}
		if !queryOnly(c) {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid run request", map[string]any{"field": "query"})
			return
		}
		var req webapi.CreateRunRequest
		if err := webapi.DecodeStrictJSON(c.Writer, c.Request, cfg.JSONBodyLimit, &req); err != nil {
			writeDecodeFailure(c, deps, err)
			return
		}
		if field, err := validateCreateRun(req); err != nil {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid run request", map[string]any{"field": field})
			return
		}

		run, err := deps.RunCommands.Submit(c.Request.Context(), orchestrator.ExecRequest{
			Mode:     runmodel.Mode(req.Mode),
			SkillRef: req.SkillRef,
			Inputs:   req.Inputs,
			Tier:     req.Tier,
			Identity: runmodel.Identity{Profile: req.Identity},
			Domain:   req.Domain,
			HighRisk: req.HighRisk,
			Origin:   orchestrator.OriginManual,
		})
		if err != nil {
			writeDomainFailure(c, deps, err)
			return
		}
		if run == nil {
			writeFailure(c, deps, http.StatusInternalServerError, webapi.CodeInternal, "internal error", nil)
			return
		}
		writeSuccess(c, deps, http.StatusCreated, newRunCommandView(run), "")
	}
}

func validateCreateRun(req webapi.CreateRunRequest) (string, error) {
	mode := runmodel.Mode(req.Mode)
	if !mode.Valid() {
		return "mode", fmt.Errorf("invalid mode")
	}
	if !webapi.ValidIdentifier(req.SkillRef) {
		return "skill_ref", fmt.Errorf("invalid skill_ref")
	}
	if !validDomain(req.Domain) {
		return "domain", fmt.Errorf("invalid domain")
	}
	if req.Tier != "" && req.Tier != "T0" && req.Tier != "T1" && req.Tier != "T2" && req.Tier != "T3" {
		return "tier", fmt.Errorf("invalid tier")
	}
	if req.Identity != "" && !webapi.ValidIdentifier(req.Identity) {
		return "identity", fmt.Errorf("invalid identity")
	}
	if field, ok := secretField(req.Inputs, "inputs"); ok {
		return field, fmt.Errorf("plaintext credential")
	}
	return "", nil
}

func secretField(value any, path string) (string, bool) {
	switch v := value.(type) {
	case map[string]any:
		for key, item := range v {
			field := path + "." + key
			if skillpkg.IsCredentialKey(key) {
				s, ok := item.(string)
				if !ok || !isVaultRef(s) {
					return field, true
				}
			}
			if hitPath, hit := secretField(item, field); hit {
				return hitPath, true
			}
		}
	case []any:
		for i, item := range v {
			if hitPath, hit := secretField(item, fmt.Sprintf("%s[%d]", path, i)); hit {
				return hitPath, true
			}
		}
	case string:
		if _, hit := skillpkg.ScanStringForSecret(v); hit && !isVaultRef(v) {
			return path, true
		}
	}
	return "", false
}

func isVaultRef(value string) bool {
	return strings.HasPrefix(value, "%vault:") && strings.HasSuffix(value, "%") && len(value) > len("%vault:%")
}

func newRunCommandView(run *runmodel.Run) runCommandView {
	view := runCommandView{
		RunID:       run.RunID,
		Status:      run.Status,
		Mode:        run.Mode,
		SkillRef:    run.SkillRef,
		Escalations: append([]string(nil), run.Escalations...),
	}
	if run.Status == runmodel.StatusRejected && len(run.Transitions) > 0 {
		view.RejectionReason = run.Transitions[len(run.Transitions)-1].Reason
	}
	return view
}

func requestID(c *gin.Context) string {
	if id := c.Writer.Header().Get(webapi.RequestIDHeader); id != "" {
		return id
	}
	return c.GetHeader(webapi.RequestIDHeader)
}

func writeSuccess(c *gin.Context, deps webapi.Dependencies, status int, data any, nextCursor string) {
	if deps.Redactor != nil {
		data = deps.Redactor.RedactValue(data)
	}
	c.JSON(status, webapi.Envelope{Data: data, Error: nil, Meta: webapi.Meta{RequestID: requestID(c), NextCursor: nextCursor}})
}

func writeFailure(c *gin.Context, deps webapi.Dependencies, status int, code webapi.ErrorCode, message string, details any) {
	if deps.Redactor != nil && details != nil {
		details = deps.Redactor.RedactValue(details)
	}
	c.JSON(status, webapi.Envelope{Data: nil, Error: &webapi.APIError{Code: code, Message: message, Details: details}, Meta: webapi.Meta{RequestID: requestID(c)}})
}

func writeDecodeFailure(c *gin.Context, deps webapi.Dependencies, err error) {
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeFailure(c, deps, http.StatusRequestEntityTooLarge, webapi.CodePayloadTooLarge, "request body too large", nil)
		return
	}
	writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid JSON request", nil)
}

func writeDomainFailure(c *gin.Context, deps webapi.Dependencies, err error) {
	switch {
	case errors.Is(err, runmodel.ErrRunNotFound):
		writeFailure(c, deps, http.StatusNotFound, webapi.CodeRunNotFound, "run not found", nil)
	case errors.Is(err, registry.ErrSkillNotFound), errors.Is(err, registry.ErrVersionNotFound):
		writeFailure(c, deps, http.StatusNotFound, webapi.CodeSkillNotFound, "skill or version not found", nil)
	case errors.Is(err, registry.ErrEvidenceRequired):
		writeFailure(c, deps, http.StatusConflict, webapi.CodeConflict, "skill transition rejected", map[string]any{"reason": "EVIDENCE_REQUIRED"})
	case errors.Is(err, registry.ErrEvidenceFailed):
		writeFailure(c, deps, http.StatusConflict, webapi.CodeConflict, "skill transition rejected", map[string]any{"reason": "EVIDENCE_FAILED"})
	case errors.Is(err, registry.ErrIllegalTransition):
		writeFailure(c, deps, http.StatusConflict, webapi.CodeConflict, "skill transition rejected", map[string]any{"reason": "ILLEGAL_TRANSITION"})
	case errors.Is(err, policy.ErrInvalidPolicy):
		writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid policy", nil)
	case errors.Is(err, orchestrator.ErrTriggerNotFound):
		writeFailure(c, deps, http.StatusNotFound, webapi.CodeNotFound, "schedule not found", nil)
	case errors.Is(err, orchestrator.ErrTriggerDisabled):
		writeFailure(c, deps, http.StatusConflict, webapi.CodeConflict, "schedule disabled", map[string]any{"reason": "TRIGGER_DISABLED"})
	case errors.Is(err, orchestrator.ErrRunNotPaused):
		writeFailure(c, deps, http.StatusConflict, webapi.CodeConflict, "run is not pending approval", nil)
	default:
		writeFailure(c, deps, http.StatusInternalServerError, webapi.CodeInternal, "internal error", nil)
	}
}
