//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/batch"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

type sc10Skills struct{ version *registry.SkillVersion }

func (s *sc10Skills) GetSkill(context.Context, string) (*registry.Skill, error) {
	return &registry.Skill{SkillRef: s.version.SkillRef, Site: "shop.example"}, nil
}
func (s *sc10Skills) GetVersion(context.Context, string, string) (*registry.SkillVersion, error) {
	return s.version, nil
}
func (s *sc10Skills) ListVersions(context.Context, string) ([]*registry.SkillVersion, error) {
	return []*registry.SkillVersion{s.version}, nil
}

type sc10Queue struct{ items []batch.WorkItem }

func (q *sc10Queue) Enqueue(_ context.Context, item batch.WorkItem) (bool, error) {
	q.items = append(q.items, item)
	return true, nil
}
func (q *sc10Queue) PendingRows(_ context.Context, batchID string) ([]string, error) {
	var ids []string
	for _, item := range q.items {
		if item.BatchID == batchID {
			ids = append(ids, item.RowID)
		}
	}
	return ids, nil
}

type sc10Runs struct {
	runs  map[string]*runmodel.Run
	heals map[string][]*runmodel.HealEvent
}

func (r *sc10Runs) GetRun(_ context.Context, id string) (*runmodel.Run, error) {
	if run := r.runs[id]; run != nil {
		return run, nil
	}
	return nil, fmt.Errorf("run %s not found", id)
}
func (r *sc10Runs) ListHealEvents(_ context.Context, id string) ([]*runmodel.HealEvent, error) {
	return r.heals[id], nil
}

