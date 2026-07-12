package handler

import (
	"errors"
	"net/http"
	"regexp"
	"sort"
	"strings"

	"github.com/WW-AI-Lab/Agent-RPA/internal/policy"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	"github.com/gin-gonic/gin"
)

var domainPattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9.-]{0,253}[A-Za-z0-9])?$`)

type policyView struct {
	Domain         string   `json:"domain"`
	RatePerSec     float64  `json:"rate_per_sec"`
	MaxConcurrency int      `json:"max_concurrency"`
	ForbiddenZones []string `json:"forbidden_zones"`
	AllowHighRisk  bool     `json:"allow_high_risk"`
	BudgetTokens   int64    `json:"budget_tokens"`
	Source         string   `json:"source"`
}

func listPolicies(deps webapi.Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		if deps.Policies == nil {
			writeFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "policy data source unavailable", nil)
			return
		}
		if !queryOnly(c) {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid policy query", map[string]any{"field": "query"})
			return
		}
		items, err := deps.Policies.List(c.Request.Context())
		if err != nil {
			writeDomainFailure(c, deps, err)
			return
		}
		sort.Slice(items, func(i, j int) bool { return items[i].Domain < items[j].Domain })
		views := make([]policyView, 0, len(items))
		for _, item := range items {
			if item != nil {
				views = append(views, newPolicyView(item, "explicit"))
			}
		}
		etag, err := webapi.ETag(views)
		if err != nil {
			writeDomainFailure(c, deps, err)
			return
		}
		if etagRead(c, etag) {
			return
		}
		writeSuccess(c, deps, http.StatusOK, views, "")
	}
}

func getPolicy(deps webapi.Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		if deps.Policies == nil {
			writeFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "policy data source unavailable", nil)
			return
		}
		if !queryOnly(c) {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid policy query", map[string]any{"field": "query"})
			return
		}
		domain := c.Param("domain")
		if !validDomain(domain) {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid policy query", map[string]any{"field": "domain"})
			return
		}
		item, err := deps.Policies.Get(c.Request.Context(), domain)
		source := "explicit"
		if errors.Is(err, policy.ErrPolicyNotFound) {
			fallback := policy.DefaultPolicy(domain)
			item, source = &fallback, "default"
		} else if err != nil {
			writeDomainFailure(c, deps, err)
			return
		}
		view := newPolicyView(item, source)
		etag, err := webapi.ETag(view)
		if err != nil {
			writeDomainFailure(c, deps, err)
			return
		}
		if etagRead(c, etag) {
			return
		}
		writeSuccess(c, deps, http.StatusOK, view, "")
	}
}

func updatePolicy(deps webapi.Dependencies, cfg webapi.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		if deps.Policies == nil {
			writeFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "policy command capability unavailable", nil)
			return
		}
		if !queryOnly(c) {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid policy", map[string]any{"field": "query"})
			return
		}
		domain := c.Param("domain")
		if !validDomain(domain) {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid policy", map[string]any{"field": "domain"})
			return
		}
		var req webapi.PolicyUpdateRequest
		if err := webapi.DecodeStrictJSON(c.Writer, c.Request, cfg.JSONBodyLimit, &req); err != nil {
			writeDecodeFailure(c, deps, err)
			return
		}
		candidate := &policy.SitePolicy{
			Domain:         domain,
			RatePerSec:     req.RatePerSec,
			MaxConcurrency: req.MaxConcurrency,
			ForbiddenZones: append([]string(nil), req.ForbiddenZones...),
			AllowHighRisk:  req.AllowHighRisk,
			BudgetTokens:   req.BudgetTokens,
		}
		if err := candidate.Validate(); err != nil {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid policy", policyFieldDetails(candidate))
			return
		}

		current, err := deps.Policies.Get(c.Request.Context(), domain)
		source := "explicit"
		if errors.Is(err, policy.ErrPolicyNotFound) {
			defaultPolicy := policy.DefaultPolicy(domain)
			current = &defaultPolicy
			source = "default"
		} else if err != nil {
			writeDomainFailure(c, deps, err)
			return
		}
		currentETag, err := webapi.ETag(newPolicyView(current, source))
		if err != nil {
			writeDomainFailure(c, deps, err)
			return
		}
		if !ifMatch(c.GetHeader("If-Match"), currentETag) {
			writeFailure(c, deps, http.StatusPreconditionFailed, webapi.CodePreconditionFailed, "policy changed", nil)
			return
		}
		if err := deps.Policies.Upsert(c.Request.Context(), candidate); err != nil {
			writeDomainFailure(c, deps, err)
			return
		}
		view := newPolicyView(candidate, "explicit")
		etag, err := webapi.ETag(view)
		if err != nil {
			writeDomainFailure(c, deps, err)
			return
		}
		c.Header("ETag", etag)
		writeSuccess(c, deps, http.StatusOK, view, "")
	}
}

func newPolicyView(item *policy.SitePolicy, source string) policyView {
	return policyView{
		Domain:         item.Domain,
		RatePerSec:     item.RatePerSec,
		MaxConcurrency: item.MaxConcurrency,
		ForbiddenZones: append([]string(nil), item.ForbiddenZones...),
		AllowHighRisk:  item.AllowHighRisk,
		BudgetTokens:   item.BudgetTokens,
		Source:         source,
	}
}

func validDomain(domain string) bool {
	return domainPattern.MatchString(domain) && !strings.Contains(domain, "..")
}

func policyFieldDetails(item *policy.SitePolicy) map[string]any {
	switch {
	case item.Domain == "":
		return map[string]any{"field": "domain"}
	case item.RatePerSec < 0:
		return map[string]any{"field": "rate_per_sec"}
	case item.MaxConcurrency < 0:
		return map[string]any{"field": "max_concurrency"}
	case item.BudgetTokens < 0:
		return map[string]any{"field": "budget_tokens"}
	default:
		return map[string]any{"field": "policy"}
	}
}
