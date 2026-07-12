package handler

import (
	"context"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	artifactresolver "github.com/WW-AI-Lab/Agent-RPA/internal/webapi/artifact"
	"github.com/gin-gonic/gin"
)

func downloadTestEngine(deps webapi.Dependencies) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	engine := gin.New()
	RegisterDownloadRoutes(engine.Group(webapi.APIPrefix), deps)
	return engine
}

func TestArtifactDownloadStreamsWithSafeHeadersAndContentETag(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "run_r1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	content := []byte("\x89PNG\r\n\x1a\ncontrolled-download")
	if err := os.WriteFile(filepath.Join(dir, "step1.png"), content, 0o600); err != nil {
		t.Fatal(err)
	}
	reader, err := artifactresolver.NewFSReader(root)
	if err != nil {
		t.Fatal(err)
	}
	runs := &fakeRunReader{getRun: &runmodel.Run{RunID: "r1", Artifacts: []string{"artifact://run_r1/step1.png"}}}
	engine := downloadTestEngine(webapi.Dependencies{Runs: runs, Artifacts: reader})

	first := performRead(engine, http.MethodGet, "/api/v1/runs/r1/artifacts/step1.png", nil)
	if first.Code != http.StatusOK || first.Body.String() != string(content) {
		t.Fatalf("status=%d body=%q", first.Code, first.Body.Bytes())
	}
	if first.Header().Get("Content-Type") != "image/png" || first.Header().Get("X-Content-Type-Options") != "nosniff" || first.Header().Get("Cache-Control") != "private, max-age=0, must-revalidate" || first.Header().Get("ETag") == "" {
		t.Fatalf("unsafe headers: %#v", first.Header())
	}
	disposition, params, err := mime.ParseMediaType(first.Header().Get("Content-Disposition"))
	if err != nil || disposition != "attachment" || params["filename"] != "step1.png" {
		t.Fatalf("content disposition=%q params=%v err=%v", disposition, params, err)
	}

	notModified := performRead(engine, http.MethodGet, "/api/v1/runs/r1/artifacts/step1.png", map[string]string{"If-None-Match": first.Header().Get("ETag")})
	if notModified.Code != http.StatusNotModified || notModified.Body.Len() != 0 {
		t.Fatalf("304 status=%d body=%q", notModified.Code, notModified.Body.String())
	}
	explicit := performRead(engine, http.MethodGet, "/api/v1/runs/r1/artifacts/step1.png?disposition=attachment", nil)
	if explicit.Code != http.StatusOK {
		t.Fatalf("explicit attachment status=%d body=%q", explicit.Code, explicit.Body.String())
	}
	if disposition, _, err := mime.ParseMediaType(explicit.Header().Get("Content-Disposition")); err != nil || disposition != "attachment" {
		t.Fatalf("explicit content disposition=%q err=%v", disposition, err)
	}
}

func TestArtifactMIMEMismatchReturnsNotPreviewable(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "run_r1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "step1.png"), []byte("<html>not an image</html>"), 0o600); err != nil {
		t.Fatal(err)
	}
	reader, err := artifactresolver.NewFSReader(root)
	if err != nil {
		t.Fatal(err)
	}
	runs := &fakeRunReader{getRun: &runmodel.Run{RunID: "r1", Artifacts: []string{"artifact://run_r1/step1.png"}}}
	recorder := performRead(downloadTestEngine(webapi.Dependencies{Runs: runs, Artifacts: reader}), http.MethodGet, "/api/v1/runs/r1/artifacts/step1.png?disposition=inline", nil)
	if recorder.Code != http.StatusUnprocessableEntity || decodeEnvelope(t, recorder).Error.Code != webapi.CodeArtifactNotPreviewable {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	if recorder.Header().Get("Content-Disposition") != "" || recorder.Header().Get("Content-Security-Policy") != "" {
		t.Fatalf("mismatch exposed render headers: %#v", recorder.Header())
	}
}

