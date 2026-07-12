package handler

import (
	"bytes"
	"context"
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
	pageFilter registry.SkillPageFilter
	page       registry.SkillPage
	skill      *registry.Skill
	versions   []*registry.SkillVersion
	diff       *skillpkg.Diff
}

func (f *optionalSkillFake) ListSkillsPage(_ context.Context, filter registry.SkillPageFilter) (registry.SkillPage, error) {
	f.pageFilter = filter
	return f.page, nil
}
func (f *optionalSkillFake) GetSkill(context.Context, string) (*registry.Skill, error) {
	return f.skill, nil
}
func (f *optionalSkillFake) GetVersion(_ context.Context, _, version string) (*registry.SkillVersion, error) {
	for _, item := range f.versions {
		if item.Version == version {
			return item, nil
		}
	}
	return nil, registry.ErrVersionNotFound
}
func (f *optionalSkillFake) ListVersions(context.Context, string) ([]*registry.SkillVersion, error) {
	return f.versions, nil
}
func (f *optionalSkillFake) GetDiff(context.Context, string, string, string) (*skillpkg.Diff, error) {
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
		ReportRef:  "batch-validation://safe-ref",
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
		strings.Contains(rr.Body.String(), "topsecret") || !strings.Contains(rr.Body.String(), "batch-validation://safe-ref") {
		t.Fatalf("status=%d imported=%+v body=%s", rr.Code, fake.imported, rr.Body.String())
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("temporary upload leak entries=%v err=%v", entries, err)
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
