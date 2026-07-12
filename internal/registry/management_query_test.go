package registry_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

func TestListSkillsPageBoundedFilters(t *testing.T) {
	reg := newRegistry(t)
	ctx := context.Background()
	for i, ref := range []string{"a@shop", "b@shop"} {
		doc := docToMap(t, loadFullFeatured(t))
		manifest := doc["manifest"].(map[string]any)
		manifest["skill_ref"] = ref
		manifest["site"] = "shop.example"
		manifest["version"] = "1.0.0"
		raw, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := reg.RegisterVersion(ctx, raw); err != nil {
			t.Fatal(err)
		}
		if err := reg.TransitionStatus(ctx, ref, "1.0.0", skillpkg.StatusTrialing, nil); err != nil {
			t.Fatal(err)
		}
		if err := reg.TransitionStatus(ctx, ref, "1.0.0", skillpkg.StatusPublished, &registry.ShadowReplayEvidence{RunRef: "run_ok", AllAssertions: true}); err != nil {
			t.Fatal(err)
		}
		if err := reg.SetTrustScore(ctx, ref, 0.7+float64(i)*0.1); err != nil {
			t.Fatal(err)
		}
	}
	paged, ok := reg.(interface {
		ListSkillsPage(context.Context, registry.SkillPageFilter) (registry.SkillPage, error)
	})
	if !ok {
		t.Fatal("registry missing ListSkillsPage")
	}
	min := 0.7
	page, err := paged.ListSkillsPage(ctx, registry.SkillPageFilter{Site: "shop.example", Status: skillpkg.StatusPublished, MinTrustScore: &min, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !page.HasMore || len(page.Items) != 1 || page.Items[0].SkillRef != "a@shop" || page.Items[0].PublishedVersion != "1.0.0" {
		t.Fatalf("page=%#v", page)
	}
	next, err := paged.ListSkillsPage(ctx, registry.SkillPageFilter{Site: "shop.example", Status: skillpkg.StatusPublished, MinTrustScore: &min, AfterSkillRef: "a@shop", Limit: 1})
	if err != nil || next.HasMore || len(next.Items) != 1 || next.Items[0].SkillRef != "b@shop" {
		t.Fatalf("next=%#v err=%v", next, err)
	}
}
