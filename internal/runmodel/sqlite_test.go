package runmodel

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
)

func openTestStore(t *testing.T) Store {
	t.Helper()
	store, err := OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func sampleRun(id string, status Status) *Run {
	return &Run{
		RunID:    id,
		Mode:     ModeReplay,
		SkillRef: "ecom-x.example/checkout@1.2.0",
		Inputs: map[string]any{
			"user":     "alice",
			"password": "%vault:ecom.login%", // 机密只以占位承载（I-5）
		},
		Tier:      "T1",
		Identity:  Identity{Profile: "mac-m4-chrome", Seed: "identity-A"},
		TokenCost: 0,
		Status:    status,
		Artifacts: []string{"artifact://run_" + id + "/step1.png"},
		CreatedAt: t0,
		UpdatedAt: t0,
	}
}

// TestRunWriteReadConsistency 覆盖 spec「Run 写入后可按 run_id 精确查回」：
// 全字段（含迁移史/检查点/事件引用）写入回查一致。
func TestRunWriteReadConsistency(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	run := sampleRun("r1", StatusQueued)
	if err := run.ApplyTransition(StatusAdmitted, "ok", t0.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateRun(ctx, run); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	if err := store.AppendHealEvent(ctx, &HealEvent{
		ID: "heal_1", RunID: "r1", Step: "n3", Level: HealL1,
		Outcome: HealSucceeded, At: t0.Add(2 * time.Second),
	}); err != nil {
		t.Fatalf("AppendHealEvent: %v", err)
	}
	if err := store.AppendEscalation(ctx, &Escalation{
		ID: "esc_1", RunID: "r1", Kind: EscalationNeedsHuman,
		Reason: ReasonCaptcha, At: t0.Add(3 * time.Second),
	}); err != nil {
		t.Fatalf("AppendEscalation: %v", err)
	}

	got, err := store.GetRun(ctx, "r1")
	if err != nil {
		t.Fatalf("GetRun: %v", err)
	}
	if got.Mode != ModeReplay || got.SkillRef != run.SkillRef || got.Tier != "T1" {
		t.Fatalf("基本字段不一致: %+v", got)
	}
	if got.Identity != run.Identity {
		t.Fatalf("identity 不一致: %+v", got.Identity)
	}
	if got.Inputs["password"] != "%vault:ecom.login%" {
		t.Fatalf("inputs 占位形态必须原样保留: %v", got.Inputs)
	}
	if got.Status != StatusAdmitted || len(got.Transitions) != 1 {
		t.Fatalf("状态/迁移史不一致: %s %v", got.Status, got.Transitions)
	}
	if len(got.Artifacts) != 1 || got.Artifacts[0] != run.Artifacts[0] {
		t.Fatalf("artifacts 不一致: %v", got.Artifacts)
	}
	if len(got.HealEvents) != 1 || got.HealEvents[0] != "heal_1" {
		t.Fatalf("heal_events 引用不一致: %v", got.HealEvents)
	}
	if len(got.Escalations) != 1 || got.Escalations[0] != "esc_1" {
		t.Fatalf("escalations 引用不一致: %v", got.Escalations)
	}

	// 重复 run_id 拒绝。
	if err := store.CreateRun(ctx, sampleRun("r1", StatusQueued)); !errors.Is(err, ErrRunExists) {
		t.Fatalf("重复 run_id 应返回 ErrRunExists，got %v", err)
	}
}

// TestListRunsFilters 覆盖 spec「按 skill_ref/status/mode 过滤查询与按时间
// 范围列举」。
func TestListRunsFilters(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	r1 := sampleRun("r1", StatusSucceeded)
	r2 := sampleRun("r2", StatusFailed)
	r2.CreatedAt = t0.Add(time.Hour)
	r3 := sampleRun("r3", StatusSucceeded)
	r3.Mode = ModeExplore
	r3.SkillRef = "other.example/browse@0.1.0"
	r3.CreatedAt = t0.Add(2 * time.Hour)
	for _, r := range []*Run{r1, r2, r3} {
		if err := store.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
	}

	got, err := store.ListRuns(ctx, RunFilter{SkillRef: r1.SkillRef, Status: StatusSucceeded})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].RunID != "r1" {
		t.Fatalf("skill_ref+status 过滤错误: %v", got)
	}

	got, err = store.ListRuns(ctx, RunFilter{Mode: ModeExplore})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].RunID != "r3" {
		t.Fatalf("mode 过滤错误: %v", got)
	}

	got, err = store.ListRuns(ctx, RunFilter{Since: t0.Add(30 * time.Minute), Until: t0.Add(90 * time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].RunID != "r2" {
		t.Fatalf("时间范围过滤错误: %v", got)
	}
}

// TestMigrateIdempotentAndRegistryUntouched 覆盖 spec「迁移脚本幂等初始化」：
// 与 registry 共库时重复迁移不报错，且不触及 skill-registry 既有表。
func TestMigrateIdempotentAndRegistryUntouched(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })

	// 先应用 registry 迁移（共库先例：registry 先入驻）。
	if err := registry.Migrate(db); err != nil {
		t.Fatalf("registry.Migrate: %v", err)
	}
	schemaBefore := dumpSchema(t, db, "skill", "skill_version", "site_memory")

	// run-model 迁移两次：幂等。
	if err := Migrate(db); err != nil {
		t.Fatalf("first Migrate: %v", err)
	}
	if err := Migrate(db); err != nil {
		t.Fatalf("second Migrate（幂等）: %v", err)
	}

	// registry 表结构未被触碰。
	schemaAfter := dumpSchema(t, db, "skill", "skill_version", "site_memory")
	if schemaBefore != schemaAfter {
		t.Fatalf("registry 既有表被修改:\nbefore=%s\nafter=%s", schemaBefore, schemaAfter)
	}

	// run-model 自有表就位。
	for _, tbl := range []string{"run", "run_transition", "heal_event", "escalation", "runmodel_schema_migrations"} {
		var n int
		err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&n)
		if err != nil || n != 1 {
			t.Fatalf("表 %s 缺失 (n=%d err=%v)", tbl, n, err)
		}
	}
}

