package runmodel

import (
	"context"
	"testing"
)

func TestListRunsPageStableTieBreaker(t *testing.T) {
	store := openTestStore(t)
	paged, ok := store.(interface {
		ListRunsPage(context.Context, RunPageFilter) (RunPage, error)
	})
	if !ok {
		t.Fatal("sqlite store missing ListRunsPage")
	}
	ctx := context.Background()
	for _, id := range []string{"r3", "r1", "r2"} {
		if err := store.CreateRun(ctx, sampleRun(id, StatusQueued)); err != nil {
			t.Fatal(err)
		}
	}
	first, err := paged.ListRunsPage(ctx, RunPageFilter{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if !first.HasMore || len(first.Runs) != 2 || first.Runs[0].RunID != "r1" || first.Runs[1].RunID != "r2" {
		t.Fatalf("first = %#v", first)
	}
	second, err := paged.ListRunsPage(ctx, RunPageFilter{Limit: 2, AfterCreatedAt: first.Runs[1].CreatedAt, AfterRunID: first.Runs[1].RunID})
	if err != nil {
		t.Fatal(err)
	}
	if second.HasMore || len(second.Runs) != 1 || second.Runs[0].RunID != "r3" {
		t.Fatalf("second = %#v", second)
	}
}

func TestListRunsPageDescendingLatest(t *testing.T) {
	store := openTestStore(t)
	paged := store.(interface {
		ListRunsPage(context.Context, RunPageFilter) (RunPage, error)
	})
	ctx := context.Background()
	for _, id := range []string{"r1", "r3", "r2"} {
		if err := store.CreateRun(ctx, sampleRun(id, StatusQueued)); err != nil {
			t.Fatal(err)
		}
	}
	first, err := paged.ListRunsPage(ctx, RunPageFilter{Limit: 2, Descending: true})
	if err != nil {
		t.Fatal(err)
	}
	if !first.HasMore || first.Runs[0].RunID != "r3" || first.Runs[1].RunID != "r2" {
		t.Fatalf("descending first = %#v", first)
	}
	second, err := paged.ListRunsPage(ctx, RunPageFilter{Limit: 2, Descending: true, AfterCreatedAt: first.Runs[1].CreatedAt, AfterRunID: "r2"})
	if err != nil || len(second.Runs) != 1 || second.Runs[0].RunID != "r1" {
		t.Fatalf("descending second = %#v err=%v", second, err)
	}
}