func TestArtifactInlinePreviewSupportsGETHEADAnd304(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "run_r1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	content := []byte("\x89PNG\r\n\x1a\nverified-inline")
	if err := os.WriteFile(filepath.Join(dir, "step1.png"), content, 0o600); err != nil {
		t.Fatal(err)
	}
	reader, err := artifactresolver.NewFSReader(root)
	if err != nil {
		t.Fatal(err)
	}
	runs := &fakeRunReader{getRun: &runmodel.Run{RunID: "r1", Artifacts: []string{"artifact://run_r1/step1.png"}}}
	engine := downloadTestEngine(webapi.Dependencies{Runs: runs, Artifacts: reader})
	target := "/api/v1/runs/r1/artifacts/step1.png?disposition=inline"

	get := performRead(engine, http.MethodGet, target, nil)
	if get.Code != http.StatusOK || get.Body.String() != string(content) {
		t.Fatalf("GET status=%d body=%q", get.Code, get.Body.String())
	}
	disposition, params, err := mime.ParseMediaType(get.Header().Get("Content-Disposition"))
	if err != nil || disposition != "inline" || params["filename"] != "step1.png" {
		t.Fatalf("content disposition=%q params=%v err=%v", disposition, params, err)
	}
	if get.Header().Get("Content-Type") != "image/png" || get.Header().Get("X-Content-Type-Options") != "nosniff" || get.Header().Get("Cache-Control") != "private, max-age=0, must-revalidate" || get.Header().Get("Content-Security-Policy") != "default-src 'none'; sandbox" || get.Header().Get("ETag") == "" {
		t.Fatalf("inline headers: %#v", get.Header())
	}

	head := performRead(engine, http.MethodHead, target, nil)
	if head.Code != http.StatusOK || head.Body.Len() != 0 || head.Header().Get("Content-Length") != get.Header().Get("Content-Length") || head.Header().Get("ETag") != get.Header().Get("ETag") {
		t.Fatalf("HEAD status=%d body=%q headers=%#v", head.Code, head.Body.String(), head.Header())
	}

	notModified := performRead(engine, http.MethodHead, target, map[string]string{"If-None-Match": get.Header().Get("ETag")})
	if notModified.Code != http.StatusNotModified || notModified.Body.Len() != 0 || notModified.Header().Get("ETag") != get.Header().Get("ETag") {
		t.Fatalf("HEAD 304 status=%d body=%q headers=%#v", notModified.Code, notModified.Body.String(), notModified.Header())
	}
}

type countingArtifactReader struct {
	calls int
	err   error
}

func (r *countingArtifactReader) Open(context.Context, string, string) (*webapi.Artifact, error) {
	r.calls++
	return nil, r.err
}

func TestArtifactDownloadRejectsTraversalBeforePorts(t *testing.T) {
	runs := &fakeRunReader{}
	artifacts := &countingArtifactReader{}
	engine := downloadTestEngine(webapi.Dependencies{Runs: runs, Artifacts: artifacts})
	for _, target := range []string{
		"/api/v1/runs/r1/artifacts/report.svg",
		"/api/v1/runs/r1/artifacts/%252e%252e%252fstep1.png",
		"/api/v1/runs/r1/artifacts/%2e%2e%5cstep1.png",
		"/api/v1/runs/r1%252fother/artifacts/step1.png",
		"/api/v1/runs/r1/artifacts/step1.png?disposition=download",
		"/api/v1/runs/r1/artifacts/step1.png?disposition=inline&disposition=attachment",
		"/api/v1/runs/r1/artifacts/step1.png?disposition=inline&path=/etc/passwd",
		"/api/v1/runs/r1/artifacts/step1.png?disposition=%zz",
		"/api/v1/runs/r1/artifacts/step1.png?disposition=%69nline",
		"/api/v1/runs/r1/artifacts/step1.png?disposition=inline&&",
	} {
		recorder := performRead(engine, http.MethodGet, target, nil)
		if recorder.Code != http.StatusBadRequest && recorder.Code != http.StatusNotFound {
			t.Fatalf("target=%s status=%d body=%s", target, recorder.Code, recorder.Body.String())
		}
	}
	if runs.getCalls != 0 || artifacts.calls != 0 {
		t.Fatalf("invalid path reached ports: run=%d artifact=%d", runs.getCalls, artifacts.calls)
	}
}

type fixedArtifactReader struct {
	contentType string
	body        string
}

func (r *fixedArtifactReader) Open(_ context.Context, _ string, ref string) (*webapi.Artifact, error) {
	return &webapi.Artifact{
		Ref:         ref,
		Name:        "step1.png",
		ContentType: r.contentType,
		Size:        int64(len(r.body)),
		ETag:        `"` + strings.Repeat("a", 64) + `"`,
		Body:        io.NopCloser(strings.NewReader(r.body)),
	}, nil
}

func TestArtifactInlineRejectsUnverifiedAndNonPreviewableTypes(t *testing.T) {
	types := []string{
		"image/png",
		"image/svg+xml",
		"text/html",
		"application/json",
		"text/csv",
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
		"application/octet-stream",
	}
	for _, contentType := range types {
		t.Run(contentType, func(t *testing.T) {
			runs := &fakeRunReader{getRun: &runmodel.Run{RunID: "r1", Artifacts: []string{"artifact://run_r1/step1.png"}}}
			artifacts := &fixedArtifactReader{contentType: contentType, body: "unverified"}
			recorder := performRead(downloadTestEngine(webapi.Dependencies{Runs: runs, Artifacts: artifacts}), http.MethodGet, "/api/v1/runs/r1/artifacts/step1.png?disposition=inline", nil)
			if recorder.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
			}
			if got := decodeEnvelope(t, recorder).Error.Code; got != webapi.CodeArtifactNotPreviewable {
				t.Fatalf("code=%s body=%s", got, recorder.Body.String())
			}
			if recorder.Header().Get("Content-Disposition") != "" || recorder.Header().Get("Content-Security-Policy") != "" {
				t.Fatalf("rejected preview exposed render headers: %#v", recorder.Header())
			}
		})
	}
}

