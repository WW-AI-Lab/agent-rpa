package webapi

import (
	"context"
	"io"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/batch"
	"github.com/WW-AI-Lab/Agent-RPA/internal/observability"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/policy"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

type RunReader interface {
	GetRun(context.Context, string) (*runmodel.Run, error)
	ListRunsPage(context.Context, runmodel.RunPageFilter) (runmodel.RunPage, error)
	ListHealEvents(context.Context, string) ([]*runmodel.HealEvent, error)
	ListEscalations(context.Context, runmodel.EscalationFilter) ([]*runmodel.Escalation, error)
}

type RunManagementSummary struct {
	Run             *runmodel.Run
	HealTokenCost   int64
	PendingApproval bool
	HasException    bool
}

type RunManagementPage struct {
	Items   []RunManagementSummary
	HasMore bool
}

// RunManagementReader returns the page and its event summaries in one bounded
// store operation so handlers never issue per-row queries.
type RunManagementReader interface {
	ListRunManagementPage(context.Context, runmodel.RunPageFilter) (RunManagementPage, error)
}

type RunManagementOverview struct {
	HealTokenCost int64
}

type RunManagementOverviewReader interface {
	RunManagementOverview(context.Context, runmodel.RunFilter) (RunManagementOverview, error)
}

type RunCommander interface {
	Submit(context.Context, orchestrator.ExecRequest) (*runmodel.Run, error)
	Approve(context.Context, string) (*runmodel.Run, error)
	Reject(context.Context, string) (*runmodel.Run, error)
}

type TraceReader interface {
	Trace(context.Context, string) ([]observability.StepTrace, error)
	NetworkSummaries(context.Context, string) ([]observability.NetworkSummary, error)
}

type MetricsReader interface {
	Summary(context.Context, observability.MetricsFilter) (observability.MetricsSummary, error)
}

type ApprovalReader interface {
	CountEscalations(context.Context, runmodel.EscalationFilter) (int, error)
	ListEscalationsPage(context.Context, runmodel.EscalationPageFilter) (runmodel.EscalationPage, error)
}

type SkillReader interface {
	ListSkillsPage(context.Context, registry.SkillPageFilter) (registry.SkillPage, error)
	GetSkill(context.Context, string) (*registry.Skill, error)
	GetVersion(context.Context, string, string) (*registry.SkillVersion, error)
	ListVersions(context.Context, string) ([]*registry.SkillVersion, error)
	GetDiff(context.Context, string, string, string) (*skillpkg.Diff, error)
	GetTrustScore(context.Context, string) (float64, error)
}

type SkillCommander interface {
	TransitionStatus(context.Context, string, string, skillpkg.Status, *registry.ShadowReplayEvidence) error
}

type BatchTemplateRequest struct {
	SkillRef string
	Format   batch.FileFormat
}

type BatchImportRequest struct {
	SkillRef         string
	Format           batch.FileFormat
	FileRef          string
	DryRunRows       int
	KeyColumns       []string
	Identities       []string
	HealBudgetTokens int64
}

type BatchView struct {
	Batch      *batch.Batch
	Rows       []*batch.Row
	Result     *batch.Result
	Validation *batch.RowErrors
	ReportRef  string
	Report     *BatchValidationReport
}

type BatchValidationReport struct {
	Status      Availability `json:"status"`
	Reason      string       `json:"reason,omitempty"`
	ReportID    string       `json:"report_id,omitempty"`
	DownloadURL string       `json:"download_url,omitempty"`
}

// BatchFacade 是 Web adapter 消费的窄接口。上传文件只以受控引用进入此口，
// HTTP 层不得解析 XLSX、写 BATCH_ROW 或直接 Enqueue。
type BatchFacade interface {
	Available() bool
	GenerateTemplate(context.Context, BatchTemplateRequest) (*Artifact, error)
	Import(context.Context, BatchImportRequest) (*BatchView, error)
	Start(context.Context, string) (*BatchView, error)
	ListPage(context.Context, batch.BatchPageFilter) (batch.BatchPage, error)
	Get(context.Context, string) (*BatchView, error)
	Export(context.Context, string, batch.FileFormat) (*Artifact, error)
	RetryTemplate(context.Context, string) (*Artifact, error)
}

type PolicyReaderWriter interface {
	List(context.Context) ([]*policy.SitePolicy, error)
	Get(context.Context, string) (*policy.SitePolicy, error)
	Upsert(context.Context, *policy.SitePolicy) error
}

type SchedulerFacade interface {
	List() []orchestrator.TriggerInfo
	SetEnabled(string, bool) error
	Fire(context.Context, string) (*runmodel.Run, error)
}

type SystemReader interface {
	Snapshot(context.Context) (SystemSnapshot, error)
}

type Redactor interface {
	Redact(string) string
	RedactValue(any) any
}

type Artifact struct {
	Ref         string
	Name        string
	ContentType string
	ETag        string
	Size        int64
	ModTime     time.Time
	Body        io.ReadCloser
}

type ArtifactReader interface {
	Open(context.Context, string, string) (*Artifact, error)
}

type ValidationReportFormat string

const (
	ValidationReportCSV  ValidationReportFormat = "csv"
	ValidationReportXLSX ValidationReportFormat = "xlsx"
)

type ValidationReportInput struct {
	Format      ValidationReportFormat
	ContentType string
	Body        []byte
}

type ValidationReportMetadata struct {
	ReportID    string
	Name        string
	ContentType string
	ETag        string
	Size        int64
	CreatedAt   time.Time
	ExpiresAt   time.Time
}

// ValidationReportStore owns only already-redacted report artifacts. It has no
// listing or arbitrary-ref API.
type ValidationReportStore interface {
	Put(context.Context, ValidationReportInput) (*ValidationReportMetadata, error)
	Open(context.Context, string) (*Artifact, error)
}
