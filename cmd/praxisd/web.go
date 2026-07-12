package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/batch"
	"github.com/WW-AI-Lab/Agent-RPA/internal/config"
	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
	"github.com/WW-AI-Lab/Agent-RPA/internal/mcpserver"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi/adapters"
	artifactadapter "github.com/WW-AI-Lab/Agent-RPA/internal/webapi/artifact"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi/handler"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi/reportstore"
)

func assembleWebAPI(cfg *config.Config, gov *governance, batchSvc *batch.Service, reg *daemon.Registry, logger *slog.Logger) (http.Handler, error) {
	webCfg, err := webapi.ParseConfig(cfg.Adapters, cfg.Daemon.Listen)
	if err != nil {
		return nil, err
	}
	if !webCfg.Enabled {
		logger.Info("web management API disabled", "component", "webapi")
		return nil, nil
	}
	mcpCfg, err := mcpserver.ParseConfig(cfg.Adapters)
	if err != nil {
		return nil, fmt.Errorf("webapi: mcp capability state: %w", err)
	}
	if gov == nil || gov.RunModel == nil || gov.RunManager == nil || gov.Registry == nil || gov.PolicyStore == nil || gov.Scheduler == nil || gov.ObsSvc == nil || gov.ObsSvc.RunStore() == nil || gov.ObsSvc.Monitor() == nil || gov.VaultSvc == nil {
		return nil, fmt.Errorf("webapi: 必需治理数据源未装配")
	}
	startedAt := time.Now().UTC()
	artifactReader, err := artifactadapter.NewFSReader(defaultArtifactsDir())
	if err != nil {
		return nil, fmt.Errorf("webapi: artifact reader: %w", err)
	}
	uploadDir := filepath.Join(defaultDataRoot(), "uploads")
	if err := os.MkdirAll(uploadDir, 0o700); err != nil {
		return nil, fmt.Errorf("webapi: create upload root: %w", err)
	}
	if err := os.Chmod(uploadDir, 0o700); err != nil {
		return nil, fmt.Errorf("webapi: secure upload root: %w", err)
	}
	redactor := webapi.NewOutputRedactor(gov.VaultSvc.Broker().Redactor())
	reportStore, reportErr := reportstore.New(defaultDataRoot(), webCfg)
	if reportErr != nil {
		logger.Warn("batch validation report store unavailable", "component", "webapi")
	}
	skillAdapter := adapters.NewRegistryAdapter(gov.Registry)
	runReader := &webRunReader{store: gov.RunModel}
	batchAdapter := adapters.NewBatchAdapter(adapters.BatchAdapterOptions{
		Service: batchSvc, Skills: gov.Registry, Reports: reportStore, UploadRoot: uploadDir,
		MaxUploadBytes: webCfg.UploadLimit, Redact: redactor.Redact,
	})
	deps := webapi.Dependencies{
		Runs:          runReader,
		RunManagement: runReader,
		RunOverview:   runReader,
		RunCommands:   gov.RunManager,
		Trace:         gov.ObsSvc.RunStore(),
		Metrics:       gov.ObsSvc.RunStore(),
		Approvals:     &webApprovalReader{store: gov.RunModel},
		Skills:        skillAdapter,
		SkillCommands: gov.Registry,
		Batch:         batchAdapter,
		Policies:      gov.PolicyStore,
		Scheduler:     gov.Scheduler,
		System: &webSystemReader{
			version: version, startedAt: startedAt, registry: reg,
			batchAvailable: batchAdapter.Available(), skillsAvailable: true,
			replayTelemetryAvailable: gov.ReplayTelemetryAvailable,
			managementAPIReady:       true,
			cognitionConfigured:      cfg.CognitionConfigured(),
			mcpAvailable:             mcpCfg.Enabled,
			reportsAvailable:         reportStore != nil,
		},
		Redactor:  redactor,
		Artifacts: artifactReader,
		Reports:   reportStore,
	}
	return webapi.NewRouterWithOptions(handler.Register(deps, webCfg, uploadDir), webapi.RouterOptions{
		Config: webCfg, Logger: logger, Redactor: redactor,
	}), nil
}

type pagedRunStore interface {
	ListRunsPage(context.Context, runmodel.RunPageFilter) (runmodel.RunPage, error)
}

type managementRunStore interface {
	ListRunManagementPage(context.Context, runmodel.RunPageFilter) (runmodel.ManagementRunPage, error)
}

type managementRunOverviewStore interface {
	RunManagementOverview(context.Context, runmodel.RunFilter) (runmodel.ManagementRunOverview, error)
}

type webRunReader struct{ store runmodel.Store }

func (r *webRunReader) GetRun(ctx context.Context, id string) (*runmodel.Run, error) {
	return r.store.GetRun(ctx, id)
}

type escalationQueryStore interface {
	CountEscalations(context.Context, runmodel.EscalationFilter) (int, error)
	ListEscalationsPage(context.Context, runmodel.EscalationPageFilter) (runmodel.EscalationPage, error)
}

type webApprovalReader struct{ store runmodel.Store }