type replacingArtifactReader struct {
	inner *artifactresolver.FSReader
	path  string
}

func (r *replacingArtifactReader) Open(ctx context.Context, runID, ref string) (*webapi.Artifact, error) {
	controlled, err := r.inner.Open(ctx, runID, ref)
	if err != nil {
		return nil, err
	}
	if err := os.Remove(r.path); err != nil {
		_ = controlled.Body.Close()
		return nil, err
	}
	if err := os.WriteFile(r.path, []byte("\x89PNG\r\n\x1a\nreplacement"), 0o600); err != nil {
		_ = controlled.Body.Close()
		return nil, err
	}
	return controlled, nil
}

func TestArtifactInlineRejectsReplacementBeforeHeaders(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "run_r1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "step1.png")
	if err := os.WriteFile(path, []byte("\x89PNG\r\n\x1a\noriginal"), 0o600); err != nil {
		t.Fatal(err)
	}
	reader, err := artifactresolver.NewFSReader(root)
	if err != nil {
		t.Fatal(err)
	}
	runs := &fakeRunReader{getRun: &runmodel.Run{RunID: "r1", Artifacts: []string{"artifact://run_r1/step1.png"}}}
	artifacts := &replacingArtifactReader{inner: reader, path: path}
	recorder := performRead(downloadTestEngine(webapi.Dependencies{Runs: runs, Artifacts: artifacts}), http.MethodGet, "/api/v1/runs/r1/artifacts/step1.png?disposition=inline", nil)
	if recorder.Code != http.StatusForbidden || decodeEnvelope(t, recorder).Error.Code != webapi.CodeArtifactForbidden {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	if recorder.Header().Get("Content-Disposition") != "" || recorder.Header().Get("Content-Security-Policy") != "" {
		t.Fatalf("replacement exposed render headers: %#v", recorder.Header())
	}
}

func TestArtifactDownloadRequiresReferenceOwnedByRun(t *testing.T) {
	runs := &fakeRunReader{getRun: &runmodel.Run{RunID: "r1", Artifacts: []string{"artifact://run_r2/step1.png"}}}
	artifacts := &countingArtifactReader{}
	recorder := performRead(downloadTestEngine(webapi.Dependencies{Runs: runs, Artifacts: artifacts}), http.MethodGet, "/api/v1/runs/r1/artifacts/step1.png", nil)
	if recorder.Code != http.StatusNotFound || artifacts.calls != 0 {
		t.Fatalf("status=%d artifact_calls=%d body=%s", recorder.Code, artifacts.calls, recorder.Body.String())
	}
	if got := decodeEnvelope(t, recorder).Error.Code; got != webapi.CodeArtifactNotFound {
		t.Fatalf("code=%s", got)
	}
}

func TestArtifactResolverErrorsMapToStableSafeEnvelope(t *testing.T) {
	runs := &fakeRunReader{getRun: &runmodel.Run{RunID: "r1", Artifacts: []string{"artifact://run_r1/step1.png"}}}
	artifacts := &countingArtifactReader{err: &artifactresolver.Error{Kind: artifactresolver.Forbidden, Ref: "artifact://run_r1/step1.png"}}
	recorder := performRead(downloadTestEngine(webapi.Dependencies{Runs: runs, Artifacts: artifacts}), http.MethodGet, "/api/v1/runs/r1/artifacts/step1.png", nil)
	if recorder.Code != http.StatusForbidden || decodeEnvelope(t, recorder).Error.Code != webapi.CodeArtifactForbidden {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	if strings.Contains(recorder.Body.String(), "/private/") || strings.Contains(recorder.Body.String(), "praxis.db") {
		t.Fatalf("response leaked host path: %s", recorder.Body.String())
	}
}

func TestServeDownloadRejectsUnknownMIMEAndFilename(t *testing.T) {
	for _, controlled := range []*webapi.Artifact{
		{Name: "../step1.png", ContentType: "image/png", ETag: `"` + strings.Repeat("a", 64) + `"`, Body: io.NopCloser(strings.NewReader(""))},
		{Name: "step1.png", ContentType: "text/html", ETag: `"` + strings.Repeat("a", 64) + `"`, Body: io.NopCloser(strings.NewReader(""))},
		{Name: "report.exe", ContentType: "application/octet-stream", ETag: `"` + strings.Repeat("a", 64) + `"`, Body: io.NopCloser(strings.NewReader(""))},
	} {
		engine := gin.New()
		engine.GET("/download", func(c *gin.Context) {
			if err := ServeDownload(c, controlled); err != nil {
				c.Status(http.StatusInternalServerError)
			}
		})
		recorder := performRead(engine, http.MethodGet, "/download", nil)
		if recorder.Code != http.StatusInternalServerError || recorder.Body.Len() != 0 {
			t.Fatalf("artifact=%+v status=%d body=%q", controlled, recorder.Code, recorder.Body.String())
		}
	}
}
