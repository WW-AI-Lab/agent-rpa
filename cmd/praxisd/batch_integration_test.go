//go:build integration

package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/batch"
	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

type batchIntegrationSkills struct{ version *registry.SkillVersion }

func (s *batchIntegrationSkills) GetSkill(context.Context, string) (*registry.Skill, error) {
	return &registry.Skill{SkillRef: s.version.SkillRef, Site: "shop.example"}, nil
}
func (s *batchIntegrationSkills) GetVersion(context.Context, string, string) (*registry.SkillVersion, error) {
	return s.version, nil
}
func (s *batchIntegrationSkills) ListVersions(context.Context, string) ([]*registry.SkillVersion, error) {
	return []*registry.SkillVersion{s.version}, nil
}

type batchIntegrationGate struct {
	mu    sync.Mutex
	calls []orchestrator.AdmissionRequest
}

func (g *batchIntegrationGate) Admit(_ context.Context, req orchestrator.AdmissionRequest) (orchestrator.AdmissionDecision, error) {
	g.mu.Lock()
	g.calls = append(g.calls, req)
	g.mu.Unlock()
	return orchestrator.AdmissionDecision{Admitted: true}, nil
}

type batchIntegrationLease struct{}

func (batchIntegrationLease) ID() string                    { return "lease" }
func (batchIntegrationLease) Release(context.Context) error { return nil }

type batchIntegrationBroker struct{}

func (batchIntegrationBroker) Acquire(context.Context, orchestrator.AcquireRequest) (orchestrator.SessionLease, error) {
	return batchIntegrationLease{}, nil
}

type batchIntegrationRunner struct {
	mu       sync.Mutex
	attempts map[string]int
}

func (r *batchIntegrationRunner) Replay(_ context.Context, req orchestrator.ReplayRequest) (*orchestrator.ReplayResult, error) {
	query, _ := req.Inputs["query"].(string)
	r.mu.Lock()
	r.attempts[query]++
	attempt := r.attempts[query]
	r.mu.Unlock()
	switch query {
	case "retry-once":
		if attempt == 1 {
			return &orchestrator.ReplayResult{FailReason: "transient", TokenCost: 0}, nil
		}
	case "needs-approval":
		if attempt == 1 {
			return &orchestrator.ReplayResult{Escalation: &orchestrator.EscalationSignal{
				Kind: runmodel.EscalationNeedsApproval, Reason: runmodel.ReasonHighRiskPending,
			}}, nil
		}
	}
	return &orchestrator.ReplayResult{
		Succeeded: true, TokenCost: 0, Outputs: map[string]any{"result": "ok:" + query},
	}, nil
}

type batchIntegrationHarness struct {
	db      *sql.DB
	store   batch.Store
	runs    runmodel.Store
	skills  *batchIntegrationSkills
	gate    *batchIntegrationGate
	runner  *batchIntegrationRunner
	mgr     *orchestrator.RunManager
	adapter *batchQueueAdapter
	service *batch.Service
	columns *batch.ColumnSet
}

