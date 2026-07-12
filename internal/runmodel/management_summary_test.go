package runmodel

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestListRunManagementPageAggregatesWithoutPaginationDrift(t *testing.T) {
	store, err := OpenSQLite(filepath.Join(t.TempDir(), "runs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	at := time.Date(2026, 7, 12, 12, 0, 0, 0, time.UTC)
	for _, id := range []string{"run_a", "run_b", "run_c"} {
		if err := store.CreateRun(ctx, &Run{RunID: id, Mode: ModeReplay, SkillRef: "flow@site", Inputs: map[string]any{}, Identity: Identity{}, Status: StatusSucceeded, CreatedAt: at, UpdatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.AppendHealEvent(ctx, &HealEvent{ID: "heal_b", RunID: "run_b", Step: "s1", Level: HealL2, Outcome: HealFailed, TokenCost: 17, At: at}); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendEscalation(ctx, &Escalation{ID: "esc_b", RunID: "run_b", Kind: EscalationNeedsApproval, Reason: ReasonHighRiskPending, At: at, Disposition: DispositionPending}); err != nil {
		t.Fatal(err)
	}
	reader := store.(interface {
		ListRunManagementPage(context.Context, RunPageFilter) (ManagementRunPage, error)
		RunManagementOverview(context.Context, RunFilter) (ManagementRunOverview, error)
	})
	overview, err := reader.RunManagementOverview(ctx, RunFilter{Since: at.Add(-time.Minute), Until: at.Add(time.Minute)})
	if err != nil || overview.HealTokenCost != 17 {
		t.Fatalf("overview=%+v err=%v", overview, err)
	}
	first, err := reader.ListRunManagementPage(ctx, RunPageFilter{Limit: 2})
	if err != nil || !first.HasMore || len(first.Items) != 2 {
		t.Fatalf("first=%+v err=%v", first, err)
	}
	if first.Items[1].Run.RunID != "run_b" || first.Items[1].HealTokenCost != 17 || !first.Items[1].PendingApproval || !first.Items[1].HasException {
		t.Fatalf("run_b summary=%+v", first.Items[1])
	}
	last := first.Items[len(first.Items)-1].Run
	second, err := reader.ListRunManagementPage(ctx, RunPageFilter{AfterCreatedAt: last.CreatedAt, AfterRunID: last.RunID, Limit: 2})
	if err != nil || second.HasMore || len(second.Items) != 1 || second.Items[0].Run.RunID != "run_c" {
		t.Fatalf("second=%+v err=%v", second, err)
	}
}
