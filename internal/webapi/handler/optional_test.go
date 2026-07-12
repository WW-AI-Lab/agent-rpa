package handler

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/batch"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi/adapters"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
	"github.com/gin-gonic/gin"
)

type optionalSkillFake struct {
	pageFilter  registry.SkillPageFilter
	page        registry.SkillPage
	skill       *registry.Skill
	versions    []*registry.SkillVersion
	diff        *skillpkg.Diff
	getRefs     []string
	versionRefs []string
	listRefs    []string
	diffRefs    []string
}

func (f *optionalSkillFake) ListSkillsPage(_ context.Context, filter registry.SkillPageFilter) (registry.SkillPage, error) {
	f.pageFilter = filter
	return f.page, nil
}
func (f *optionalSkillFake) GetSkill(_ context.Context, skillRef string) (*registry.Skill, error) {
	f.getRefs = append(f.getRefs, skillRef)
	return f.skill, nil
}
func (f *optionalSkillFake) GetVersion(_ context.Context, skillRef, version string) (*registry.SkillVersion, error) {
	f.versionRefs = append(f.versionRefs, skillRef)
	for _, item := range f.versions {
		if item.Version == version {
			return item, nil
		}
	}
	return nil, registry.ErrVersionNotFound
}
func (f *optionalSkillFake) ListVersions(_ context.Context, skillRef string) ([]*registry.SkillVersion, error) {
	f.listRefs = append(f.listRefs, skillRef)
	return f.versions, nil
}
func (f *optionalSkillFake) GetDiff(_ context.Context, skillRef, _, _ string) (*skillpkg.Diff, error) {
	f.diffRefs = append(f.diffRefs, skillRef)
	return f.diff, nil
}
func (f *optionalSkillFake) GetTrustScore(context.Context, string) (float64, error) {
	return f.skill.TrustScore, nil
}

type optionalBatchFake struct {
	available    bool
	items        []*batch.Batch
	pageFilter   batch.BatchPageFilter
	view         *webapi.BatchView
	imported     webapi.BatchImportRequest
	importExists bool
	artifact     *webapi.Artifact
}

func (f *optionalBatchFake) Available() bool { return f.available }
func (f *optionalBatchFake) GenerateTemplate(context.Context, webapi.BatchTemplateRequest) (*webapi.Artifact, error) {
	return f.artifact, nil
}
func (f *optionalBatchFake) Import(_ context.Context, request webapi.BatchImportRequest) (*webapi.BatchView, error) {
	f.imported = request
	_, err := os.Stat(request.FileRef)
	f.importExists = err == nil && strings.HasPrefix(filepath.Base(request.FileRef), "upload-")
	return f.view, nil
}
func (f *optionalBatchFake) Start(context.Context, string) (*webapi.BatchView, error) {
	return f.view, nil
}
func (f *optionalBatchFake) ListPage(_ context.Context, filter batch.BatchPageFilter) (batch.BatchPage, error) {
	f.pageFilter = filter
	matching := make([]*batch.Batch, 0, len(f.items))
	for _, item := range f.items {
		if filter.Status != "" && item.Status != filter.Status || filter.SkillRef != "" && item.SkillRef != filter.SkillRef {
			continue
		}
		if !filter.AfterCreatedAt.IsZero() && (item.CreatedAt.After(filter.AfterCreatedAt) || item.CreatedAt.Equal(filter.AfterCreatedAt) && item.BatchID >= filter.AfterBatchID) {
			continue
		}
		matching = append(matching, item)
	}
	hasMore := len(matching) > filter.Limit
	if hasMore {
		matching = matching[:filter.Limit]
	}
	return batch.BatchPage{Items: matching, HasMore: hasMore}, nil
}
func (f *optionalBatchFake) Get(context.Context, string) (*webapi.BatchView, error) {
	return f.view, nil
}
func (f *optionalBatchFake) Export(context.Context, string, batch.FileFormat) (*webapi.Artifact, error) {
	return f.artifact, nil
}
func (f *optionalBatchFake) RetryTemplate(context.Context, string) (*webapi.Artifact, error) {
	return f.artifact, nil
}

func optionalRouter(deps webapi.Dependencies, uploadDir string) http.Handler {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	RegisterOptionalRoutes(engine.Group(webapi.APIPrefix), deps, webapi.DefaultConfig(), uploadDir)
	return engine
}

