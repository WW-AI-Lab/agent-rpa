//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/batch"
	"github.com/WW-AI-Lab/Agent-RPA/internal/config"
	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
	"github.com/WW-AI-Lab/Agent-RPA/internal/observability"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/policy"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

const restartSkillDocument = `{
  "manifest": {
    "skill_ref": "restart@web.example", "version": "1.0.0",
    "site": "web.example", "name": "重启验证", "description": "持久化验证",
    "when_to_use": "仅集成测试", "status": "draft"
  },
  "io": {"inputs": {}, "secrets": [], "output_schema": {"type": "object"}},
  "action_graph": {
    "entry": "n1",
    "nodes": {"n1": {"type": "navigate", "intent": "打开页面", "next": "done",
      "args": {"url": "https://web.example"},
      "assertions": [{"kind": "url_matches", "expr": "web.example"}]}}
  },
  "provenance": {"explored_by": {"model": "fixture", "at": "2026-07-12T00:00:00Z"}}
}`

// TestWebManagementPersistenceAcrossRestart 使用生产共库装配两次，并在第二次
// 装配后经正式 HTTP read endpoints 回查。它是控制面集成证据，不宣称真实
// Chrome/真实站点验收；batch 只验证持久簿记列表，未把进程内 columns anchor
// 误表述为可跨重启聚合/导出。
func TestWebManagementPersistenceAcrossRestart(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	t.Setenv("PRAXIS_DATA_DIR", root)
	dsn := filepath.Join(root, "praxis.db")
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	runtimeCfg, err := core.ParseRuntimeConfig(nil)
	if err != nil {
		t.Fatal(err)
	}

	first, err := assembleGovernance(cfg, dsn, transport.New(runtimeCfg, logger), logger)
	if err != nil {
		t.Fatalf("first assembleGovernance: %v", err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	run := &runmodel.Run{
		RunID: "run_restart", Mode: runmodel.ModeReplay, SkillRef: "restart@web.example",
		Inputs: map[string]any{"secret": "%vault:restart.login%"}, Tier: "T1",
		Status: runmodel.StatusQueued, CreatedAt: now, UpdatedAt: now,
	}
	if err := first.RunModel.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err := first.RunModel.AppendHealEvent(ctx, &runmodel.HealEvent{
		ID: "heal_restart", RunID: run.RunID, Step: "n1", Level: runmodel.HealL1,
		Outcome: runmodel.HealSucceeded, At: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := first.RunModel.AppendEscalation(ctx, &runmodel.Escalation{
		ID: "esc_restart", RunID: run.RunID, Kind: runmodel.EscalationNeedsApproval,
		Reason: runmodel.ReasonHighRiskPending, At: now, Disposition: runmodel.DispositionPending,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := first.Registry.RegisterVersion(ctx, []byte(restartSkillDocument)); err != nil {
		t.Fatalf("RegisterVersion: %v", err)
	}
	if err := first.PolicyStore.Upsert(ctx, &policy.SitePolicy{
		Domain: "restart.example", RatePerSec: 1, MaxConcurrency: 1,
	}); err != nil {
		t.Fatal(err)
	}
	if err := first.ObsSvc.RunStore().SaveTrace(ctx, run.RunID, []observability.StepTrace{{
		NodeID: "n1", Type: "navigate", Intent: "restart trace", Status: "ok",
	}}); err != nil {
		t.Fatal(err)
	}
	if err := first.ObsSvc.RunStore().RecordNetwork(ctx, run.RunID, observability.NetworkEvent{
		URL: "https://restart.example/private?token=hidden", Method: http.MethodGet,
		StatusCode: http.StatusOK, At: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := first.BatchStore.CreateBatch(ctx, &batch.Batch{
		BatchID: "batch_restart", SkillRef: "restart@web.example", Fingerprint: "fp",
		Status: batch.BatchCreated, CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := first.BatchStore.PutRows(ctx, "batch_restart", []*batch.Row{{
		RowID: "1", Line: 2, Inputs: map[string]any{"secret": "%vault:restart.login%"},
		Status: batch.RowPending,
	}}); err != nil {
		t.Fatal(err)
	}
	if err := first.Registry.Close(); err != nil {
		t.Fatalf("close first governance DB: %v", err)
	}

	secondTransport := transport.New(runtimeCfg, logger)
	second, err := assembleGovernance(cfg, dsn, secondTransport, logger)
	if err != nil {
		t.Fatalf("second assembleGovernance/migrations: %v", err)
	}
	t.Cleanup(func() { _ = second.Registry.Close() })

	// Store 级关联回查覆盖批次行；API 级回查覆盖其余管理 family。
	rows, err := second.BatchStore.ListRows(ctx, "batch_restart")
	if err != nil || len(rows) != 1 || rows[0].RowID != "1" {
		t.Fatalf("batch rows after restart = %#v, err=%v", rows, err)
	}
	batchQueue := newBatchQueueAdapter(second.WorkQueue, second.RunModel, second.Registry, 1)
	batchSvc := batch.New(batch.WithRuntime(second.BatchStore, second.Registry, batchQueue, second.RunModel, batchQueue))
	if err := second.Scheduler.Register(orchestrator.Trigger{
		ID: "schedule_restart", Kind: orchestrator.TriggerManual,
		Request: orchestrator.ExecRequest{
			Mode: runmodel.ModeReplay, SkillRef: "restart@web.example", Domain: "web.example",
		},
	}); err != nil {
		t.Fatal(err)
	}
	handler, err := assembleWebAPI(cfg, second, batchSvc, daemon.NewRegistry(logger), logger)
	if err != nil {
		t.Fatalf("assembleWebAPI after restart: %v", err)
	}
	daemonServer := daemon.NewServer("127.0.0.1:7420", daemon.StatusInfo{Version: version},
		daemon.NewRegistry(logger), logger, daemon.WithHandler("/api/v1/", handler))
	daemonServer.SetPhase(daemon.PhaseReady)
	sameListener := daemonServer.Handler()
	for path, marker := range map[string]string{
		"/healthz":                         "ok",
		"/statusz":                         version,
		"/api/v1/runs/run_restart":         "run_restart",
		"/api/v1/runs/run_restart/trace":   "restart trace",
		"/api/v1/runs/run_restart/network": "restart.example",
		"/api/v1/approvals?limit=1":        "esc_restart",
		"/api/v1/skills?limit=1":           "restart@web.example",
		"/api/v1/policies/restart.example": "restart.example",
		"/api/v1/batches?limit=1":          "batch_restart",
	} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:7420"+path, nil)
		req.RemoteAddr = "127.0.0.1:41000"
		rec := httptest.NewRecorder()
		sameListener.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), marker) {
			t.Errorf("GET %s status=%d body=%s, want marker %q", path, rec.Code, rec.Body.String(), marker)
		}
	}

	// 同 listener mutation 链：CSRF/Origin + If-Match 由真实 middleware 和
	// handler 校验；无驱动/无 Cognition 时 Run 与 Scheduler 仍安全收尾。
	csrfToken, csrfCookie := bootstrapWebCSRF(t, sameListener)
	policyGet := webRequest(t, sameListener, http.MethodGet, "/api/v1/policies/restart.example", nil, "", "", "")
	policyBody := []byte(`{"rate_per_sec":2,"max_concurrency":2,"allow_high_risk":false,"budget_tokens":100}`)
	policyPut := webRequest(t, sameListener, http.MethodPut, "/api/v1/policies/restart.example", policyBody,
		csrfToken, csrfCookie, policyGet.Header().Get("ETag"))
	if policyPut.Code != http.StatusOK || !strings.Contains(policyPut.Body.String(), `"rate_per_sec":2`) {
		t.Fatalf("policy PUT status=%d body=%s", policyPut.Code, policyPut.Body.String())
	}

	versionGet := webRequest(t, sameListener, http.MethodGet,
		"/api/v1/skills/restart@web.example/versions/1.0.0", nil, "", "", "")
	transition := webRequest(t, sameListener, http.MethodPost,
		"/api/v1/skills/restart@web.example/versions/1.0.0/transition", []byte(`{"to":"trialing"}`),
		csrfToken, csrfCookie, versionGet.Header().Get("ETag"))
	if transition.Code != http.StatusOK || !strings.Contains(transition.Body.String(), "trialing") {
		t.Fatalf("skill transition status=%d body=%s", transition.Code, transition.Body.String())
	}

	created := webRequest(t, sameListener, http.MethodPost, "/api/v1/runs",
		[]byte(`{"mode":"replay","skill_ref":"restart@web.example","domain":"web.example","inputs":{"credential":"%vault:restart.login%"}}`),
		csrfToken, csrfCookie, "")
	if created.Code != http.StatusCreated || !strings.Contains(created.Body.String(), `"status":"failed"`) {
		t.Fatalf("run create without driver status=%d body=%s", created.Code, created.Body.String())
	}
	fired := webRequest(t, sameListener, http.MethodPost, "/api/v1/schedules/schedule_restart/fire", nil,
		csrfToken, csrfCookie, "")
	if fired.Code != http.StatusCreated ||
		(!strings.Contains(fired.Body.String(), `"status":"failed"`) && !strings.Contains(fired.Body.String(), `"status":"rejected"`)) {
		t.Fatalf("schedule fire without driver status=%d body=%s", fired.Code, fired.Body.String())
	}
}

func bootstrapWebCSRF(t *testing.T, handler http.Handler) (string, string) {
	t.Helper()
	rec := webRequest(t, handler, http.MethodGet, "/api/v1/csrf", nil, "", "", "")
	if rec.Code != http.StatusOK || len(rec.Result().Cookies()) != 1 {
		t.Fatalf("csrf bootstrap status=%d body=%s", rec.Code, rec.Body.String())
	}
	var envelope struct {
		Data struct {
			Token string `json:"csrf_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil || envelope.Data.Token == "" {
		t.Fatalf("csrf bootstrap decode: %v body=%s", err, rec.Body.String())
	}
	return envelope.Data.Token, rec.Result().Cookies()[0].String()
}

func webRequest(t *testing.T, handler http.Handler, method, path string, body []byte, token, cookie, etag string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "http://127.0.0.1:7420"+path, bytes.NewReader(body))
	req.RemoteAddr = "127.0.0.1:41000"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Origin", "http://127.0.0.1:7420")
		req.Header.Set("X-CSRF-Token", token)
		req.Header.Set("Cookie", cookie)
	}
	if etag != "" {
		req.Header.Set("If-Match", etag)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}
