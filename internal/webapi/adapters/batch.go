package adapters

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/batch"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
)

// BatchAdapterOptions are composition-root inputs. UploadRoot must be the same
// private directory passed to webapi.ReceiveMultipartFile.
type BatchAdapterOptions struct {
	Service        *batch.Service
	Skills         batch.SkillReader
	Reports        webapi.ValidationReportStore
	UploadRoot     string
	MaxUploadBytes int64
	Redact         func(string) string
	NewID          func() string
}

// BatchAdapter delegates all template, parsing, validation, bookkeeping,
// dispatch, aggregation and export semantics to internal/batch.
type BatchAdapter struct {
	service        *batch.Service
	skills         batch.SkillReader
	reports        webapi.ValidationReportStore
	uploadRoot     string
	maxUploadBytes int64
	redact         func(string) string
	newID          func() string
}

var _ webapi.BatchFacade = (*BatchAdapter)(nil)

func NewBatchAdapter(options BatchAdapterOptions) *BatchAdapter {
	newID := options.NewID
	if newID == nil {
		newID = randomBatchID
	}
	return &BatchAdapter{
		service: options.Service, skills: options.Skills, reports: options.Reports,
		uploadRoot: options.UploadRoot, maxUploadBytes: options.MaxUploadBytes,
		redact: options.Redact, newID: newID,
	}
}

func (a *BatchAdapter) Available() bool {
	return a != nil && a.service != nil && a.skills != nil
}

func (a *BatchAdapter) GenerateTemplate(ctx context.Context, request webapi.BatchTemplateRequest) (*webapi.Artifact, error) {
	if !a.Available() {
		return nil, ErrCapabilityUnavailable
	}
	columns, err := batch.DeriveColumns(ctx, a.skills, request.SkillRef)
	if err != nil {
		return nil, err
	}
	var data []byte
	switch request.Format {
	case batch.FormatCSV:
		data, err = batch.GenerateCSV(columns, batch.TemplateOptions{})
	case batch.FormatXLSX:
		data, err = batch.GenerateXLSX(columns, batch.TemplateOptions{})
	default:
		return nil, fmt.Errorf("batch template format: %w", webapi.ErrUnsupportedUploadFormat)
	}
	if err != nil {
		return nil, err
	}
	name := "template_" + safeName(request.SkillRef) + "." + string(request.Format)
	return memoryArtifact("batch-template://"+request.SkillRef+"/"+string(request.Format), name, contentType(request.Format), data), nil
}

func (a *BatchAdapter) Import(ctx context.Context, request webapi.BatchImportRequest) (*webapi.BatchView, error) {
	if !a.Available() {
		return nil, ErrCapabilityUnavailable
	}
	data, err := a.readControlledUpload(request.FileRef)
	if err != nil {
		return nil, err
	}
	parsed, err := batch.ParseImport(ctx, a.skills, request.SkillRef, request.Format, data)
	if err != nil {
		return nil, err
	}
	rows, rowErrors := batch.ValidateRows(parsed.Columns, parsed.Rows)
	if rowErrors != nil {
		report, reportErr := validationReport(request.Format, parsed.Columns, rowErrors, parsed.Rows, a.redact)
		view := &webapi.BatchView{Validation: rowErrors}
		if reportErr == nil && a.reports != nil {
			metadata, putErr := a.reports.Put(ctx, webapi.ValidationReportInput{
				Format: validationReportFormat(request.Format), ContentType: contentType(request.Format), Body: report,
			})
			if putErr == nil && metadata != nil {
				view.ReportRef = metadata.ReportID
			}
		}
		return view, nil
	}
	if err := validateBatchOptions(parsed.Columns, request); err != nil {
		return nil, err
	}
	rows = batch.DedupRows(rows, request.KeyColumns)
	spec := &batch.Batch{
		BatchID: a.newID(), SkillRef: request.SkillRef,
		Fingerprint: parsed.Columns.Fingerprint, Status: batch.BatchCreated,
		DryRunRows: request.DryRunRows, KeyColumns: append([]string(nil), request.KeyColumns...),
		Identities: append([]string(nil), request.Identities...), HealBudgetTokens: request.HealBudgetTokens,
		CreatedAt: time.Now().UTC(),
	}
	if spec.BatchID == "" {
		return nil, errors.New("webapi adapter: empty batch id")
	}
	if err := a.service.CreateBatch(ctx, spec, rows, parsed.Columns); err != nil {
		return nil, err
	}
	return a.Get(ctx, spec.BatchID)
}

func (a *BatchAdapter) Start(ctx context.Context, batchID string) (*webapi.BatchView, error) {
	if !a.Available() {
		return nil, ErrCapabilityUnavailable
	}
	if err := a.service.RunBatch(ctx, batchID); err != nil {
		return nil, err
	}
	return a.Get(ctx, batchID)
}

func (a *BatchAdapter) ListPage(ctx context.Context, filter batch.BatchPageFilter) (batch.BatchPage, error) {
	if !a.Available() {
		return batch.BatchPage{}, ErrCapabilityUnavailable
	}
	return a.service.ListBatchesPage(ctx, filter)
}

func (a *BatchAdapter) Get(ctx context.Context, batchID string) (*webapi.BatchView, error) {
	if !a.Available() {
		return nil, ErrCapabilityUnavailable
	}
	spec, rows, err := a.service.GetBatch(ctx, batchID)
	if err != nil {
		return nil, err
	}
	result, err := a.service.AggregateBatch(ctx, batchID, batch.AggregateOptions{Redact: a.redact})
	if err != nil {
		return nil, err
	}
	return &webapi.BatchView{Batch: spec, Rows: rows, Result: result}, nil
}