func optionalByIDRouter(deps webapi.Dependencies, uploadDir string) http.Handler {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	group := engine.Group(webapi.APIPrefix)
	RegisterOptionalRoutes(group, deps, webapi.DefaultConfig(), uploadDir)
	RegisterSkillByIDReadRoutes(group, deps)
	return engine
}

func TestSkillsUseBoundedRegistryPageAndStableCursor(t *testing.T) {
	min, max := .2, .8
	fake := &optionalSkillFake{page: registry.SkillPage{Items: []*registry.SkillListing{
		{Skill: registry.Skill{SkillRef: "a@shop", Site: "shop.example", TrustScore: .4}, PublishedVersion: "1.0.0"},
		{Skill: registry.Skill{SkillRef: "b@shop", Site: "shop.example", TrustScore: .7}},
	}, HasMore: true}}
	h := optionalRouter(webapi.Dependencies{Skills: fake}, t.TempDir())
	path := "/api/v1/skills?site=shop.example&status=trialing&trust_min=0.2&trust_max=0.8&limit=2"
	rr, envelope := request(t, h, http.MethodGet, path, "", "")
	if rr.Code != http.StatusOK || envelope.Error != nil || envelope.Meta.NextCursor == "" {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	if fake.pageFilter.Site != "shop.example" || fake.pageFilter.Status != skillpkg.StatusTrialing ||
		fake.pageFilter.MinTrustScore == nil || *fake.pageFilter.MinTrustScore != min ||
		fake.pageFilter.MaxTrustScore == nil || *fake.pageFilter.MaxTrustScore != max || fake.pageFilter.Limit != 2 {
		t.Fatalf("filter=%+v", fake.pageFilter)
	}

	_, envelope = request(t, h, http.MethodGet, path+"&cursor="+envelope.Meta.NextCursor, "", "")
	if fake.pageFilter.AfterSkillRef != "b@shop" {
		t.Fatalf("cursor did not reach registry: %+v", fake.pageFilter)
	}
}

func TestSkillDetailExposesSafeReviewIOAndTrust(t *testing.T) {
	doc := []byte(`{"manifest":{"skill_ref":"buy@shop","version":"1.0.0","site":"shop.example","name":"Buy"},"io":{"inputs":{"query":{"type":"string","required":true}},"secrets":["%vault:shop.password%"],"output_schema":{}},"action_graph":{},"provenance":{}}`)
	fake := &optionalSkillFake{
		skill:    &registry.Skill{SkillRef: "buy@shop", Site: "shop.example", TrustScore: .91},
		versions: []*registry.SkillVersion{{SkillRef: "buy@shop", Version: "1.0.0", Status: skillpkg.StatusPublished, Document: doc}},
	}
	rr, envelope := request(t, optionalRouter(webapi.Dependencies{Skills: fake}, t.TempDir()), http.MethodGet, "/api/v1/skills/buy@shop", "", "")
	if rr.Code != http.StatusOK || envelope.Error != nil || !strings.Contains(string(envelope.Data), `"trust_score":0.91`) ||
		!strings.Contains(string(envelope.Data), `"io_schema"`) || !strings.Contains(string(envelope.Data), `%vault:shop.password%`) {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
}

func TestSkillVersionReviewProvidesUsableETag(t *testing.T) {
	doc := []byte(`{"manifest":{"skill_ref":"buy@shop","version":"1.0.0","site":"shop.example"},"io":{"inputs":{},"secrets":[],"output_schema":{}},"action_graph":{},"provenance":{}}`)
	fake := &optionalSkillFake{versions: []*registry.SkillVersion{{
		SkillRef: "buy@shop", Version: "1.0.0", Status: skillpkg.StatusDraft, Document: doc,
	}}}
	h := optionalRouter(webapi.Dependencies{Skills: fake}, t.TempDir())
	rr, envelope := request(t, h, http.MethodGet, "/api/v1/skills/buy@shop/versions/1.0.0", "", "")
	if rr.Code != http.StatusOK || envelope.Error != nil || rr.Header().Get("ETag") == "" ||
		!strings.Contains(string(envelope.Data), `"version":"1.0.0"`) {
		t.Fatalf("status=%d etag=%q body=%s", rr.Code, rr.Header().Get("ETag"), rr.Body.String())
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/skills/buy@shop/versions/1.0.0", nil)
	req.Header.Set("If-None-Match", rr.Header().Get("ETag"))
	conditional := httptest.NewRecorder()
	h.ServeHTTP(conditional, req)
	if conditional.Code != http.StatusNotModified {
		t.Fatalf("conditional status=%d body=%s", conditional.Code, conditional.Body.String())
	}
}

func TestSkillByIDRoutesPreserveCompleteDomainRef(t *testing.T) {
	refs := []string{
		"folder/search@ecom-x",
		"目录/搜索@跨境店",
		strings.Repeat("a", 250) + "@site",
	}
	doc := []byte(`{"manifest":{},"io":{},"action_graph":{},"provenance":{}}`)
	for _, skillRef := range refs {
		t.Run(skillRef, func(t *testing.T) {
			fake := &optionalSkillFake{
				skill:    &registry.Skill{SkillRef: skillRef, Site: "shop.example", TrustScore: .9},
				versions: []*registry.SkillVersion{{SkillRef: skillRef, Version: "1.0.0", Status: skillpkg.StatusPublished, Document: doc}},
				diff:     &skillpkg.Diff{},
			}
			skillID, err := webapi.EncodeSkillID(skillRef)
			if err != nil {
				t.Fatal(err)
			}
			h := optionalByIDRouter(webapi.Dependencies{Skills: fake}, t.TempDir())
			base := "/api/v1/skills/by-id/" + skillID
			for _, path := range []string{
				base,
				base + "/versions",
				base + "/versions/1.0.0",
				base + "/diff?from=1.0.0&to=1.0.0",
			} {
				rr, envelope := request(t, h, http.MethodGet, path, "", "")
				if rr.Code != http.StatusOK || envelope.Error != nil || !strings.Contains(string(envelope.Data), `"skill_ref":"`+skillRef+`"`) ||
					!strings.Contains(string(envelope.Data), `"skill_id":"`+skillID+`"`) || strings.Contains(string(envelope.Data), "http://") {
					t.Fatalf("path=%s status=%d body=%s", path, rr.Code, rr.Body.String())
				}
			}
			for name, got := range map[string][]string{"get": fake.getRefs, "version": fake.versionRefs, "list": fake.listRefs, "diff": fake.diffRefs} {
				if len(got) == 0 || got[len(got)-1] != skillRef {
					t.Fatalf("%s refs=%q want=%q", name, got, skillRef)
				}
			}
		})
	}
}

func TestSkillByIDRejectsAmbiguitySpacesAndChecksumBeforeRegistry(t *testing.T) {
	fake := &optionalSkillFake{}
	h := optionalByIDRouter(webapi.Dependencies{Skills: fake}, t.TempDir())
	validID, err := webapi.EncodeSkillID("folder/search@ecom-x")
	if err != nil {
		t.Fatal(err)
	}
	broken := validID[:len(validID)-1] + "0"
	if broken == validID {
		broken = validID[:len(validID)-1] + "1"
	}
	unsafeWithValidChecksum := uncheckedSkillID("folder/search @ecom-x")

	for name, tc := range map[string]struct {
		path string
		code webapi.ErrorCode
	}{
		"reserved legacy prefix": {"/api/v1/skills/by-id", webapi.CodeInvalidRequest},
		"damaged checksum":       {"/api/v1/skills/by-id/" + broken, webapi.CodeInvalidSkillID},
		"space in decoded ref":   {"/api/v1/skills/by-id/" + unsafeWithValidChecksum, webapi.CodeInvalidSkillID},
	} {
		t.Run(name, func(t *testing.T) {
			rr, envelope := request(t, h, http.MethodGet, tc.path, "", "")
			if rr.Code != http.StatusBadRequest || envelope.Error == nil || envelope.Error.Code != tc.code {
				t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
			}
			if len(fake.getRefs)+len(fake.versionRefs)+len(fake.listRefs)+len(fake.diffRefs) != 0 {
				t.Fatalf("invalid route reached registry: %+v", fake)
			}
		})
	}
}

func TestSkillReviewEvidenceAbsentPresentAndDeprecated(t *testing.T) {
	recordedAt := time.Date(2026, 7, 12, 10, 30, 0, 0, time.UTC)
	tests := []struct {
		name     string
		status   skillpkg.Status
		evidence *registry.ShadowReplayEvidenceSummary
		want     []string
	}{
		{name: "absent", status: skillpkg.StatusTrialing, want: []string{`"evidence":null`}},
		{name: "present", status: skillpkg.StatusPublished, evidence: &registry.ShadowReplayEvidenceSummary{RunRef: "run_shadow", AllAssertions: true, Summary: "ALL_ASSERTIONS_PASSED", RecordedAt: recordedAt}, want: []string{`"run_ref":"run_shadow"`, `"all_assertions":true`, `"summary":"ALL_ASSERTIONS_PASSED"`, `"recorded_at":"2026-07-12T10:30:00Z"`}},
		{name: "deprecated", status: skillpkg.StatusDeprecated, evidence: &registry.ShadowReplayEvidenceSummary{RunRef: "run_old", AllAssertions: true, Summary: "ALL_ASSERTIONS_PASSED", RecordedAt: recordedAt}, want: []string{`"status":"deprecated"`, `"run_ref":"run_old"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			const skillRef = "folder/search@ecom-x"
			version := &registry.SkillVersion{SkillRef: skillRef, Version: "1.0.0", Status: tt.status, Evidence: tt.evidence, Document: []byte(`{"safe":true}`)}
			fake := &optionalSkillFake{versions: []*registry.SkillVersion{version}}
			skillID, _ := webapi.EncodeSkillID(skillRef)
			rr, envelope := request(t, optionalByIDRouter(webapi.Dependencies{Skills: fake}, t.TempDir()), http.MethodGet, "/api/v1/skills/by-id/"+skillID+"/versions/1.0.0", "", "")
			if rr.Code != http.StatusOK || envelope.Error != nil {
				t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
			}
			for _, want := range tt.want {
				if !strings.Contains(string(envelope.Data), want) {
					t.Fatalf("missing %s body=%s", want, rr.Body.String())
				}
			}
		})
	}
}

func uncheckedSkillID(skillRef string) string {
	raw := []byte(skillRef)
	sum := sha256.Sum256(raw)
	return "sid1." + base64.RawURLEncoding.EncodeToString(raw) + "." + hex.EncodeToString(sum[:8])
}

func TestOptionalSkillGateReturnsStableUnavailableEnvelope(t *testing.T) {
	h := optionalRouter(webapi.Dependencies{Skills: adapters.NewRegistryAdapter(nil)}, t.TempDir())
	rr, envelope := request(t, h, http.MethodGet, "/api/v1/skills?limit=1", "", "")
	if rr.Code != http.StatusServiceUnavailable || envelope.Error == nil || envelope.Error.Code != webapi.CodeCapabilityUnavailable {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
}

func TestBatchListStablePaginationAndTokenProjection(t *testing.T) {
	at := time.Date(2026, 7, 12, 9, 0, 0, 0, time.UTC)
	fake := &optionalBatchFake{available: true, items: []*batch.Batch{
		{BatchID: "batch_c", SkillRef: "buy@shop", Status: batch.BatchCreated, CreatedAt: at},
		{BatchID: "batch_b", SkillRef: "buy@shop", Status: batch.BatchCreated, CreatedAt: at},
		{BatchID: "batch_a", SkillRef: "buy@shop", Status: batch.BatchCreated, CreatedAt: at},
	}}
	h := optionalRouter(webapi.Dependencies{Batch: fake}, t.TempDir())
	rr, first := request(t, h, http.MethodGet, "/api/v1/batches?status=created&limit=2", "", "")
	if rr.Code != http.StatusOK || first.Meta.NextCursor == "" || !strings.Contains(string(first.Data), "batch_c") || !strings.Contains(string(first.Data), "batch_b") {
		t.Fatalf("first status=%d body=%s", rr.Code, rr.Body.String())
	}
	rr, second := request(t, h, http.MethodGet, "/api/v1/batches?status=created&limit=2&cursor="+first.Meta.NextCursor, "", "")
	if rr.Code != http.StatusOK || !strings.Contains(string(second.Data), "batch_a") || strings.Contains(string(second.Data), "batch_b") {
		t.Fatalf("second status=%d body=%s", rr.Code, rr.Body.String())
	}

	fake.view = &webapi.BatchView{
		Batch:  &batch.Batch{BatchID: "batch_c", SkillRef: "buy@shop", Status: batch.BatchCompleted, CreatedAt: at},
		Rows:   []*batch.Row{{RowID: "1", Status: batch.RowSuccess}},
		Result: &batch.Result{Tokens: batch.TokenAccount{ReplayTokens: 0, HealTokens: 17}},
	}
	rr, detail := request(t, h, http.MethodGet, "/api/v1/batches/batch_c", "", "")
	if rr.Code != http.StatusOK || !strings.Contains(string(detail.Data), `"replay_tokens":0`) || !strings.Contains(string(detail.Data), `"heal_tokens":17`) {
		t.Fatalf("detail status=%d body=%s", rr.Code, rr.Body.String())
	}
}

func TestBatchUploadUsesControlledFileRefCleansAndOmitsRawValidation(t *testing.T) {
	dir := t.TempDir()
	fake := &optionalBatchFake{available: true, view: &webapi.BatchView{
		Validation: &batch.RowErrors{Errors: []batch.RowError{{Line: 2, RowID: "1", Column: "query", Reason: "required", Raw: "Bearer topsecret"}}},
		ReportRef:  "vr1.0123456789abcdef0123456789abcdef.0123456789abcdef.csv",
	}}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", "rows.csv")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(part, "query\nphone\n")
	_ = writer.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/batches?skill_ref=buy@shop&dry_run_rows=1", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set(webapi.RequestIDHeader, "req_upload")
	rr := httptest.NewRecorder()
	optionalRouter(webapi.Dependencies{Batch: fake}, dir).ServeHTTP(rr, req)
	if rr.Code != http.StatusUnprocessableEntity || !fake.importExists || fake.imported.Format != batch.FormatCSV ||
		strings.Contains(rr.Body.String(), "topsecret") || !strings.Contains(rr.Body.String(), `"report_id":"vr1.0123456789abcdef0123456789abcdef.0123456789abcdef.csv"`) ||
		!strings.Contains(rr.Body.String(), `"download_url":"/api/v1/batch-validation-reports/vr1.0123456789abcdef0123456789abcdef.0123456789abcdef.csv"`) {
		t.Fatalf("status=%d imported=%+v body=%s", rr.Code, fake.imported, rr.Body.String())
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("temporary upload leak entries=%v err=%v", entries, err)
	}
}

func TestBatchValidationKeepsRowsWhenReportStoreUnavailable(t *testing.T) {
	dir := t.TempDir()
	fake := &optionalBatchFake{available: true, view: &webapi.BatchView{Validation: &batch.RowErrors{Errors: []batch.RowError{{Line: 2, Reason: "required"}}}}}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, _ := writer.CreateFormFile("file", "rows.csv")
	_, _ = io.WriteString(part, "query\n\n")
	_ = writer.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/batches?skill_ref=buy@shop", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	rr := httptest.NewRecorder()
	optionalRouter(webapi.Dependencies{Batch: fake}, dir).ServeHTTP(rr, req)
	if rr.Code != http.StatusUnprocessableEntity || !strings.Contains(rr.Body.String(), `"status":"unavailable"`) || !strings.Contains(rr.Body.String(), `"reason":"REPORT_STORE_UNAVAILABLE"`) || !strings.Contains(rr.Body.String(), `"rows"`) {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
}

func TestBatchGateAndArtifactDownloadContract(t *testing.T) {
	unavailable := &optionalBatchFake{}
	rr, envelope := request(t, optionalRouter(webapi.Dependencies{Batch: unavailable}, t.TempDir()), http.MethodGet, "/api/v1/batches", "", "")
	if rr.Code != http.StatusServiceUnavailable || envelope.Error.Code != webapi.CodeCapabilityUnavailable {
		t.Fatalf("unavailable status=%d body=%s", rr.Code, rr.Body.String())
	}

	fake := &optionalBatchFake{available: true, artifact: &webapi.Artifact{
		Name: "template.csv", ContentType: "text/csv; charset=utf-8", ETag: `"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"`, Size: 6,
		Body: io.NopCloser(strings.NewReader("query\n")),
	}}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/batch/templates", strings.NewReader(`{"skill_ref":"buy@shop","format":"csv"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(webapi.RequestIDHeader, "req_download")
	rr = httptest.NewRecorder()
	optionalRouter(webapi.Dependencies{Batch: fake}, t.TempDir()).ServeHTTP(rr, req)
	if rr.Code != http.StatusOK || rr.Body.String() != "query\n" || rr.Header().Get("X-Content-Type-Options") != "nosniff" ||
		!strings.Contains(rr.Header().Get("Content-Disposition"), "template.csv") {
		t.Fatalf("artifact status=%d headers=%v body=%q", rr.Code, rr.Header(), rr.Body.String())
	}
}
