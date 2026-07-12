package batch

import (
	"context"
	"testing"
	"time"
)

func TestListBatchesPageUsesBoundedKeyset(t *testing.T) {
	store := openTestStore(t)
	paged := store.(interface {
		ListBatchesPage(context.Context, BatchPageFilter) (BatchPage, error)
	})
	ctx := context.Background()
	for i, id := range []string{"b1", "b2", "b3"} {
		item := sampleBatch(id)
		item.CreatedAt = item.CreatedAt.Add(time.Duration(i) * time.Second)
		if err := store.CreateBatch(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	first, err := paged.ListBatchesPage(ctx, BatchPageFilter{Limit: 2})
	if err != nil || !first.HasMore || first.Items[0].BatchID != "b3" || first.Items[1].BatchID != "b2" {
		t.Fatalf("first=%#v err=%v", first, err)
	}
	next, err := paged.ListBatchesPage(ctx, BatchPageFilter{Limit: 2, AfterCreatedAt: first.Items[1].CreatedAt, AfterBatchID: "b2"})
	if err != nil || next.HasMore || len(next.Items) != 1 || next.Items[0].BatchID != "b1" {
		t.Fatalf("next=%#v err=%v", next, err)
	}
}
