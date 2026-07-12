// governance_contracts_storage_test.go 覆盖 orchestration-governance 第 8 节
// B 组：跨 change 契约闭环（8.7）、存储可移植与不侵入（8.8）、回滚可执行
// 代理断言（8.10）。
//
// 本文件允许 import cognition/interpreter/skillpkg：这是跨包契约测试而非治理
// 包本体——I-4 的禁止边由 governance_isolation_test 对 internal/* 生产代码
// 守护，测试侧引用上游冻结形状恰是"语义映射闭环"的验证手段。
package invariants

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"github.com/WW-AI-Lab/Agent-RPA/internal/observability"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/policy"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/internal/sensing"
	"github.com/WW-AI-Lab/Agent-RPA/internal/vault"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// trust_score 写路径的结构性断言（8.7，design D7）：TrustUpdater 的 writer
// 形参就是 registry.Registry 满足的 TrustWriter 接口——绕过 registry 写
// trust_score 在类型层面不可表达。
var _ observability.TrustWriter = (registry.Registry)(nil)

// govcSkillRef 与 pkg/skillpkg/testdata/blueprint-example.json 的
// manifest.skill_ref 一致（trust_score 闭环用真实技能包入库）。
const govcSkillRef = "search-and-compare@ecom-x"

func govcOpenSharedDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := registry.OpenSQLiteDB(":memory:")
	if err != nil {
		t.Fatalf("打开共库失败: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func govcNewRun(id string, mode runmodel.Mode, status runmodel.Status, created time.Time) *runmodel.Run {
	return &runmodel.Run{
		RunID:     id,
		Mode:      mode,
		SkillRef:  govcSkillRef,
		Inputs:    map[string]any{},
		Tier:      "T1",
		Identity:  runmodel.Identity{Profile: "default", Seed: "seed-01"},
		Status:    status,
		CreatedAt: created,
		UpdatedAt: created,
	}
}

func govcRunStore(t *testing.T, db *sql.DB) runmodel.Store {
	t.Helper()
	store, err := runmodel.NewStoreOn(db)
	if err != nil {
		t.Fatalf("runmodel 存储装配失败: %v", err)
	}
	return store
}

// ---- 8.7 契约闭环 ----

// TestGovcHealRecordLevelEnumClosedLoop：skillpkg.HealRecord.Level 的合法取值
// L1|L2|L3 逐一转 runmodel.HealLevel 落库成功且回查一致；其它取值被
// ErrInvalidRecord 拒绝（design D8：复用 self-heal 冻结枚举，不另定义分叉）。
func TestGovcHealRecordLevelEnumClosedLoop(t *testing.T) {
	ctx := context.Background()
	store := govcRunStore(t, govcOpenSharedDB(t))
	base := time.Now().UTC()
	run := govcNewRun("run_govc_heal", runmodel.ModeReplay, runmodel.StatusRunning, base)
	if err := store.CreateRun(ctx, run); err != nil {
		t.Fatalf("CreateRun = %v, want nil", err)
	}

	// 从上游冻结形状（HealRecord）出发构造，证明回写记录可无损转入 HEAL_EVENT。
	for i, level := range []string{"L1", "L2", "L3"} {
		hr := skillpkg.HealRecord{
			At: "2026-07-12T10:00:00Z", Step: "n1", Level: level,
			Change: "promote locator rank after heal", Version: "1.0.0 -> 1.0.1",
		}
		ev := &runmodel.HealEvent{
			ID: fmt.Sprintf("heal_govc_%d", i), RunID: run.RunID, Step: hr.Step,
			Level: runmodel.HealLevel(hr.Level), Outcome: runmodel.HealSucceeded,
			At: base.Add(time.Duration(i) * time.Second),
		}
		if err := store.AppendHealEvent(ctx, ev); err != nil {
			t.Errorf("level %q 落库失败: %v", level, err)
		}
	}
	got, err := store.ListHealEvents(ctx, run.RunID)
	if err != nil || len(got) != 3 {
		t.Fatalf("ListHealEvents = (%d 条, %v), want (3 条, nil)", len(got), err)
	}
	for i, want := range []runmodel.HealLevel{runmodel.HealL1, runmodel.HealL2, runmodel.HealL3} {
		if got[i].Level != want {
			t.Errorf("回查 level[%d] = %q, want %q", i, got[i].Level, want)
		}
	}

	for _, bad := range []string{"", "L0", "L4", "l1", "critical"} {
		ev := &runmodel.HealEvent{
			ID: "heal_govc_bad_" + bad, RunID: run.RunID, Step: "n1",
			Level: runmodel.HealLevel(bad), Outcome: runmodel.HealSucceeded, At: base,
		}
		if err := store.AppendHealEvent(ctx, ev); !errors.Is(err, runmodel.ErrInvalidRecord) {
			t.Errorf("level %q err = %v, want ErrInvalidRecord", bad, err)
		}
	}
}

// TestGovcEscalationEventClosedLoop：cognition.EscalationEvent 冻结形状 →
// runmodel.Escalation 落库 → 回查字段语义一致（design D8）。
func TestGovcEscalationEventClosedLoop(t *testing.T) {
	ctx := context.Background()
	store := govcRunStore(t, govcOpenSharedDB(t))
	run := govcNewRun("run_govc_esc", runmodel.ModeReplay, runmodel.StatusNeedsHuman, time.Now().UTC())
	if err := store.CreateRun(ctx, run); err != nil {
		t.Fatalf("CreateRun = %v, want nil", err)
	}

	src := cognition.EscalationEvent{
		RunID:      run.RunID,
		Reason:     runmodel.ReasonNoDriver,
		ContextRef: "artifact://run_govc_esc/step0.png",
		At:         time.Now().UTC(),
	}
	esc := &runmodel.Escalation{
		ID: "esc_govc_1", RunID: src.RunID, Kind: runmodel.EscalationNeedsHuman,
		Reason: src.Reason, ContextRef: src.ContextRef, At: src.At,
	}
	if err := store.AppendEscalation(ctx, esc); err != nil {
		t.Fatalf("AppendEscalation = %v, want nil", err)
	}

	got, err := store.ListEscalations(ctx, runmodel.EscalationFilter{RunID: run.RunID})
	if err != nil || len(got) != 1 {
		t.Fatalf("ListEscalations = (%d 条, %v), want (1 条, nil)", len(got), err)
	}
	if got[0].RunID != src.RunID || got[0].Reason != src.Reason || got[0].ContextRef != src.ContextRef {
		t.Errorf("回查字段与 cognition.EscalationEvent 不一致: got %+v, want RunID=%s Reason=%s ContextRef=%s",
			got[0], src.RunID, src.Reason, src.ContextRef)
	}
	if !got[0].At.Equal(src.At) {
		t.Errorf("回查 At = %v, want %v", got[0].At, src.At)
	}
	if got[0].Disposition != runmodel.DispositionPending {
		t.Errorf("新升级事件处置态 = %q, want pending", got[0].Disposition)
	}
}

// TestGovcJournalAndTokenCostClosedLoop：interpreter 的 Journal 冻结形状
// （NodeRecord）经 observability.StepFromNodeRecord 转 StepTrace 落库回查一致；
// RunContext.TokenCost 语义写入 Run.TokenCost 落库回查一致（design D10）。
// RunContext 本体不可在包外构造（newRunContext 未导出），手工构造同形
// NodeRecord 切片即覆盖采集闭环。
func TestGovcJournalAndTokenCostClosedLoop(t *testing.T) {
	ctx := context.Background()
	db := govcOpenSharedDB(t)
	runs := govcRunStore(t, db)
	obs, err := observability.NewRunStoreOn(db, nil)
	if err != nil {
		t.Fatalf("observability 存储装配失败: %v", err)
	}

	run := govcNewRun("run_govc_journal", runmodel.ModeExplore, runmodel.StatusSucceeded, time.Now().UTC())
	// 探索 Run 的 Agent 侧用量：I-4 只约束 replay 路径为 0，此处验证的是
	// TokenCost 数值的持久化闭环。
	run.TokenCost = 42
	if err := runs.CreateRun(ctx, run); err != nil {
		t.Fatalf("CreateRun = %v, want nil", err)
	}

	rec := interpreter.NodeRecord{
		NodeID: "n1",
		Type:   skillpkg.NodeTypeText,
		Intent: "输入检索词",
		LocatorAttempts: []interpreter.LocatorAttempt{
			{Kind: skillpkg.LocatorCSS, Value: "#search", Rank: 0.9, Hit: true},
		},
		Assertions: []interpreter.AssertionOutcome{
			{Kind: skillpkg.AssertValueEquals, Expr: "value == ${inputs.query}", Passed: true, OnFail: skillpkg.OnFailHeal},
		},
		Status: interpreter.NodeStatusOK,
	}
	if err := obs.SaveTrace(ctx, run.RunID, []observability.StepTrace{observability.StepFromNodeRecord(rec)}); err != nil {
		t.Fatalf("SaveTrace = %v, want nil", err)
	}

	steps, err := obs.Trace(ctx, run.RunID)
	if err != nil || len(steps) != 1 {
		t.Fatalf("Trace = (%d 步, %v), want (1 步, nil)", len(steps), err)
	}
	st := steps[0]
	if st.NodeID != rec.NodeID || st.Type != string(rec.Type) ||
		st.Intent != rec.Intent || st.Status != string(rec.Status) {
		t.Errorf("留痕节点字段与 NodeRecord 不一致: got %+v", st)
	}
	if len(st.LocatorAttempts) != 1 || st.LocatorAttempts[0].Kind != string(skillpkg.LocatorCSS) ||
		st.LocatorAttempts[0].Value != "#search" || !st.LocatorAttempts[0].Hit {
		t.Errorf("定位器尝试回查不一致: %+v", st.LocatorAttempts)
	}
	if len(st.Assertions) != 1 || st.Assertions[0].Kind != string(skillpkg.AssertValueEquals) ||
		st.Assertions[0].Expr != "value == ${inputs.query}" || !st.Assertions[0].Passed {
		t.Errorf("断言判定回查不一致: %+v", st.Assertions)
	}

	gotRun, err := runs.GetRun(ctx, run.RunID)
	if err != nil {
		t.Fatalf("GetRun = %v, want nil", err)
	}
	if gotRun.TokenCost != 42 {
		t.Errorf("回查 TokenCost = %d, want 42", gotRun.TokenCost)
	}
}

// TestGovcTrustScoreWritePathClosedLoop：真实 registry 入库技能包 + 真实
// runmodel 派生数据 → TrustUpdater 只经 registry.Registry 接口写入 →
// GetTrustScore 读回 [0,1] 同值（design D7：不绕过 registry 写路径）。
func TestGovcTrustScoreWritePathClosedLoop(t *testing.T) {
	ctx := context.Background()
	reg, err := registry.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("registry.OpenSQLite = %v, want nil", err)
	}
	t.Cleanup(func() { reg.Close() })

	doc, err := os.ReadFile(filepath.Join(moduleRoot(t), "pkg", "skillpkg", "testdata", "blueprint-example.json"))
	if err != nil {
		t.Fatalf("读取技能包 testdata 失败: %v", err)
	}
	if _, err := reg.RegisterVersion(ctx, doc); err != nil {
		t.Fatalf("RegisterVersion = %v, want nil", err)
	}

	runs, err := runmodel.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("runmodel.OpenSQLite = %v, want nil", err)
	}
	t.Cleanup(func() { runs.Close() })
	base := time.Now().UTC().Add(-time.Hour)
	for i := 0; i < 6; i++ {
		run := govcNewRun(fmt.Sprintf("run_govc_trust_%d", i),
			runmodel.ModeReplay, runmodel.StatusSucceeded, base.Add(time.Duration(i)*time.Minute))
		if err := runs.CreateRun(ctx, run); err != nil {
			t.Fatalf("CreateRun[%d] = %v, want nil", i, err)
		}
	}

	// reg 以 registry.Registry 接口形态直接充当 writer：写入只经接口。
	updater := observability.NewTrustUpdater(runs, reg, nil, observability.Options{})
	score, _, err := updater.UpdateTrustScore(ctx, govcSkillRef)
	if err != nil {
		t.Fatalf("UpdateTrustScore = %v, want nil", err)
	}
	if score <= 0 || score > 1 {
		t.Errorf("score = %v, want (0,1]（6 连续成功回放应产生正分）", score)
	}
	got, err := reg.GetTrustScore(ctx, govcSkillRef)
	if err != nil {
		t.Fatalf("GetTrustScore = %v, want nil", err)
	}
	if got != score {
		t.Errorf("registry 读回 trust_score = %v, want %v（写读同值闭环）", got, score)
	}
}

