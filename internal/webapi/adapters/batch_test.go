package adapters

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/batch"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

type batchSkillStub struct {
	version *registry.SkillVersion
}

type reportStoreStub struct {
	input webapi.ValidationReportInput
	meta  *webapi.ValidationReportMetadata
	err   error
}

func (s *reportStoreStub) Put(_ context.Context, input webapi.ValidationReportInput) (*webapi.ValidationReportMetadata, error) {
	s.input = input
	return s.meta, s.err
}

func (s *reportStoreStub) Open(context.Context, string) (*webapi.Artifact, error) {
	return nil, errors.New("unused")
}

func (s *batchSkillStub) GetSkill(context.Context, string) (*registry.Skill, error) {
	return &registry.Skill{SkillRef: s.version.SkillRef}, nil
}
func (s *batchSkillStub) GetVersion(context.Context, string, string) (*registry.SkillVersion, error) {
	return s.version, nil
}
func (s *batchSkillStub) ListVersions(context.Context, string) ([]*registry.SkillVersion, error) {
	return []*registry.SkillVersion{s.version}, nil
}

func TestBatchAdapterTemplateDelegatesToBatchAndReturnsControlledArtifact(t *testing.T) {
	doc := []byte(`{"manifest":{"skill_ref":"buy@shop","version":"1.0.0"},"io":{"inputs":{"query":{"type":"string","required":true}},"secrets":[],"output_schema":{}},"action_graph":{},"provenance":{}}`)
	skills := &batchSkillStub{version: &registry.SkillVersion{SkillRef: "buy@shop", Version: "1.0.0", Status: skillpkg.StatusPublished, Document: doc}}
	adapter := NewBatchAdapter(BatchAdapterOptions{Service: batch.New(), Skills: skills, UploadRoot: t.TempDir()})
	artifact, err := adapter.GenerateTemplate(context.Background(), webapi.BatchTemplateRequest{SkillRef: "buy@shop", Format: batch.FormatCSV})
	if err != nil {
		t.Fatal(err)
	}
	defer artifact.Body.Close()
	data, err := io.ReadAll(artifact.Body)
	if err != nil || !strings.HasPrefix(string(data), "query\n") || artifact.Name != "template_buy-shop.csv" || artifact.ETag == "" {
		t.Fatalf("artifact=%+v data=%q err=%v", artifact, data, err)
	}
}

func TestBatchAdapterAcceptsOnlyReceiveMultipartStylePrivateRefs(t *testing.T) {
	root := t.TempDir()
	adapter := NewBatchAdapter(BatchAdapterOptions{Service: batch.New(), Skills: &batchSkillStub{}, UploadRoot: root, MaxUploadBytes: 16})
	controlled := filepath.Join(root, "upload-123")
	if err := os.WriteFile(controlled, []byte("safe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if data, err := adapter.readControlledUpload(controlled); err != nil || string(data) != "safe" {
		t.Fatalf("controlled data=%q err=%v", data, err)
	}
	outside := filepath.Join(t.TempDir(), "upload-456")
	_ = os.WriteFile(outside, []byte("unsafe"), 0o600)
	if _, err := adapter.readControlledUpload(outside); err == nil {
		t.Fatal("outside upload reference accepted")
	}
	public := filepath.Join(root, "upload-public")
	_ = os.WriteFile(public, []byte("unsafe"), 0o644)
	if _, err := adapter.readControlledUpload(public); err == nil {
		t.Fatal("non-private upload reference accepted")
	}
}

func TestBatchAdapterUnavailableGateKeepsPageSchema(t *testing.T) {
	page, err := NewBatchAdapter(BatchAdapterOptions{}).ListPage(context.Background(), batch.BatchPageFilter{Limit: 1})
	if !errors.Is(err, ErrCapabilityUnavailable) || page.Items != nil || page.HasMore {
		t.Fatalf("page=%+v err=%v", page, err)
	}
}

func TestBatchAdapterPersistsValidationReportAndReturnsOpaqueID(t *testing.T) {
	root := t.TempDir()
	upload := filepath.Join(root, "upload-invalid")
	if err := os.WriteFile(upload, []byte("query,topN,_row_id\nok,secret,row-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc := []byte(`{"manifest":{"skill_ref":"buy@shop","version":"1.0.0"},"io":{"inputs":{"query":{"type":"string","required":true},"topN":{"type":"int"}},"secrets":[],"output_schema":{}},"action_graph":{},"provenance":{}}`)
	skills := &batchSkillStub{version: &registry.SkillVersion{SkillRef: "buy@shop", Version: "1.0.0", Status: skillpkg.StatusPublished, Document: doc}}
	meta := &webapi.ValidationReportMetadata{ReportID: "vr1.0123456789abcdef0123456789abcdef.0123456789abcdef.csv", Name: "batch-validation-report.csv", ContentType: "text/csv; charset=utf-8", ETag: `"` + strings.Repeat("a", 64) + `"`, Size: 10, CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour)}
	reports := &reportStoreStub{meta: meta}
	adapter := NewBatchAdapter(BatchAdapterOptions{Service: batch.New(), Skills: skills, Reports: reports, UploadRoot: root, MaxUploadBytes: 1 << 20, Redact: func(value string) string { return strings.ReplaceAll(value, "secret", "[redacted]") }})
	view, err := adapter.Import(context.Background(), webapi.BatchImportRequest{SkillRef: "buy@shop", Format: batch.FormatCSV, FileRef: upload})
	if err != nil {
		t.Fatal(err)
	}
	if view == nil || view.Validation == nil || len(view.Validation.Errors) == 0 || view.ReportRef != meta.ReportID {
		t.Fatalf("validation view=%+v", view)
	}
	if reports.input.Format != webapi.ValidationReportCSV || reports.input.ContentType != "text/csv; charset=utf-8" || len(reports.input.Body) == 0 {
		t.Fatalf("report input=%+v", reports.input)
	}
	if strings.Contains(string(reports.input.Body), upload) {
		t.Fatalf("report leaked upload path: %q", reports.input.Body)
	}
	if strings.Contains(string(reports.input.Body), "secret") || !strings.Contains(string(reports.input.Body), "[redacted]") {
		t.Fatalf("report redaction failed: %q", reports.input.Body)
	}
}

func TestBatchAdapterReportStoreFailurePreservesRowErrors(t *testing.T) {
	root := t.TempDir()
	upload := filepath.Join(root, "upload-invalid")
	if err := os.WriteFile(upload, []byte("query,_row_id\n,row-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc := []byte(`{"manifest":{"skill_ref":"buy@shop","version":"1.0.0"},"io":{"inputs":{"query":{"type":"string","required":true}},"secrets":[],"output_schema":{}},"action_graph":{},"provenance":{}}`)
	skills := &batchSkillStub{version: &registry.SkillVersion{SkillRef: "buy@shop", Version: "1.0.0", Status: skillpkg.StatusPublished, Document: doc}}
	reports := &reportStoreStub{err: errors.New("store unavailable: /private/data/root")}
	adapter := NewBatchAdapter(BatchAdapterOptions{Service: batch.New(), Skills: skills, Reports: reports, UploadRoot: root, MaxUploadBytes: 1 << 20})
	view, err := adapter.Import(context.Background(), webapi.BatchImportRequest{SkillRef: "buy@shop", Format: batch.FormatCSV, FileRef: upload})
	if err != nil {
		t.Fatal(err)
	}
	if view == nil || view.Validation == nil || len(view.Validation.Errors) == 0 || view.ReportRef != "" {
		t.Fatalf("store failure must preserve row errors without ref: %+v", view)
	}
}
