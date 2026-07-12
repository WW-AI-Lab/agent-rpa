package agenttools

// BatchBridge 真实接线集成测试（任务 5.5 完成标准：模板生成/导入错误报告/
// 批量执行账目三条路径）——真实 internal/batch Service + 真实簿记 SQLite，
// 队列消费以同步 fake 承载（队列本体归 orchestration，桥接语义不受影响）。

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/batch"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// bbSkills 是内存 SkillReader：单一 published 技能（含机密引用，模板不得
// 出机密列）。
type bbSkills struct{ version *registry.SkillVersion }

func newBBSkills(t *testing.T) *bbSkills {
	t.Helper()
	pkg := skillpkg.SkillPackage{
		Manifest: skillpkg.Manifest{
			SkillRef: "search@shop.example", Version: "1.0.0",
			Site: "shop.example", Name: "search", Status: skillpkg.StatusPublished,
		},
		IO: skillpkg.IO{
			Inputs: map[string]skillpkg.InputSpec{
				"query": {Type: "string", Required: true},
				"limit": {Type: "int", Required: false},
			},
			Secrets:      []string{"%vault:shop.login%"},
			OutputSchema: map[string]any{"result": "string"},
		},
	}
	doc, err := json.Marshal(pkg)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return &bbSkills{version: &registry.SkillVersion{
		SkillRef: pkg.Manifest.SkillRef, Version: "1.0.0",
		Status: skillpkg.StatusPublished, Document: doc,
	}}
}

func (s *bbSkills) GetSkill(context.Context, string) (*registry.Skill, error) {
	return &registry.Skill{SkillRef: s.version.SkillRef, Site: "shop.example"}, nil
}
func (s *bbSkills) GetVersion(context.Context, string, string) (*registry.SkillVersion, error) {
	return s.version, nil
}
func (s *bbSkills) ListVersions(context.Context, string) ([]*registry.SkillVersion, error) {
	return []*registry.SkillVersion{s.version}, nil
}

// bbQueue 是同步 fake 队列：Enqueue 暂存，Drain 逐项以成功回执消费
// （队列可靠性语义归 orchestration，本测试只验证桥接编排）。
type bbQueue struct {
	items    []batch.WorkItem
	enqueued int
	apply    func(context.Context, batch.RowOutcome)
	runs     runmodel.Store
	healRows map[string]int64 // row_id → heal tokens（模拟自愈行）
}

func (q *bbQueue) Enqueue(ctx context.Context, item batch.WorkItem) (bool, error) {
	q.enqueued++
	q.items = append(q.items, item)
	return true, nil
}

func (q *bbQueue) PendingRows(ctx context.Context, batchID string) ([]string, error) {
	ids := make([]string, 0, len(q.items))
	for _, it := range q.items {
		ids = append(ids, it.RowID)
	}
	return ids, nil
}

func (q *bbQueue) Drain(ctx context.Context) error {
	for len(q.items) > 0 {
		item := q.items[0]
		q.items = q.items[1:]
		// 每行落一条真实 Run 记录（自愈事实单源于 run-model 的 Run 与
		// HEAL_EVENT，汇聚层经 RunReader 回填——design D12）。
		runID := "run_row_" + item.RowID
		_ = q.runs.CreateRun(ctx, &runmodel.Run{
			RunID: runID, Mode: runmodel.ModeReplay, SkillRef: item.SkillRef,
			Status: runmodel.StatusSucceeded, TokenCost: 0,
		})
		out := batch.RowOutcome{
			BatchID: item.BatchID, RowID: item.RowID, RunID: runID,
			Version: "1.0.0", Succeeded: true,
			Outputs:  map[string]any{"result": "ok:" + item.RowID},
			Duration: 5 * time.Millisecond,
		}
		if tokens, healed := q.healRows[item.RowID]; healed {
			out.Healed, out.HealTokens = true, tokens
			_ = q.runs.AppendHealEvent(ctx, &runmodel.HealEvent{
				ID: "heal_" + item.RowID, RunID: runID, Step: "n1",
				Level: runmodel.HealL2, Outcome: runmodel.HealSucceeded,
				TokenCost: tokens, At: time.Now(),
			})
		}
		q.apply(ctx, out)
	}
	return nil
}

// newBatchBridgeFixture 装配真实 batch.Service + 桥接。
func newBatchBridgeFixture(t *testing.T, queue *bbQueue) (*BatchBridge, *bbSkills) {
	t.Helper()
	db, err := registry.OpenSQLiteDB(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLiteDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store, err := batch.NewStoreOn(db)
	if err != nil {
		t.Fatalf("batch.NewStoreOn: %v", err)
	}
	runStore, err := runmodel.NewStoreOn(db)
	if err != nil {
		t.Fatalf("runmodel.NewStoreOn: %v", err)
	}
	skills := newBBSkills(t)
	queue.runs = runStore
	svc := batch.New(batch.WithRuntime(store, skills, queue, runStore, queue))
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("batch.Start: %v", err)
	}
	t.Cleanup(func() { _ = svc.Stop(context.Background()) })
	queue.apply = svc.ApplyOutcome

	bridge := NewBatchBridge(svc, skills, t.TempDir(), nil)
	return bridge, skills
}