// govcStateView 是 8.7 artifact 闭环用的 RunStateView fake：按 runID 控制
// 终态判定，pending 审批点恒为无。
type govcStateView struct{ terminal map[string]bool }

func (v govcStateView) IsTerminal(_ context.Context, runID string) (bool, error) {
	return v.terminal[runID], nil
}

func (v govcStateView) HasPendingEscalation(context.Context, string) (bool, error) {
	return false, nil
}

// TestGovcArtifactURIRoundTripSurvivesGC：sensing 产出的 artifact:// URI 在
// observability.ArtifactGC 跑过一轮清理后仍可按原 URI 回读原字节——治理
// 只删到期文件，不迁移不改名，URI 契约不因治理而破坏（design D11）。
func TestGovcArtifactURIRoundTripSurvivesGC(t *testing.T) {
	ctx := context.Background()
	baseDir := t.TempDir()
	store := sensing.NewArtifactStore(baseDir)

	payload := []byte("govc-fake-png-bytes")
	uri, err := store.Put("x", 0, payload, nil)
	if err != nil {
		t.Fatalf("Put = %v, want nil", err)
	}
	if uri != "artifact://run_x/step0.png" {
		t.Fatalf("URI = %q, want artifact://run_x/step0.png（契约冻结形态）", uri)
	}
	// 陪跑一个到期可清理的 Run：证明 Sweep 确实在删，"保护"断言才非空转。
	goneURI, err := store.Put("gone", 0, []byte("expired"), nil)
	if err != nil {
		t.Fatalf("Put(gone) = %v, want nil", err)
	}

	gc := observability.NewArtifactGC(baseDir,
		govcStateView{terminal: map[string]bool{"gone": true}},
		observability.Options{ArtifactRetention: time.Nanosecond})
	report, err := gc.Sweep(ctx, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatalf("Sweep = %v, want nil", err)
	}
	if len(report.DeletedRuns) != 1 || report.DeletedRuns[0] != "gone" {
		t.Fatalf("DeletedRuns = %v, want [gone]", report.DeletedRuns)
	}
	if _, err := store.Get(goneURI); err == nil {
		t.Error("到期且无引用的 artifact 应被清理，Get 仍成功")
	}

	got, err := store.Get(uri)
	if err != nil {
		t.Fatalf("清理后按原 URI 回读失败: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Error("回读字节与写入不一致：URI 契约被治理破坏")
	}
}

// ---- 8.8 存储可移植与不侵入 ----

var govcRegistryTables = []string{"skill", "skill_version", "site_memory"}

// govcRegistryTableSQL 直读 sqlite_master 取 registry 三表的建表 SQL：
// DDL 逐字节一致是"迁移不触既有表"的最强证据（回查数据可能掩盖 ALTER）。
func govcRegistryTableSQL(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, name := range govcRegistryTables {
		var ddl string
		if err := db.QueryRow(
			`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = ?`, name,
		).Scan(&ddl); err != nil {
			t.Fatalf("读取表 %s 的 DDL 失败: %v", name, err)
		}
		out[name] = ddl
	}
	return out
}

// TestGovcSharedDBMigrationsIdempotentAndNonIntrusive：五组迁移在同一共库上
// 依次装配 + 显式重跑第二遍全部幂等成功，且 registry 三表 DDL 与装配前
// 完全一致（design D13、蓝图 05 §8）。
func TestGovcSharedDBMigrationsIdempotentAndNonIntrusive(t *testing.T) {
	db := govcOpenSharedDB(t)
	if _, err := registry.NewSQLiteOn(db); err != nil {
		t.Fatalf("registry 装配失败: %v", err)
	}
	baseline := govcRegistryTableSQL(t, db)

	if _, err := runmodel.NewStoreOn(db); err != nil {
		t.Fatalf("runmodel 装配失败: %v", err)
	}
	if _, err := policy.NewStoreOn(db); err != nil {
		t.Fatalf("policy 装配失败: %v", err)
	}
	if _, err := vault.NewStoreOn(db); err != nil {
		t.Fatalf("vault 装配失败: %v", err)
	}
	if _, err := observability.NewRunStoreOn(db, nil); err != nil {
		t.Fatalf("observability 装配失败: %v", err)
	}

	// 各自版本记账表独立（*_schema_migrations），重跑必须幂等。
	for name, migrate := range map[string]func(*sql.DB) error{
		"registry":      registry.Migrate,
		"runmodel":      runmodel.Migrate,
		"policy":        policy.Migrate,
		"vault":         vault.Migrate,
		"observability": observability.Migrate,
	} {
		if err := migrate(db); err != nil {
			t.Errorf("%s 第二遍 Migrate 应幂等成功: %v", name, err)
		}
	}

	after := govcRegistryTableSQL(t, db)
	for _, name := range govcRegistryTables {
		if after[name] != baseline[name] {
			t.Errorf("registry 表 %s 的 DDL 被治理迁移改动:\nbefore: %s\nafter:  %s",
				name, baseline[name], after[name])
		}
	}

	// 治理表确已入驻：防"互不侵入"断言因迁移根本没跑而空转。
	for _, name := range []string{"run", "heal_event", "escalation", "site_policy", "vault_secret", "obs_step_trace"} {
		var n int
		if err := db.QueryRow(
			`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, name,
		).Scan(&n); err != nil || n != 1 {
			t.Errorf("治理表 %s 未建成 (n=%d, err=%v)", name, n, err)
		}
	}
}

var govcForbiddenEngineImports = []string{"database/sql", "modernc.org/sqlite"}

// TestGovcOrchestratorDoesNotLeakSQLEngine：编排层（internal/orchestrator
// 非测试文件）不 import 数据库引擎 API——读写只经 runmodel.Store 接口
// （spec run-model「RUN 持久化与存储可移植」）。
func TestGovcOrchestratorDoesNotLeakSQLEngine(t *testing.T) {
	root := filepath.Join(moduleRoot(t), "internal", "orchestrator")
	fset := token.NewFileSet()
	scanned := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, perr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if perr != nil {
			t.Errorf("解析 %s 失败: %v", path, perr)
			return nil
		}
		scanned++
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			for _, forbidden := range govcForbiddenEngineImports {
				if p == forbidden || strings.HasPrefix(p, forbidden+"/") {
					t.Errorf("%s import 了 %q：编排层只允许经 runmodel.Store 接口读写（8.8）", path, p)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("遍历 %s 失败: %v", root, err)
	}
	if scanned == 0 {
		t.Fatal("未扫描到任何 orchestrator 生产文件，扫描逻辑异常")
	}
}

// ---- 8.10 回滚验证（可执行代理断言）----

// TestGovcPlaceholderComponentsStartStop：四治理组件零参构造（不带任何治理
// 注入，等价"还原为占位"的组件语义）仍可 Start/Stop——回滚不需要改
// daemon.Component 契约（design Migration Plan）。
func TestGovcPlaceholderComponentsStartStop(t *testing.T) {
	ctx := context.Background()
	for _, c := range []daemon.Component{
		orchestrator.New(), policy.New(), vault.New(), observability.New(),
	} {
		if err := c.Start(ctx); err != nil {
			t.Errorf("%s 占位形态 Start = %v, want nil", c.Name(), err)
		}
		if err := c.Stop(ctx); err != nil {
			t.Errorf("%s 占位形态 Stop = %v, want nil", c.Name(), err)
		}
	}
}

// TestGovcRollbackRetainsWrittenRows：共库写入 RUN/HEAL_EVENT 后，不经
// runmodel 接口、仅用 registry 侧共享连接直查行数 >0——模拟"回滚撤掉
// runmodel 包"后，已写数据按存储契约（表结构）保留可查。
func TestGovcRollbackRetainsWrittenRows(t *testing.T) {
	ctx := context.Background()
	db := govcOpenSharedDB(t)
	store := govcRunStore(t, db)

	run := govcNewRun("run_govc_retain", runmodel.ModeReplay, runmodel.StatusSucceeded, time.Now().UTC())
	if err := store.CreateRun(ctx, run); err != nil {
		t.Fatalf("CreateRun = %v, want nil", err)
	}
	ev := &runmodel.HealEvent{
		ID: "heal_govc_retain", RunID: run.RunID, Step: "n1",
		Level: runmodel.HealL1, Outcome: runmodel.HealSucceeded, At: time.Now().UTC(),
	}
	if err := store.AppendHealEvent(ctx, ev); err != nil {
		t.Fatalf("AppendHealEvent = %v, want nil", err)
	}

	for _, table := range []string{"run", "heal_event"} {
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil {
			t.Fatalf("直查 %s 失败: %v", table, err)
		}
		if n == 0 {
			t.Errorf("%s 表应保留已写数据（回滚后可查），got 0 行", table)
		}
	}
}

// TestGovcProtoUntouchedByGovernance：browsernode.proto 不含治理面词汇——
// 治理变更不触传输契约的字面守护（design Migration Plan「无 proto 变更」）。
func TestGovcProtoUntouchedByGovernance(t *testing.T) {
	content := strings.ToLower(loadBrowserNodeProto(t))
	for _, banned := range []string{"run_model", "orchestration"} {
		if strings.Contains(content, banned) {
			t.Errorf("browsernode.proto 出现 %q：治理不得触碰传输契约（8.10）", banned)
		}
	}
}