func TestBatchSC10ClosedLoopContractPath(t *testing.T) {
	ctx := context.Background()
	pkg := skillpkg.SkillPackage{
		Manifest: skillpkg.Manifest{SkillRef: "search@shop.example", Version: "1.0.0", Site: "shop.example"},
		IO: skillpkg.IO{
			Inputs: map[string]skillpkg.InputSpec{
				"query": {Type: "string", Required: true},
				"topN":  {Type: "int", Default: 10, Desc: "range=1..50"},
			},
			Secrets:      []string{"%vault:shop.login%"},
			OutputSchema: map[string]any{"result": "string"},
		},
	}
	doc, _ := json.Marshal(pkg)
	skills := &sc10Skills{version: &registry.SkillVersion{
		SkillRef: pkg.Manifest.SkillRef, Version: "1.0.0", Status: skillpkg.StatusPublished, Document: doc,
	}}
	cs, err := batch.DeriveColumns(ctx, skills, pkg.Manifest.SkillRef)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := batch.GenerateCSV(cs, batch.TemplateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := batch.GenerateXLSX(cs, batch.TemplateOptions{}); err != nil {
		t.Fatal(err)
	}

	input := []byte("query,topN,_identity\n# string(required),int(optional,default=10),string(vault identity alias)\nok,1,acct-a\ndup,2,acct-b\ndup,2,acct-b\nbad,abc,acct-a\n")
	parsed, err := batch.ParseImport(ctx, skills, pkg.Manifest.SkillRef, batch.FormatCSV, input)
	if err != nil {
		t.Fatal(err)
	}
	rows, rowErrs := batch.ValidateRows(parsed.Columns, parsed.Rows)
	if rowErrs == nil || len(rowErrs.Errors) != 1 {
		t.Fatalf("want one invalid row, got %+v", rowErrs)
	}
	report := batch.ErrorReportCSV(cs, rowErrs, parsed.Rows, func(s string) string { return s })
	if len(report) == 0 {
		t.Fatal("missing downloadable error report")
	}
	rows = batch.DedupRows(rows, []string{"query"})
	if rows[2].Status != batch.RowSkipped {
		t.Fatalf("duplicate row not skipped: %+v", rows[2])
	}
	corrected, errs := batch.ValidateRows(cs, []batch.RawRow{{
		Line: 6, RowID: "4", Cells: map[string]string{"query": "fixed", "topN": "3", batch.ColIdentity: "acct-a"},
	}})
	if errs != nil {
		t.Fatal(errs)
	}
	rows = batch.MergeRetry(rows, corrected)

	db, err := registry.OpenSQLiteDB("file:sc10?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := batch.NewStoreOn(db)
	if err != nil {
		t.Fatal(err)
	}
	b := &batch.Batch{BatchID: "sc10", SkillRef: pkg.Manifest.SkillRef,
		Fingerprint: cs.Fingerprint, Status: batch.BatchCreated, DryRunRows: 1, CreatedAt: time.Now()}
	if err := store.CreateBatch(ctx, b); err != nil {
		t.Fatal(err)
	}
	ptrs := make([]*batch.Row, len(rows))
	for i := range rows {
		ptrs[i] = &rows[i]
	}
	if err := store.PutRows(ctx, b.BatchID, ptrs); err != nil {
		t.Fatal(err)
	}
	queue := &sc10Queue{}
	runs := &sc10Runs{runs: map[string]*runmodel.Run{}, heals: map[string][]*runmodel.HealEvent{}}
	d, err := batch.NewDispatcher(batch.DispatcherConfig{
		Store: store, Enqueuer: queue, RunReader: runs, SkillReader: skills,
		Budget: batch.NewBudgetAccount(1000, len(rows)), Columns: cs, WindowSize: 2,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Start(ctx, b.BatchID); err != nil {
		t.Fatal(err)
	}
	processed := map[string]bool{}
	for {
		progress := false
		for _, item := range append([]batch.WorkItem(nil), queue.items...) {
			if processed[item.RowID] {
				continue
			}
			processed[item.RowID] = true
			progress = true
			runID := "run_" + item.RowID
			success := item.RowID != "2" // 人为制造部分失败。
			runs.runs[runID] = &runmodel.Run{RunID: runID, Mode: runmodel.ModeReplay,
				SkillRef: item.SkillRef, Inputs: item.Inputs, Status: map[bool]runmodel.Status{true: runmodel.StatusSucceeded, false: runmodel.StatusFailed}[success], TokenCost: 0}
			d.ApplyOutcome(ctx, batch.RowOutcome{BatchID: item.BatchID, RowID: item.RowID,
				RunID: runID, Version: "1.0.0", Succeeded: success,
				Reason: map[bool]string{false: "forced failure"}[success], Outputs: map[string]any{"result": "ok"}})
		}
		if !progress {
			break
		}
	}
	stored, err := store.ListRows(ctx, b.BatchID)
	if err != nil {
		t.Fatal(err)
	}
	vals := make([]batch.Row, len(stored))
	for i := range stored {
		vals[i] = *stored[i]
	}
	result, err := batch.Aggregate(ctx, b, cs, vals, runs,
		batch.AggregateOptions{OutputFields: []string{"result"}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Tokens.ReplayTokens != 0 || result.Tokens.HealTokens != 0 {
		t.Fatalf("normal path token account must be zero: %+v", result.Tokens)
	}
	retry := batch.RetryTemplateCSV(cs, vals, func(s string) string { return s })
	retryParsed, err := batch.ParseImport(ctx, skills, pkg.Manifest.SkillRef, batch.FormatCSV, retry)
	if err != nil {
		t.Fatal(err)
	}
	retryRows, retryErrs := batch.ValidateRows(cs, retryParsed.Rows)
	if retryErrs != nil || len(retryRows) != 1 || retryRows[0].RowID != "2" {
		t.Fatalf("retry closed loop failed rows=%+v errs=%v", retryRows, retryErrs)
	}
}

func TestBatchSC10HealUpgradeBenefitsRemainingRows(t *testing.T) {
	ctx := context.Background()
	pkg := skillpkg.SkillPackage{
		Manifest: skillpkg.Manifest{SkillRef: "heal@shop.example", Version: "1.0.0", Site: "shop.example"},
		IO: skillpkg.IO{Inputs: map[string]skillpkg.InputSpec{
			"query": {Type: "string", Required: true},
		}},
	}
	docV1, _ := json.Marshal(pkg)
	skills := &sc10Skills{version: &registry.SkillVersion{
		SkillRef: pkg.Manifest.SkillRef, Version: "1.0.0", Status: skillpkg.StatusPublished, Document: docV1,
	}}
	cs, err := batch.DeriveColumns(ctx, skills, pkg.Manifest.SkillRef)
	if err != nil {
		t.Fatal(err)
	}
	db, err := registry.OpenSQLiteDB("file:sc10-heal?mode=memory&cache=shared")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store, err := batch.NewStoreOn(db)
	if err != nil {
		t.Fatal(err)
	}
	b := &batch.Batch{BatchID: "sc10-heal", SkillRef: pkg.Manifest.SkillRef,
		Fingerprint: cs.Fingerprint, Status: batch.BatchCreated, CreatedAt: time.Now()}
	if err := store.CreateBatch(ctx, b); err != nil {
		t.Fatal(err)
	}
	rows := []*batch.Row{
		{RowID: "1", Inputs: map[string]any{"query": "first"}, Status: batch.RowPending},
		{RowID: "2", Inputs: map[string]any{"query": "second"}, Status: batch.RowPending},
	}
	if err := store.PutRows(ctx, b.BatchID, rows); err != nil {
		t.Fatal(err)
	}
	queue := &sc10Queue{}
	runs := &sc10Runs{runs: map[string]*runmodel.Run{}, heals: map[string][]*runmodel.HealEvent{}}
	d, err := batch.NewDispatcher(batch.DispatcherConfig{
		Store: store, Enqueuer: queue, RunReader: runs, SkillReader: skills,
		Budget: batch.NewBudgetAccount(100, 2), Columns: cs, WindowSize: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Start(ctx, b.BatchID); err != nil {
		t.Fatal(err)
	}
	if len(queue.items) != 1 {
		t.Fatalf("heal window must dispatch one row, got %d", len(queue.items))
	}
	runs.runs["run_healed"] = &runmodel.Run{RunID: "run_healed", Mode: runmodel.ModeReplay,
		SkillRef: pkg.Manifest.SkillRef, Status: runmodel.StatusSucceeded, TokenCost: 0}
	runs.heals["run_healed"] = []*runmodel.HealEvent{{
		ID: "heal_1", RunID: "run_healed", Level: runmodel.HealL2,
		Outcome: runmodel.HealSucceeded, TokenCost: 12,
	}}
	pkg.Manifest.Version = "1.0.1"
	docV101, _ := json.Marshal(pkg)
	skills.version = &registry.SkillVersion{
		SkillRef: pkg.Manifest.SkillRef, Version: "1.0.1", Status: skillpkg.StatusPublished, Document: docV101,
	}
	d.ApplyOutcome(ctx, batch.RowOutcome{BatchID: b.BatchID, RowID: "1", RunID: "run_healed",
		Version: "1.0.0", Succeeded: true, Healed: true, HealTokens: 12})
	if len(queue.items) != 2 {
		t.Fatalf("remaining row not released after heal: %d", len(queue.items))
	}
	second, err := store.GetRow(ctx, b.BatchID, "2")
	if err != nil {
		t.Fatal(err)
	}
	if second.Version != "1.0.1" {
		t.Fatalf("remaining row version=%s want 1.0.1", second.Version)
	}
	runs.runs["run_second"] = &runmodel.Run{RunID: "run_second", Mode: runmodel.ModeReplay,
		SkillRef: pkg.Manifest.SkillRef, Status: runmodel.StatusSucceeded, TokenCost: 0}
	d.ApplyOutcome(ctx, batch.RowOutcome{BatchID: b.BatchID, RowID: "2", RunID: "run_second",
		Version: "1.0.1", Succeeded: true})
	stored, _ := store.ListRows(ctx, b.BatchID)
	values := []batch.Row{*stored[0], *stored[1]}
	result, err := batch.Aggregate(ctx, b, cs, values, runs, batch.AggregateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Tokens.ReplayTokens != 0 || result.Tokens.HealTokens != 12 {
		t.Fatalf("token split=%+v want replay=0 heal=12", result.Tokens)
	}
}