func newBatchIntegrationHarness(t *testing.T) *batchIntegrationHarness {
	t.Helper()
	db, err := registry.OpenSQLiteDB("file:batch-integration?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	runStore, err := runmodel.NewStoreOn(db)
	if err != nil {
		t.Fatal(err)
	}
	batchStore, err := batch.NewStoreOn(db)
	if err != nil {
		t.Fatal(err)
	}
	pkg := skillpkg.SkillPackage{
		Manifest: skillpkg.Manifest{SkillRef: "search@shop.example", Version: "1.0.0", Site: "shop.example", DefaultTier: "T1"},
		IO: skillpkg.IO{
			Inputs:       map[string]skillpkg.InputSpec{"query": {Type: "string", Required: true}},
			Secrets:      []string{"%vault:shop.login%"},
			OutputSchema: map[string]any{"result": "string"},
		},
	}
	doc, _ := json.Marshal(pkg)
	skills := &batchIntegrationSkills{version: &registry.SkillVersion{
		SkillRef: pkg.Manifest.SkillRef, Version: "1.0.0", Status: skillpkg.StatusPublished, Document: doc,
	}}
	columns, err := batch.DeriveColumns(context.Background(), skills, pkg.Manifest.SkillRef)
	if err != nil {
		t.Fatal(err)
	}
	gate := &batchIntegrationGate{}
	runner := &batchIntegrationRunner{attempts: map[string]int{}}
	mgr := orchestrator.NewRunManager(runStore, gate, batchIntegrationBroker{}, runner,
		orchestrator.WithRunIDGen(func(prefix string) string {
			runner.mu.Lock()
			defer runner.mu.Unlock()
			return fmt.Sprintf("%s_%d", prefix, int64(len(runner.attempts))+time.Now().UnixNano())
		}))
	queue := orchestrator.NewWorkQueue(mgr,
		orchestrator.QueueConfig{MaxRetries: 1, BaseBackoff: time.Nanosecond},
		orchestrator.WithQueueClock(time.Now, func(context.Context, time.Duration) error { return nil }))
	adapter := newBatchQueueAdapter(queue, runStore, skills, 1)
	service := batch.New(batch.WithRuntime(batchStore, skills, adapter, runStore, adapter))
	if err := service.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	adapter.SetOutcomeSink(service.ApplyOutcome)
	mgr.AddRunFinishedListener(adapter.OnRunFinished)
	t.Cleanup(func() { _ = service.Stop(context.Background()); _ = db.Close() })
	return &batchIntegrationHarness{
		db: db, store: batchStore, runs: runStore, skills: skills, gate: gate,
		runner: runner, mgr: mgr, adapter: adapter, service: service, columns: columns,
	}
}

func (h *batchIntegrationHarness) create(t *testing.T, id string, rows []batch.Row) {
	t.Helper()
	if err := h.service.CreateBatch(context.Background(), &batch.Batch{
		BatchID: id, SkillRef: h.columns.SkillRef, Fingerprint: h.columns.Fingerprint,
		Status: batch.BatchCreated, CreatedAt: time.Now(),
	}, rows, h.columns); err != nil {
		t.Fatal(err)
	}
}

func TestBatchRealQueueRunWiringAndRetry(t *testing.T) {
	h := newBatchIntegrationHarness(t)
	h.create(t, "batch-wire", []batch.Row{
		{RowID: "1", Inputs: map[string]any{"query": "ok-a"}, Identity: "acct-a"},
		{RowID: "2", Inputs: map[string]any{"query": "retry-once"}, Identity: "acct-b"},
	})
	if err := h.service.RunBatch(context.Background(), "batch-wire"); err != nil {
		t.Fatal(err)
	}
	b, rows, err := h.service.GetBatch(context.Background(), "batch-wire")
	if err != nil {
		t.Fatal(err)
	}
	if b.Status != batch.BatchCompleted || len(rows) != 2 {
		t.Fatalf("batch=%s rows=%d", b.Status, len(rows))
	}
	for _, row := range rows {
		if row.Status != batch.RowSuccess || row.RunID == "" || row.Version != "1.0.0" {
			t.Errorf("row %+v", row)
		}
	}
	if h.runner.attempts["retry-once"] != 2 {
		t.Fatalf("retry attempts=%d want 2", h.runner.attempts["retry-once"])
	}
	for _, call := range h.gate.calls {
		if call.Origin != orchestrator.OriginQueue || call.Domain != "shop.example" {
			t.Errorf("admission call %+v", call)
		}
	}
}

func TestBatchApprovalDoesNotBlockOtherRows(t *testing.T) {
	h := newBatchIntegrationHarness(t)
	h.create(t, "batch-approval", []batch.Row{
		{RowID: "1", Inputs: map[string]any{"query": "needs-approval"}, Identity: "acct-a"},
		{RowID: "2", Inputs: map[string]any{"query": "ok-b"}, Identity: "acct-b"},
	})
	if err := h.service.RunBatch(context.Background(), "batch-approval"); err != nil {
		t.Fatal(err)
	}
	_, rows, _ := h.service.GetBatch(context.Background(), "batch-approval")
	if rows[0].Status != batch.RowRunning || rows[1].Status != batch.RowSuccess {
		t.Fatalf("approval must not block other row: %+v", rows)
	}
	if rows[0].RunID == "" {
		t.Fatal("approval row missing run_id")
	}
	if _, err := h.mgr.Approve(context.Background(), rows[0].RunID); err != nil {
		t.Fatal(err)
	}
	b, rows, _ := h.service.GetBatch(context.Background(), "batch-approval")
	if b.Status != batch.BatchCompleted || rows[0].Status != batch.RowSuccess {
		t.Fatalf("approval resume failed: batch=%s row=%+v", b.Status, rows[0])
	}
}

func TestBatchRealComponentVisibleInStatusz(t *testing.T) {
	h := newBatchIntegrationHarness(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	reg := daemon.NewRegistry(logger)
	if err := reg.Register(h.service); err != nil {
		t.Fatal(err)
	}
	if err := reg.StartAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer reg.StopAll(context.Background())
	srv := daemon.NewServer("127.0.0.1:0", daemon.StatusInfo{Version: "test"}, reg, logger)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/statusz", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"batch","state":"running"`) {
		t.Fatalf("statusz=%d %s", rec.Code, rec.Body.String())
	}
}
