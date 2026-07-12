package adapters

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/batch"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

type batchSkillStub struct {
	version *registry.SkillVersion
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
