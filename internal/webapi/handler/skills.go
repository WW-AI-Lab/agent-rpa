package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi/adapters"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
	"github.com/gin-gonic/gin"
)

var skillCursorTime = time.Unix(0, 0).UTC()
var errInvalidLegacySkillRef = errors.New("webapi handler: invalid legacy skill_ref")

type skillListQuery struct {
	Site     string
	Status   skillpkg.Status
	MinTrust *float64
	MaxTrust *float64
	Limit    int
	Cursor   string
}

type skillCursorFilter struct {
	Site     string          `json:"site,omitempty"`
	Status   skillpkg.Status `json:"status,omitempty"`
	MinTrust *float64        `json:"min_trust,omitempty"`
	MaxTrust *float64        `json:"max_trust,omitempty"`
	Limit    int             `json:"limit"`
}

type skillSummaryDTO struct {
	SkillRef         string            `json:"skill_ref"`
	SkillID          string            `json:"skill_id"`
	Site             string            `json:"site"`
	TrustScore       float64           `json:"trust_score"`
	PublishedVersion string            `json:"published_version,omitempty"`
	Links            webapi.SkillLinks `json:"links"`
}

type skillListDTO struct {
	Items []skillSummaryDTO `json:"items"`
}

type skillVersionSummaryDTO struct {
	SkillRef string            `json:"skill_ref"`
	SkillID  string            `json:"skill_id"`
	Version  string            `json:"version"`
	Status   skillpkg.Status   `json:"status"`
	Links    webapi.SkillLinks `json:"links"`
}

type skillEvidenceSummaryDTO struct {
	RunRef        string    `json:"run_ref"`
	AllAssertions bool      `json:"all_assertions"`
	Summary       string    `json:"summary"`
	RecordedAt    time.Time `json:"recorded_at"`
}

type skillVersionReviewDTO struct {
	SkillRef string                   `json:"skill_ref"`
	SkillID  string                   `json:"skill_id"`
	Version  string                   `json:"version"`
	Status   skillpkg.Status          `json:"status"`
	Links    webapi.SkillLinks        `json:"links"`
	Evidence *skillEvidenceSummaryDTO `json:"evidence"`
	Manifest any                      `json:"manifest,omitempty"`
	IO       any                      `json:"io_schema,omitempty"`
	Document any                      `json:"document"`
}

type skillDetailDTO struct {
	SkillRef         string                   `json:"skill_ref"`
	SkillID          string                   `json:"skill_id"`
	Site             string                   `json:"site"`
	TrustScore       float64                  `json:"trust_score"`
	PublishedVersion string                   `json:"published_version,omitempty"`
	Links            webapi.SkillLinks        `json:"links"`
	Versions         []skillVersionSummaryDTO `json:"versions"`
	Review           *skillVersionReviewDTO   `json:"review,omitempty"`
}

type skillRefResolver func(*gin.Context) (string, error)

func registerSkillReadRoutes(group *gin.RouterGroup, deps webapi.Dependencies) {
	group.GET("/skills", listSkills(deps))
	group.GET("/skills/:skill_ref", skillDetail(deps))
	group.GET("/skills/:skill_ref/versions", skillVersions(deps))
	group.GET("/skills/:skill_ref/versions/:version", skillVersion(deps))
	group.GET("/skills/:skill_ref/diff", skillDiff(deps))
}

// RegisterSkillByIDReadRoutes exposes the canonical locator family separately
// from the legacy single-segment routes. The composition root owns when this
// registrar is mounted alongside the frozen shared route table.
func RegisterSkillByIDReadRoutes(group *gin.RouterGroup, deps webapi.Dependencies) {
	group.GET("/skills/by-id/:skill_id", skillDetailByID(deps))
	group.GET("/skills/by-id/:skill_id/versions", skillVersionsByID(deps))
	group.GET("/skills/by-id/:skill_id/versions/:version", skillVersionByID(deps))
	group.GET("/skills/by-id/:skill_id/diff", skillDiffByID(deps))
}

