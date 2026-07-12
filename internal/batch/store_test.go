// store_test.go 覆盖 BATCH/BATCH_ROW 簿记存储（tasks 4.1 完成标准）：
// 写入回查一致 / 迁移幂等不触既有表 / 接口无引擎泄漏，内存 SQLite 全离线。
package batch

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/locator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

func openTestStore(t *testing.T) Store {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	// 单连接串行化：规避内存库"每连接一个库"陷阱（同 runmodel 手法）。
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })

	store, err := NewStoreOn(db)
	if err != nil {
		t.Fatalf("NewStoreOn: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func sampleBatch(id string) *Batch {
	return &Batch{
		BatchID:          id,
		SkillRef:         testSkill,
		Fingerprint:      "fp-abc",
		Status:           BatchCreated,
		DryRunRows:       3,
		KeyColumns:       []string{"query"},
		Identities:       []string{"acct-a", "acct-b"},
		HealBudgetTokens: 4096,
		CreatedAt:        time.Date(2026, 7, 12, 10, 0, 0, 0, time.UTC),
	}
}

func sampleRowRecord(rowID string, line int) *Row {
	return &Row{
		RowID: rowID,
		Line:  line,
		Inputs: map[string]any{
			"query":    "键盘",
			"topN":     float64(10),
			"password": "%vault:ecom.login%", // 机密只以占位形态经过（I-5）
		},
		Identity:    "acct-a",
		BusinessKey: "键盘|10",
		Status:      RowPending,
	}
}

// TestBatchStoreWriteReadConsistency 覆盖 spec「批次簿记与断点续跑」的
// 写入回查半边：BATCH 全字段、行幂等 upsert、UpdateRow 回执落库、RowID
// 数值序、非终态枚举与关联查询（行↔run_id/version 可查）。
func TestBatchStoreWriteReadConsistency(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	b := sampleBatch("b1")
	if err := store.CreateBatch(ctx, b); err != nil {
		t.Fatalf("CreateBatch: %v", err)
	}
	got, err := store.GetBatch(ctx, "b1")
	if err != nil {
		t.Fatalf("GetBatch: %v", err)
	}
	if got.SkillRef != b.SkillRef || got.Fingerprint != "fp-abc" || got.Status != BatchCreated ||
		got.DryRunRows != 3 || got.HealBudgetTokens != 4096 || !got.CreatedAt.Equal(b.CreatedAt) {
		t.Fatalf("批次字段不一致: %+v", got)
	}
	if !reflect.DeepEqual(got.KeyColumns, []string{"query"}) ||
		!reflect.DeepEqual(got.Identities, []string{"acct-a", "acct-b"}) {
		t.Fatalf("JSON 字段不一致: %+v", got)
	}

	// 行乱序写入：ListRows 必须按 RowID 数值序（"10" 排在 "2" 之后）。
	rows := []*Row{sampleRowRecord("10", 12), sampleRowRecord("2", 4), sampleRowRecord("1", 3)}
	if err := store.PutRows(ctx, "b1", rows); err != nil {
		t.Fatalf("PutRows: %v", err)
	}
	listed, err := store.ListRows(ctx, "b1")
	if err != nil {
		t.Fatalf("ListRows: %v", err)
	}
	var order []string
	for _, r := range listed {
		order = append(order, r.RowID)
	}
	if !reflect.DeepEqual(order, []string{"1", "2", "10"}) {
		t.Fatalf("行序 = %v, want [1 2 10]（RowID 数值序）", order)
	}
	if listed[0].Inputs["password"] != "%vault:ecom.login%" {
		t.Fatalf("inputs 占位形态必须原样保留: %v", listed[0].Inputs)
	}

	// 幂等 upsert：同 (batch_id,row_id) 重放覆盖不新增。
	dup := sampleRowRecord("2", 4)
	dup.Status = RowSkipped
	dup.Reason = "重复业务键"
	if err := store.PutRows(ctx, "b1", []*Row{dup}); err != nil {
		t.Fatalf("PutRows upsert: %v", err)
	}
	listed, _ = store.ListRows(ctx, "b1")
	if len(listed) != 3 {
		t.Fatalf("upsert 后行数 = %d, want 3（幂等不新增）", len(listed))
	}
	if listed[1].Status != RowSkipped || listed[1].Reason != "重复业务键" {
		t.Fatalf("upsert 未覆盖: %+v", listed[1])
	}

	// UpdateRow 回执落库：run_id/version/outputs/duration 关联可查。
	done := sampleRowRecord("1", 3)
	done.Status = RowSuccess
	done.RunID = "run-77"
	done.Version = "1.0.1"
	done.Outputs = map[string]any{"items": []any{"a", "b"}}
	done.Duration = 1500 * time.Millisecond
	if err := store.UpdateRow(ctx, "b1", done); err != nil {
		t.Fatalf("UpdateRow: %v", err)
	}
	one, err := store.GetRow(ctx, "b1", "1")
	if err != nil {
		t.Fatalf("GetRow: %v", err)
	}
	if one.RunID != "run-77" || one.Version != "1.0.1" || one.Duration != 1500*time.Millisecond {
		t.Fatalf("回执字段不一致: %+v", one)
	}
	if !reflect.DeepEqual(one.Outputs, map[string]any{"items": []any{"a", "b"}}) {
		t.Fatalf("outputs 不一致: %v", one.Outputs)
	}

	// 非终态枚举：success/skipped 不出现。
	open, err := store.ListNonTerminalRows(ctx, "b1")
	if err != nil {
		t.Fatalf("ListNonTerminalRows: %v", err)
	}
	if len(open) != 1 || open[0].RowID != "10" {
		t.Fatalf("非终态行 = %v, want 仅 row 10", open)
	}

	// 批次状态推进与哨兵错误。
	if err := store.UpdateBatchStatus(ctx, "b1", BatchRunning); err != nil {
		t.Fatalf("UpdateBatchStatus: %v", err)
	}
	got, _ = store.GetBatch(ctx, "b1")
	if got.Status != BatchRunning {
		t.Fatalf("状态 = %s, want running", got.Status)
	}
	if _, err := store.GetBatch(ctx, "missing"); !errors.Is(err, ErrBatchNotFound) {
		t.Fatalf("缺失批次应返回 ErrBatchNotFound, got %v", err)
	}
	if _, err := store.GetRow(ctx, "b1", "404"); !errors.Is(err, ErrRowNotFound) {
		t.Fatalf("缺失行应返回 ErrRowNotFound, got %v", err)
	}
	if err := store.UpdateRow(ctx, "b1", sampleRowRecord("404", 1)); !errors.Is(err, ErrRowNotFound) {
		t.Fatalf("更新缺失行应返回 ErrRowNotFound, got %v", err)
	}
}

// TestBatchMigrateIdempotentAndForeignTablesUntouched 覆盖 spec「迁移不触
// 既有表」scenario：与 registry 共库时连开两次 NewStoreOn 不报错（迁移
// 幂等），registry 既有表结构逐字不变，batch 自有表与版本记账就位。
func TestBatchMigrateIdempotentAndForeignTablesUntouched(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })

	// registry / locator / run-model 先入驻，模拟真实共库装配。
	if err := registry.Migrate(db); err != nil {
		t.Fatalf("registry.Migrate: %v", err)
	}
	if err := locator.Migrate(db); err != nil {
		t.Fatalf("locator.Migrate: %v", err)
	}
	if err := runmodel.Migrate(db); err != nil {
		t.Fatalf("runmodel.Migrate: %v", err)
	}
	foreignTables := []string{
		"skill", "skill_version", "site_memory",
		"locator_index", "locator_stats",
		"run", "run_transition", "heal_event", "escalation",
	}
	schemaBefore := dumpTableSchema(t, db, foreignTables...)

	// 连开两次 NewStoreOn：迁移幂等。
	if _, err := NewStoreOn(db); err != nil {
		t.Fatalf("first NewStoreOn: %v", err)
	}
	if _, err := NewStoreOn(db); err != nil {
		t.Fatalf("second NewStoreOn（幂等）: %v", err)
	}

	schemaAfter := dumpTableSchema(t, db, foreignTables...)
	if schemaBefore != schemaAfter {
		t.Fatalf("registry/locator/run-model 既有表被修改:\nbefore=%s\nafter=%s", schemaBefore, schemaAfter)
	}

	for _, tbl := range []string{"batch", "batch_row", "batch_schema_migrations"} {
		var n int
		err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&n)
		if err != nil || n != 1 {
			t.Fatalf("表 %s 缺失 (n=%d err=%v)", tbl, n, err)
		}
	}
}