func (a *BatchAdapter) Export(ctx context.Context, batchID string, format batch.FileFormat) (*webapi.Artifact, error) {
	if !a.Available() {
		return nil, ErrCapabilityUnavailable
	}
	result, err := a.service.AggregateBatch(ctx, batchID, batch.AggregateOptions{Redact: a.redact})
	if err != nil {
		return nil, err
	}
	var data []byte
	switch format {
	case batch.FormatCSV:
		data = batch.ExportCSV(result)
	case batch.FormatJSON:
		data = batch.ExportJSON(result)
	case batch.FormatXLSX:
		data, err = batch.ExportXLSX(result)
	default:
		return nil, fmt.Errorf("batch export format: %w", webapi.ErrUnsupportedUploadFormat)
	}
	if err != nil {
		return nil, err
	}
	return memoryArtifact("batch-export://"+batchID+"/"+string(format), batch.ExportFileName(batchID, format), contentType(format), data), nil
}

func (a *BatchAdapter) RetryTemplate(ctx context.Context, batchID string) (*webapi.Artifact, error) {
	if !a.Available() {
		return nil, ErrCapabilityUnavailable
	}
	view, err := a.Get(ctx, batchID)
	if err != nil {
		return nil, err
	}
	columns, err := batch.DeriveColumns(ctx, a.skills, view.Batch.SkillRef)
	if err != nil {
		return nil, err
	}
	rows := make([]batch.Row, 0, len(view.Rows))
	for _, row := range view.Rows {
		if row != nil {
			rows = append(rows, *row)
		}
	}
	data := batch.RetryTemplateCSV(columns, rows, a.redact)
	return memoryArtifact("batch-retry://"+batchID, batch.RetryFileName(batchID), contentType(batch.FormatCSV), data), nil
}

func (a *BatchAdapter) readControlledUpload(ref string) ([]byte, error) {
	if a.uploadRoot == "" {
		return nil, ErrCapabilityUnavailable
	}
	root, err := filepath.Abs(a.uploadRoot)
	if err != nil {
		return nil, errors.New("webapi adapter: invalid upload root")
	}
	path, err := filepath.Abs(ref)
	if err != nil || filepath.Dir(path) != root || !strings.HasPrefix(filepath.Base(path), "upload-") {
		return nil, errors.New("webapi adapter: uncontrolled upload reference")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, errors.New("webapi adapter: upload unavailable")
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("webapi adapter: uncontrolled upload reference")
	}
	if a.maxUploadBytes > 0 && info.Size() > a.maxUploadBytes {
		return nil, &http.MaxBytesError{Limit: a.maxUploadBytes}
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.New("webapi adapter: upload unavailable")
	}
	defer file.Close()
	openedInfo, err := file.Stat()
	if err != nil || !os.SameFile(info, openedInfo) || !openedInfo.Mode().IsRegular() {
		return nil, errors.New("webapi adapter: upload changed during handoff")
	}
	limit := a.maxUploadBytes
	if limit <= 0 {
		limit = info.Size()
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, errors.New("webapi adapter: upload unavailable")
	}
	if int64(len(data)) > limit {
		return nil, &http.MaxBytesError{Limit: limit}
	}
	return data, nil
}

func validationReport(format batch.FileFormat, columns *batch.ColumnSet, issues *batch.RowErrors, raw []batch.RawRow, redact batch.RedactFunc) ([]byte, error) {
	switch format {
	case batch.FormatCSV:
		return batch.ErrorReportCSV(columns, issues, raw, redact), nil
	case batch.FormatXLSX:
		return batch.ErrorReportXLSX(columns, issues, raw, redact)
	default:
		return nil, fmt.Errorf("batch report format: %w", webapi.ErrUnsupportedUploadFormat)
	}
}

func validationReportFormat(format batch.FileFormat) webapi.ValidationReportFormat {
	switch format {
	case batch.FormatCSV:
		return webapi.ValidationReportCSV
	case batch.FormatXLSX:
		return webapi.ValidationReportXLSX
	default:
		return ""
	}
}

func validateBatchOptions(columns *batch.ColumnSet, request webapi.BatchImportRequest) error {
	if request.DryRunRows < 0 || request.HealBudgetTokens < 0 {
		return errors.New("webapi adapter: invalid batch limits")
	}
	seen := make(map[string]bool, len(request.KeyColumns))
	for _, key := range request.KeyColumns {
		column := columns.Column(key)
		if key == "" || column == nil || column.Identity || seen[key] {
			return errors.New("webapi adapter: invalid key column")
		}
		seen[key] = true
	}
	for _, identity := range request.Identities {
		if !webapi.ValidIdentifier(identity) {
			return errors.New("webapi adapter: invalid identity alias")
		}
	}
	return nil
}

func memoryArtifact(ref, name, mediaType string, data []byte) *webapi.Artifact {
	sum := sha256.Sum256(data)
	return &webapi.Artifact{
		Ref: ref, Name: name, ContentType: mediaType,
		ETag: `"` + hex.EncodeToString(sum[:]) + `"`, Size: int64(len(data)),
		Body: io.NopCloser(bytes.NewReader(data)),
	}
}

func contentType(format batch.FileFormat) string {
	switch format {
	case batch.FormatCSV:
		return "text/csv; charset=utf-8"
	case batch.FormatXLSX:
		return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	case batch.FormatJSON:
		return "application/json"
	default:
		return "application/octet-stream"
	}
}

func safeName(value string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		default:
			return '-'
		}
	}, value)
}

func randomBatchID() string {
	var value [12]byte
	if _, err := rand.Read(value[:]); err != nil {
		return ""
	}
	return "batch_" + hex.EncodeToString(value[:])
}
