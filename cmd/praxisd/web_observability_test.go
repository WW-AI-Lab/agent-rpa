package main

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"github.com/WW-AI-Lab/Agent-RPA/internal/observability"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/internal/vault"
)

type telemetryRunner struct{}

func (telemetryRunner) Replay(context.Context, orchestrator.ReplayRequest) (*orchestrator.ReplayResult, error) {
	return &orchestrator.ReplayResult{Succeeded: true}, nil
}

func (telemetryRunner) ReplayTelemetry(string) ([]interpreter.NodeRecord, []observability.NetworkEvent) {
	return []interpreter.NodeRecord{{NodeID: "n1", Intent: "type secret-value"}}, []observability.NetworkEvent{{
		URL: "https://example.com/path?token=secret-value", Method: "POST", StatusCode: 200,
		RequestHeaders: map[string]string{"Authorization": "Bearer secret-value"},
		RequestBody:    []byte("secret-value"), At: time.Now(),
	}}
}

func TestObservedReplayRunnerPersistsRedactedTelemetry(t *testing.T) {
	redactor := vault.NewRedactor()
	redactor.Register("%vault:test%", "secret-value")
	store, err := observability.OpenRunStore(":memory:", redactor.Redact)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	wrapper := newObservedReplayRunner(telemetryRunner{}, store, func(string, error) {})
	if !wrapper.available {
		t.Fatal("telemetry source should be available")
	}
	if _, err := wrapper.Replay(context.Background(), orchestrator.ReplayRequest{RunID: "r1"}); err != nil {
		t.Fatal(err)
	}
	steps, err := store.Trace(context.Background(), "r1")
	if err != nil || len(steps) != 1 || steps[0].Intent != "type %vault:test%" {
		t.Fatalf("trace=%#v err=%v", steps, err)
	}
	network, err := store.NetworkSummaries(context.Background(), "r1")
	if err != nil || len(network) != 1 || network[0].Domain != "example.com" {
		t.Fatalf("network=%#v err=%v", network, err)
	}
}

type rejectingGate struct{}

func (rejectingGate) Admit(context.Context, orchestrator.AdmissionRequest) (orchestrator.AdmissionDecision, error) {
	return orchestrator.AdmissionDecision{Admitted: false, Reason: "policy"}, nil
}

func TestTerminalListenerRecordsMetric(t *testing.T) {
	runs, err := runmodel.OpenSQLite(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runs.Close() })
	metrics, err := observability.OpenRunStore(":memory:", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = metrics.Close() })
	rm := orchestrator.NewRunManager(runs, rejectingGate{}, nil, nil)
	obs := observability.New(observability.WithRunStore(metrics))
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	attachTerminalObservability(rm, runs, obs, logger, vault.NewRedactor())
	if _, err := rm.Submit(context.Background(), orchestrator.ExecRequest{RunID: "r1", Mode: runmodel.ModeReplay}); err != nil {
		t.Fatal(err)
	}
	summary, err := metrics.Summary(context.Background(), observability.MetricsFilter{})
	if err != nil || summary.Runs != 1 {
		t.Fatalf("summary=%#v err=%v", summary, err)
	}
}