func dumpTableSchema(t *testing.T, db *sql.DB, tables ...string) string {
	t.Helper()
	var out []string
	for _, tbl := range tables {
		var s string
		if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&s); err != nil {
			t.Fatalf("dump schema %s: %v", tbl, err)
		}
		out = append(out, s)
	}
	return strings.Join(out, ";")
}

// TestStoreInterfaceNoEngineLeak 覆盖「接口无引擎泄漏」：Store 全部方法的
// 入参/返回类型不引用 database/sql（编译期由接口定义保证，这里用反射把
// 断言机器化——服务化换 Postgres 不改本接口，蓝图 05 §8）。
func TestStoreInterfaceNoEngineLeak(t *testing.T) {
	iface := reflect.TypeOf((*Store)(nil)).Elem()
	for i := 0; i < iface.NumMethod(); i++ {
		m := iface.Method(i)
		for j := 0; j < m.Type.NumIn(); j++ {
			assertNoSQLType(t, m.Name, m.Type.In(j))
		}
		for j := 0; j < m.Type.NumOut(); j++ {
			assertNoSQLType(t, m.Name, m.Type.Out(j))
		}
	}
}

func assertNoSQLType(t *testing.T, method string, typ reflect.Type) {
	t.Helper()
	for typ.Kind() == reflect.Ptr || typ.Kind() == reflect.Slice {
		typ = typ.Elem()
	}
	if strings.HasPrefix(typ.PkgPath(), "database/sql") {
		t.Errorf("Store.%s 泄漏引擎类型 %s", method, typ)
	}
}