func listSkills(deps webapi.Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		if deps.Skills == nil {
			writeFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "skill catalog unavailable", nil)
			return
		}
		query, fingerprint, err := parseSkillListQuery(c)
		if err != nil {
			code := webapi.CodeInvalidRequest
			if errors.Is(err, webapi.ErrInvalidCursor) {
				code = webapi.CodeInvalidCursor
			}
			writeFailure(c, deps, http.StatusBadRequest, code, "invalid skill query", nil)
			return
		}
		filter := registry.SkillPageFilter{
			Site: query.Site, Status: query.Status, MinTrustScore: query.MinTrust,
			MaxTrustScore: query.MaxTrust, Limit: query.Limit,
		}
		if query.Cursor != "" {
			cursor, err := webapi.DecodeCursor(query.Cursor, fingerprint)
			if err != nil {
				writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidCursor, "invalid cursor", nil)
				return
			}
			filter.AfterSkillRef = cursor.ID
		}
		page, err := deps.Skills.ListSkillsPage(c.Request.Context(), filter)
		if err != nil {
			writeOptionalFailure(c, deps, err)
			return
		}
		items := make([]skillSummaryDTO, 0, len(page.Items))
		for _, item := range page.Items {
			if item != nil {
				skillID, links, err := skillTransport(item.SkillRef, item.PublishedVersion)
				if err != nil {
					writeOptionalFailure(c, deps, err)
					return
				}
				items = append(items, skillSummaryDTO{
					SkillRef: item.SkillRef, SkillID: skillID, Site: item.Site, TrustScore: item.TrustScore,
					PublishedVersion: item.PublishedVersion, Links: links,
				})
			}
		}
		next := ""
		if page.HasMore && len(items) > 0 {
			next, err = webapi.EncodeCursor(webapi.Cursor{At: skillCursorTime, ID: items[len(items)-1].SkillRef}, fingerprint)
			if err != nil {
				writeOptionalFailure(c, deps, err)
				return
			}
		}
		value := skillListDTO{Items: items}
		etag, err := webapi.ETag(redactReadValue(deps, value))
		if err != nil {
			writeOptionalFailure(c, deps, err)
			return
		}
		if etagRead(c, etag) {
			return
		}
		writeSuccess(c, deps, http.StatusOK, value, next)
	}
}

func skillDetail(deps webapi.Dependencies) gin.HandlerFunc {
	return skillDetailFor(deps, legacySkillRef)
}

func skillDetailByID(deps webapi.Dependencies) gin.HandlerFunc {
	return skillDetailFor(deps, decodedSkillRef)
}

func skillDetailFor(deps webapi.Dependencies, resolve skillRefResolver) gin.HandlerFunc {
	return func(c *gin.Context) {
		if deps.Skills == nil {
			writeFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "skill catalog unavailable", nil)
			return
		}
		if !queryOnly(c, "version") {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid skill query", nil)
			return
		}
		skillRef, err := resolve(c)
		if err != nil {
			writeSkillRefFailure(c, deps, err, "invalid skill_ref")
			return
		}
		requestedVersion := c.Query("version")
		if requestedVersion != "" && !webapi.ValidIdentifier(requestedVersion) {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid version", nil)
			return
		}
		skill, err := deps.Skills.GetSkill(c.Request.Context(), skillRef)
		if err != nil {
			writeOptionalFailure(c, deps, err)
			return
		}
		versions, err := deps.Skills.ListVersions(c.Request.Context(), skillRef)
		if err != nil {
			writeOptionalFailure(c, deps, err)
			return
		}
		skillID, links, err := skillTransport(skill.SkillRef, "")
		if err != nil {
			writeOptionalFailure(c, deps, err)
			return
		}
		summaries, err := versionSummaries(skill.SkillRef, versions)
		if err != nil {
			writeOptionalFailure(c, deps, err)
			return
		}
		detail := skillDetailDTO{SkillRef: skill.SkillRef, SkillID: skillID, Site: skill.Site, TrustScore: skill.TrustScore, Links: links, Versions: summaries}
		for _, version := range versions {
			if version != nil && version.Status == skillpkg.StatusPublished &&
				(detail.PublishedVersion == "" || skillpkg.CompareVersions(version.Version, detail.PublishedVersion) > 0) {
				detail.PublishedVersion = version.Version
			}
		}
		selected := requestedVersion
		if selected == "" {
			selected = detail.PublishedVersion
			if selected == "" && len(versions) > 0 && versions[len(versions)-1] != nil {
				selected = versions[len(versions)-1].Version
			}
		}
		if selected != "" {
			version, err := deps.Skills.GetVersion(c.Request.Context(), skillRef, selected)
			if err != nil {
				writeOptionalFailure(c, deps, err)
				return
			}
			detail.Review, err = reviewVersion(version)
			if err != nil {
				writeOptionalFailure(c, deps, err)
				return
			}
			detail.Links = detail.Review.Links
		}
		writeConditionalRead(c, deps, detail, webapi.Meta{RequestID: readRequestID(c)})
	}
}

func skillVersions(deps webapi.Dependencies) gin.HandlerFunc {
	return skillVersionsFor(deps, legacySkillRef)
}

func skillVersionsByID(deps webapi.Dependencies) gin.HandlerFunc {
	return skillVersionsFor(deps, decodedSkillRef)
}