func dumpSchema(t *testing.T, db *sql.DB, tables ...string) string {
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

// TestHealEventPersistence 覆盖 spec「L1 自愈事件完整落库」与「自愈级别取值
// 受约束」：L1 事件全字段落库可查回；非法 level/outcome 拒收。
func TestHealEventPersistence(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	if err := store.CreateRun(ctx, sampleRun("r1", StatusRunning)); err != nil {
		t.Fatal(err)
	}

	ev := &HealEvent{
		ID: "heal_1", RunID: "r1", Step: "n5", Level: HealL1,
		Outcome: HealSucceeded, TokenCost: 0, At: t0, SkillChangeRef: "",
	}
	if err := store.AppendHealEvent(ctx, ev); err != nil {
		t.Fatalf("AppendHealEvent: %v", err)
	}
	got, err := store.ListHealEvents(ctx, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("应有 1 条 HEAL_EVENT，got %d", len(got))
	}
	if got[0].Level != HealL1 || got[0].TokenCost != 0 || got[0].Outcome != HealSucceeded || got[0].Step != "n5" {
		t.Fatalf("HEAL_EVENT 字段不一致: %+v", got[0])
	}

	// level 取值受约束：L4 拒收。
	bad := &HealEvent{ID: "heal_2", RunID: "r1", Step: "n5", Level: "L4", Outcome: HealSucceeded, At: t0}
	if err := store.AppendHealEvent(ctx, bad); !errors.Is(err, ErrInvalidRecord) {
		t.Fatalf("非法 level 应返回 ErrInvalidRecord，got %v", err)
	}
	// outcome 同理。
	bad2 := &HealEvent{ID: "heal_3", RunID: "r1", Step: "n5", Level: HealL2, Outcome: "unknown", At: t0}
	if err := store.AppendHealEvent(ctx, bad2); !errors.Is(err, ErrInvalidRecord) {
		t.Fatalf("非法 outcome 应返回 ErrInvalidRecord，got %v", err)
	}
}

// TestEscalationPersistence 覆盖 spec「硬挑战升级落库」「审批恢复更新处置结果」。
func TestEscalationPersistence(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	if err := store.CreateRun(ctx, sampleRun("r1", StatusNeedsHuman)); err != nil {
		t.Fatal(err)
	}

	esc := &Escalation{
		ID: "esc_1", RunID: "r1", Kind: EscalationNeedsHuman,
		Reason: ReasonCaptcha, At: t0,
	}
	if err := store.AppendEscalation(ctx, esc); err != nil {
		t.Fatalf("AppendEscalation: %v", err)
	}

	got, err := store.ListEscalations(ctx, EscalationFilter{RunID: "r1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Disposition != DispositionPending {
		t.Fatalf("初始处置结果应为 pending: %+v", got)
	}

	// 审批恢复：处置结果更新为 resumed 并记录处置时刻。
	at := t0.Add(time.Minute)
	if err := store.SetEscalationDisposition(ctx, "esc_1", DispositionResumed, at); err != nil {
		t.Fatalf("SetEscalationDisposition: %v", err)
	}
	got, err = store.ListEscalations(ctx, EscalationFilter{RunID: "r1", Disposition: DispositionResumed})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].DisposedAt == nil || !got[0].DisposedAt.Equal(at) {
		t.Fatalf("处置结果/时刻未更新: %+v", got)
	}

	if err := store.SetEscalationDisposition(ctx, "esc_missing", DispositionRejected, at); !errors.Is(err, ErrEscalationNotFound) {
		t.Fatalf("不存在的 escalation 应返回 ErrEscalationNotFound，got %v", err)
	}
}

// failingStore 模拟存储不可用（磁盘满/锁冲突）。
type failingStore struct{ Store }

var errDiskFull = errors.New("disk full")

func (f *failingStore) AppendHealEvent(context.Context, *HealEvent) error   { return errDiskFull }
func (f *failingStore) AppendEscalation(context.Context, *Escalation) error { return errDiskFull }

// TestRecorderDegradesOnFailure 覆盖 spec「持久化失败不影响回放结果」：
// 写入失败经 Recorder 降级为告警，不向执行路径传播（I-4/I-6）。
func TestRecorderDegradesOnFailure(t *testing.T) {
	var alerts []string
	rec := NewRecorder(&failingStore{}, func(msg string, err error) {
		alerts = append(alerts, msg+": "+err.Error())
	})

	// 两次写入均失败，但调用不 panic、不返回错误——执行路径不受影响。
	rec.RecordHealEvent(context.Background(), &HealEvent{ID: "h", RunID: "r", Level: HealL1, Outcome: HealSucceeded})
	rec.RecordEscalation(context.Background(), &Escalation{ID: "e", RunID: "r", Kind: EscalationNeedsHuman})

	if len(alerts) != 2 {
		t.Fatalf("写入失败应产生 2 条降级告警，got %d", len(alerts))
	}
	for _, a := range alerts {
		if !strings.Contains(a, "disk full") {
			t.Fatalf("告警应携带原始错误: %s", a)
		}
	}
}
