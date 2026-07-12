package adapters

import (
	"context"
	"errors"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

type registryStub struct {
	filter      registry.SkillPageFilter
	page        registry.SkillPage
	version     *registry.SkillVersion
	getSkillRef string
	getVersion  string
}

func (*registryStub) RegisterVersion(context.Context, []byte) (*registry.SkillVersion, error) {
	return nil, nil
}
func (*registryStub) GetSkill(context.Context, string) (*registry.Skill, error) { return nil, nil }
func (*registryStub) ListSkills(context.Context, registry.SkillListFilter) ([]*registry.SkillListing, error) {
	return nil, nil
}
func (s *registryStub) ListSkillsPage(_ context.Context, filter registry.SkillPageFilter) (registry.SkillPage, error) {
	s.filter = filter
	return s.page, nil
}
func (s *registryStub) GetVersion(_ context.Context, skillRef, version string) (*registry.SkillVersion, error) {
	s.getSkillRef, s.getVersion = skillRef, version
	return s.version, nil
}
func (*registryStub) ListVersions(context.Context, string) ([]*registry.SkillVersion, error) {
	return nil, nil
}
func (*registryStub) GetDiff(context.Context, string, string, string) (*skillpkg.Diff, error) {
	return nil, nil
}
func (*registryStub) TransitionStatus(context.Context, string, string, skillpkg.Status, *registry.ShadowReplayEvidence) error {
	return nil
}
func (*registryStub) GetTrustScore(context.Context, string) (float64, error) { return 0, nil }
func (*registryStub) SetTrustScore(context.Context, string, float64) error   { return nil }
func (*registryStub) PutSiteMemory(context.Context, registry.SiteMemory) error {
	return nil
}
func (*registryStub) GetSiteMemory(context.Context, string) (*registry.SiteMemory, error) {
	return nil, nil
}
func (*registryStub) GetSiteMemoryForSkill(context.Context, string) (*registry.SiteMemory, error) {
	return nil, nil
}
func (*registryStub) Close() error { return nil }

func TestRegistryAdapterDelegatesBoundedPageFilter(t *testing.T) {
	min, max := 0.4, 0.9
	stub := &registryStub{page: registry.SkillPage{Items: []*registry.SkillListing{{Skill: registry.Skill{SkillRef: "s1"}}}, HasMore: true}}
	adapter := NewRegistryAdapter(stub)
	page, err := adapter.ListSkillsPage(context.Background(), registry.SkillPageFilter{
		Site: "shop.example", Status: skillpkg.StatusTrialing,
		MinTrustScore: &min, MaxTrustScore: &max, AfterSkillRef: "s0", Limit: 25,
	})
	if err != nil || len(page.Items) != 1 || !page.HasMore {
		t.Fatalf("page=%+v err=%v", page, err)
	}
	if stub.filter.Site != "shop.example" || stub.filter.Status != skillpkg.StatusTrialing ||
		stub.filter.MinTrustScore == nil || *stub.filter.MinTrustScore != min ||
		stub.filter.MaxTrustScore == nil || *stub.filter.MaxTrustScore != max ||
		stub.filter.AfterSkillRef != "s0" || stub.filter.Limit != 25 {
		t.Fatalf("filter not delegated: %+v", stub.filter)
	}
}

func TestRegistryAdapterUnavailableGateKeepsMethodShape(t *testing.T) {
	_, err := NewRegistryAdapter(nil).ListSkillsPage(context.Background(), registry.SkillPageFilter{Limit: 1})
	if !errors.Is(err, ErrCapabilityUnavailable) {
		t.Fatalf("error=%v, want capability unavailable", err)
	}
}

func TestRegistryAdapterPreservesPersistedDeprecatedEvidence(t *testing.T) {
	want := &registry.SkillVersion{
		SkillRef: "folder/search@ecom-x", Version: "1.0.0", Status: skillpkg.StatusDeprecated,
		Evidence: &registry.ShadowReplayEvidenceSummary{RunRef: "run_shadow", AllAssertions: true, Summary: "ALL_ASSERTIONS_PASSED"},
	}
	stub := &registryStub{version: want}
	got, err := NewRegistryAdapter(stub).GetVersion(context.Background(), want.SkillRef, want.Version)
	if err != nil || got != want || got.Evidence != want.Evidence || stub.getSkillRef != want.SkillRef || stub.getVersion != want.Version {
		t.Fatalf("got=%+v err=%v delegated=%q/%q", got, err, stub.getSkillRef, stub.getVersion)
	}
}