// Scenario: 模板生成——按 io.inputs 产出模板文件引用，机密不出模板列。
func TestBatchBridgeGenerateTemplate(t *testing.T) {
	bridge, _ := newBatchBridgeFixture(t, &bbQueue{})

	ref, err := bridge.GenerateTemplate(context.Background(), "search@shop.example", "csv")
	if err != nil {
		t.Fatalf("GenerateTemplate: %v", err)
	}
	data, err := os.ReadFile(ref.Path)
	if err != nil {
		t.Fatalf("模板文件不可读: %v", err)
	}
	content := string(data)
	if !strings.Contains(content, "query") {
		t.Errorf("模板缺输入列 query: %s", content)
	}
	if strings.Contains(content, "%vault:") || strings.Contains(content, "login") {
		t.Errorf("模板泄漏机密列（I-5）: %s", content)
	}
	for _, col := range ref.Columns {
		if strings.Contains(col, "vault") {
			t.Errorf("Columns 含机密列: %v", ref.Columns)
		}
	}

	// xlsx 同语义。
	xref, err := bridge.GenerateTemplate(context.Background(), "search@shop.example", "xlsx")
	if err != nil {
		t.Fatalf("GenerateTemplate(xlsx): %v", err)
	}
	if filepath.Ext(xref.Path) != ".xlsx" {
		t.Errorf("xlsx 模板路径 = %s", xref.Path)
	}
}

// Scenario: 导入校验失败——逐行错误报告（行号+列+原因），不入队执行任何行。
func TestBatchBridgeImportErrorReport(t *testing.T) {
	queue := &bbQueue{}
	bridge, _ := newBatchBridgeFixture(t, queue)

	csv := "query,limit\n" +
		",5\n" + // 缺必填 query
		"键盘,not-a-number\n" // limit 类型错误
	file := filepath.Join(t.TempDir(), "rows.csv")
	if err := os.WriteFile(file, []byte(csv), 0o644); err != nil {
		t.Fatalf("写表格: %v", err)
	}

	_, err := bridge.RunBatch(context.Background(), BatchRequest{
		SkillRef: "search@shop.example", File: file,
	})
	var imp *ErrBatchImport
	if !errors.As(err, &imp) {
		t.Fatalf("err = %v, want *ErrBatchImport", err)
	}
	if len(imp.Rows) != 2 {
		t.Fatalf("逐行报告 %d 条, want 2: %+v", len(imp.Rows), imp.Rows)
	}
	for _, r := range imp.Rows {
		if r.Row <= 0 || r.Column == "" || r.Reason == "" {
			t.Errorf("报告条目缺行号/列/原因: %+v", r)
		}
	}
	if queue.enqueued != 0 {
		t.Errorf("导入失败入队了 %d 行（必须为 0）", queue.enqueued)
	}
}

// Scenario: 批量执行账目——batch_id/summary/export_ref 统一形状；正常路径
// heal 全 0；自愈行数与批次 heal token 如实呈现（自愈另计可见）。
func TestBatchBridgeRunBatchAccounting(t *testing.T) {
	queue := &bbQueue{healRows: map[string]int64{"2": 340}}
	bridge, _ := newBatchBridgeFixture(t, queue)

	csv := "query,limit\n键盘,5\n鼠标,\n"
	file := filepath.Join(t.TempDir(), "rows.csv")
	if err := os.WriteFile(file, []byte(csv), 0o644); err != nil {
		t.Fatalf("写表格: %v", err)
	}

	out, err := bridge.RunBatch(context.Background(), BatchRequest{
		SkillRef: "search@shop.example", File: file,
	})
	if err != nil {
		t.Fatalf("RunBatch: %v", err)
	}
	if out.BatchID == "" || out.ExportRef == "" {
		t.Fatalf("批量形状缺 batch_id/export_ref: %+v", out)
	}
	if out.Summary.Succeeded != 2 || out.Summary.Failed != 0 || out.Summary.Skipped != 0 {
		t.Errorf("行账目 = %+v, want 2/0/0", out.Summary)
	}
	if out.Summary.HealedRows != 1 || out.Summary.HealTokens != 340 {
		t.Errorf("自愈账目 = healed %d / tokens %d, want 1/340",
			out.Summary.HealedRows, out.Summary.HealTokens)
	}
	exported, err := os.ReadFile(out.ExportRef)
	if err != nil {
		t.Fatalf("导出文件不可读: %v", err)
	}
	if !strings.Contains(string(exported), "success") {
		t.Errorf("导出缺行状态: %s", exported)
	}
}