func (r *webApprovalReader) CountEscalations(ctx context.Context, f runmodel.EscalationFilter) (int, error) {
	query, ok := r.store.(escalationQueryStore)
	if !ok {
		return 0, fmt.Errorf("webapi: run store 不支持审批计数")
	}
	return query.CountEscalations(ctx, f)
}

func (r *webApprovalReader) ListEscalationsPage(ctx context.Context, f runmodel.EscalationPageFilter) (runmodel.EscalationPage, error) {
	query, ok := r.store.(escalationQueryStore)
	if !ok {
		return runmodel.EscalationPage{}, fmt.Errorf("webapi: run store 不支持审批分页")
	}
	return query.ListEscalationsPage(ctx, f)
}

func (r *webRunReader) ListRunsPage(ctx context.Context, f runmodel.RunPageFilter) (runmodel.RunPage, error) {
	paged, ok := r.store.(pagedRunStore)
	if !ok {
		return runmodel.RunPage{}, fmt.Errorf("webapi: run store 不支持有界分页")
	}
	return paged.ListRunsPage(ctx, f)
}

func (r *webRunReader) ListRunManagementPage(ctx context.Context, f runmodel.RunPageFilter) (webapi.RunManagementPage, error) {
	reader, ok := r.store.(managementRunStore)
	if !ok {
		return webapi.RunManagementPage{}, fmt.Errorf("webapi: run store 不支持管理摘要分页")
	}
	page, err := reader.ListRunManagementPage(ctx, f)
	if err != nil {
		return webapi.RunManagementPage{}, err
	}
	items := make([]webapi.RunManagementSummary, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, webapi.RunManagementSummary{
			Run: item.Run, HealTokenCost: item.HealTokenCost,
			PendingApproval: item.PendingApproval, HasException: item.HasException,
		})
	}
	return webapi.RunManagementPage{Items: items, HasMore: page.HasMore}, nil
}

func (r *webRunReader) RunManagementOverview(ctx context.Context, f runmodel.RunFilter) (webapi.RunManagementOverview, error) {
	reader, ok := r.store.(managementRunOverviewStore)
	if !ok {
		return webapi.RunManagementOverview{}, fmt.Errorf("webapi: run store 不支持管理聚合")
	}
	result, err := reader.RunManagementOverview(ctx, f)
	if err != nil {
		return webapi.RunManagementOverview{}, err
	}
	return webapi.RunManagementOverview{HealTokenCost: result.HealTokenCost}, nil
}

func (r *webRunReader) ListHealEvents(ctx context.Context, id string) ([]*runmodel.HealEvent, error) {
	return r.store.ListHealEvents(ctx, id)
}

func (r *webRunReader) ListEscalations(ctx context.Context, f runmodel.EscalationFilter) ([]*runmodel.Escalation, error) {
	return r.store.ListEscalations(ctx, f)
}

type webSystemReader struct {
	version                  string
	startedAt                time.Time
	registry                 *daemon.Registry
	batchAvailable           bool
	skillsAvailable          bool
	replayTelemetryAvailable bool
	managementAPIReady       bool
	cognitionConfigured      bool
	mcpAvailable             bool
	reportsAvailable         bool
}

func (r *webSystemReader) Snapshot(context.Context) (webapi.SystemSnapshot, error) {
	components := map[string]string{}
	ready := true
	for _, status := range r.registry.Statuses() {
		components[status.Name] = string(status.State)
		if status.State != string(daemon.StateRunning) {
			ready = false
		}
	}
	capabilities := map[string]webapi.CapabilityStatus{
		"skills":             {Status: availability(r.skillsAvailable), Reason: unavailableReason(r.skillsAvailable)},
		"batch":              {Status: availability(r.batchAvailable), Reason: unavailableReason(r.batchAvailable)},
		"mcp":                {Status: availability(r.mcpAvailable), Reason: unavailableReason(r.mcpAvailable)},
		"validation_reports": {Status: availability(r.reportsAvailable), Reason: unavailableReason(r.reportsAvailable)},
	}
	return webapi.SystemSnapshot{
		APIVersion: "v1", ManagementAPIReady: r.managementAPIReady,
		Version: r.version, StartedAt: r.startedAt,
		UptimeSeconds: int64(time.Since(r.startedAt) / time.Second), Ready: ready,
		Components: components,
		DataSources: map[string]webapi.CapabilityStatus{
			"governance":       {Status: webapi.AvailabilityAvailable},
			"observability":    {Status: webapi.AvailabilityAvailable},
			"replay_telemetry": {Status: availability(r.replayTelemetryAvailable), Reason: unavailableReason(r.replayTelemetryAvailable)},
		},
		Capabilities: capabilities,
		Cognition:    webapi.CognitionStatus{Configured: r.cognitionConfigured},
	}, nil
}

func availability(ok bool) webapi.Availability {
	if ok {
		return webapi.AvailabilityAvailable
	}
	return webapi.AvailabilityUnavailable
}

func unavailableReason(ok bool) string {
	if ok {
		return ""
	}
	return "NOT_ASSEMBLED"
}
