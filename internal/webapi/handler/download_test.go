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