func skillVersionsFor(deps webapi.Dependencies, resolve skillRefResolver) gin.HandlerFunc {
	return func(c *gin.Context) {
		if deps.Skills == nil {
			writeFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "skill catalog unavailable", nil)
			return
		}
		if !queryOnly(c) {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid skill query", nil)
			return
		}
		skillRef, err := resolve(c)
		if err != nil {
			writeSkillRefFailure(c, deps, err, "invalid skill query")
			return
		}
		versions, err := deps.Skills.ListVersions(c.Request.Context(), skillRef)
		if err != nil {
			writeOptionalFailure(c, deps, err)
			return
		}
		skillID, links, err := skillTransport(skillRef, "")
		if err != nil {
			writeOptionalFailure(c, deps, err)
			return
		}
		items, err := versionSummaries(skillRef, versions)
		if err != nil {
			writeOptionalFailure(c, deps, err)
			return
		}
		writeConditionalRead(c, deps, struct {
			SkillRef string                   `json:"skill_ref"`
			SkillID  string                   `json:"skill_id"`
			Links    webapi.SkillLinks        `json:"links"`
			Items    []skillVersionSummaryDTO `json:"items"`
		}{skillRef, skillID, links, items}, webapi.Meta{RequestID: readRequestID(c)})
	}
}

func skillVersion(deps webapi.Dependencies) gin.HandlerFunc {
	return skillVersionFor(deps, legacySkillRef)
}

func skillVersionByID(deps webapi.Dependencies) gin.HandlerFunc {
	return skillVersionFor(deps, decodedSkillRef)
}

func skillVersionFor(deps webapi.Dependencies, resolve skillRefResolver) gin.HandlerFunc {
	return func(c *gin.Context) {
		if deps.Skills == nil {
			writeFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "skill catalog unavailable", nil)
			return
		}
		versionID := c.Param("version")
		if !queryOnly(c) || !webapi.ValidIdentifier(versionID) {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid skill version query", nil)
			return
		}
		skillRef, err := resolve(c)
		if err != nil {
			writeSkillRefFailure(c, deps, err, "invalid skill version query")
			return
		}
		version, err := deps.Skills.GetVersion(c.Request.Context(), skillRef, versionID)
		if err != nil {
			writeOptionalFailure(c, deps, err)
			return
		}
		review, err := reviewVersion(version)
		if err != nil {
			writeOptionalFailure(c, deps, err)
			return
		}
		writeConditionalRead(c, deps, review, webapi.Meta{RequestID: readRequestID(c)})
	}
}

func skillDiff(deps webapi.Dependencies) gin.HandlerFunc {
	return skillDiffFor(deps, legacySkillRef)
}

func skillDiffByID(deps webapi.Dependencies) gin.HandlerFunc {
	return skillDiffFor(deps, decodedSkillRef)
}

func skillDiffFor(deps webapi.Dependencies, resolve skillRefResolver) gin.HandlerFunc {
	return func(c *gin.Context) {
		if deps.Skills == nil {
			writeFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "skill catalog unavailable", nil)
			return
		}
		if !queryOnly(c, "from", "to") || !webapi.ValidIdentifier(c.Query("from")) || !webapi.ValidIdentifier(c.Query("to")) {
			writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, "invalid skill diff query", nil)
			return
		}
		skillRef, err := resolve(c)
		if err != nil {
			writeSkillRefFailure(c, deps, err, "invalid skill diff query")
			return
		}
		diff, err := deps.Skills.GetDiff(c.Request.Context(), skillRef, c.Query("from"), c.Query("to"))
		if err != nil {
			writeOptionalFailure(c, deps, err)
			return
		}
		skillID, links, err := skillTransport(skillRef, "")
		if err != nil {
			writeOptionalFailure(c, deps, err)
			return
		}
		writeConditionalRead(c, deps, struct {
			SkillRef string            `json:"skill_ref"`
			SkillID  string            `json:"skill_id"`
			From     string            `json:"from"`
			To       string            `json:"to"`
			Links    webapi.SkillLinks `json:"links"`
			Diff     *skillpkg.Diff    `json:"diff"`
		}{skillRef, skillID, c.Query("from"), c.Query("to"), links, diff}, webapi.Meta{RequestID: readRequestID(c)})
	}
}

func parseSkillListQuery(c *gin.Context) (skillListQuery, skillCursorFilter, error) {
	if !queryOnly(c, "site", "status", "trust_min", "trust_max", "limit", "cursor") {
		return skillListQuery{}, skillCursorFilter{}, errors.New("invalid query")
	}
	query := skillListQuery{Site: c.Query("site"), Status: skillpkg.Status(c.Query("status")), Cursor: c.Query("cursor")}
	if query.Site != "" && !validDomain(query.Site) {
		return skillListQuery{}, skillCursorFilter{}, errors.New("invalid site")
	}
	if query.Status != "" && !validSkillStatus(query.Status) {
		return skillListQuery{}, skillCursorFilter{}, errors.New("invalid status")
	}
	var err error
	query.MinTrust, err = parseTrust(c.Query("trust_min"))
	if err != nil {
		return skillListQuery{}, skillCursorFilter{}, err
	}
	query.MaxTrust, err = parseTrust(c.Query("trust_max"))
	if err != nil || query.MinTrust != nil && query.MaxTrust != nil && *query.MinTrust > *query.MaxTrust {
		return skillListQuery{}, skillCursorFilter{}, errors.New("invalid trust range")
	}
	query.Limit, err = webapi.NormalizeLimit(c.Query("limit"))
	if err != nil {
		return skillListQuery{}, skillCursorFilter{}, webapi.ErrInvalidCursor
	}
	fingerprint := skillCursorFilter{Site: query.Site, Status: query.Status, MinTrust: query.MinTrust, MaxTrust: query.MaxTrust, Limit: query.Limit}
	if query.Cursor != "" {
		if _, err := webapi.DecodeCursor(query.Cursor, fingerprint); err != nil {
			return skillListQuery{}, skillCursorFilter{}, webapi.ErrInvalidCursor
		}
	}
	return query, fingerprint, nil
}

func parseTrust(raw string) (*float64, error) {
	if raw == "" {
		return nil, nil
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || value < 0 || value > 1 {
		return nil, errors.New("invalid trust score")
	}
	return &value, nil
}

func versionSummaries(skillRef string, versions []*registry.SkillVersion) ([]skillVersionSummaryDTO, error) {
	items := make([]skillVersionSummaryDTO, 0, len(versions))
	for _, version := range versions {
		if version != nil {
			skillID, links, err := skillTransport(skillRef, version.Version)
			if err != nil {
				return nil, err
			}
			items = append(items, skillVersionSummaryDTO{SkillRef: skillRef, SkillID: skillID, Version: version.Version, Status: version.Status, Links: links})
		}
	}
	return items, nil
}

func reviewVersion(version *registry.SkillVersion) (*skillVersionReviewDTO, error) {
	if version == nil {
		return nil, errors.New("nil skill version")
	}
	var document map[string]any
	if err := json.Unmarshal(version.Document, &document); err != nil {
		return nil, err
	}
	skillID, links, err := skillTransport(version.SkillRef, version.Version)
	if err != nil {
		return nil, err
	}
	review := &skillVersionReviewDTO{
		SkillRef: version.SkillRef, Version: version.Version, Status: version.Status,
		SkillID: skillID, Links: links, Manifest: document["manifest"], IO: document["io"], Document: document,
	}
	if version.Evidence != nil {
		review.Evidence = &skillEvidenceSummaryDTO{
			RunRef: version.Evidence.RunRef, AllAssertions: version.Evidence.AllAssertions,
			Summary: version.Evidence.Summary, RecordedAt: version.Evidence.RecordedAt,
		}
	}
	return review, nil
}

func skillTransport(skillRef, version string) (string, webapi.SkillLinks, error) {
	skillID, err := webapi.EncodeSkillID(skillRef)
	if err != nil {
		return "", webapi.SkillLinks{}, err
	}
	links, err := webapi.CanonicalSkillLinks(skillID, version)
	return skillID, links, err
}

func legacySkillRef(c *gin.Context) (string, error) {
	skillRef := c.Param("skill_ref")
	if skillRef == "by-id" || !webapi.ValidIdentifier(skillRef) {
		return "", errInvalidLegacySkillRef
	}
	return skillRef, nil
}

func decodedSkillRef(c *gin.Context) (string, error) {
	return webapi.DecodeSkillID(c.Param("skill_id"))
}

func writeSkillRefFailure(c *gin.Context, deps webapi.Dependencies, err error, legacyMessage string) {
	if errors.Is(err, webapi.ErrInvalidSkillID) {
		writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidSkillID, "invalid skill_id", nil)
		return
	}
	writeFailure(c, deps, http.StatusBadRequest, webapi.CodeInvalidRequest, legacyMessage, nil)
}

func writeOptionalFailure(c *gin.Context, deps webapi.Dependencies, err error) {
	switch {
	case errors.Is(err, adapters.ErrCapabilityUnavailable):
		writeFailure(c, deps, http.StatusServiceUnavailable, webapi.CodeCapabilityUnavailable, "capability unavailable", nil)
	case errors.Is(err, registry.ErrSkillNotFound), errors.Is(err, registry.ErrVersionNotFound):
		writeFailure(c, deps, http.StatusNotFound, webapi.CodeSkillNotFound, "skill or version not found", nil)
	default:
		writeFailure(c, deps, http.StatusInternalServerError, webapi.CodeInternal, "internal error", nil)
	}
}
