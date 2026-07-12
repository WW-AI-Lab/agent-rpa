// governance_i5_secrets_test.go 守护 I-5 的脱敏否定用例（orchestration-governance
// 任务 8.3）：真实 vault + runmodel + observability 共库端到端串联——机密经
// Broker 解引用进入进程内存后，Run 记录、Run Store 留痕、HEAL_EVENT/ESCALATION、
// Vault 库文件与 /statusz 全部只见 %vault:...% 占位。
//
// 断言一律直读存储引擎原始行/文件字节而非经接口回查：接口层可能格式化/截断
// 掩盖泄漏，原始字节才是"明文不落任何持久化"的最终防线。
package invariants

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/config"
	"github.com/WW-AI-Lab/Agent-RPA/internal/observability"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
	"github.com/WW-AI-Lab/Agent-RPA/internal/vault"
)

// gov5 前缀隔离本文件符号：本包已有 vaultKey/fakePlaintext 等常量
// （vault_placeholder_test.go），且另有并发切片在写 8.2/8.5 用例。
const (
	gov5SecretKey   = "ecom.login"
	gov5Placeholder = "%vault:ecom.login%"
	gov5Plaintext   = "s3cret-Passw0rd"
)

// gov5MasterKeyHex 是 32 字节主密钥的 hex 编码（仅测试用，无真实价值）。
var gov5MasterKeyHex = strings.Repeat("6b", 32)

// gov5Fixture 聚合一次端到端串联所需的真实组件：共库（registry.OpenSQLiteDB）
// 上装配 vault/runmodel/observability。构造完成时机密已入库并经 Broker 解引用
// 一次——明文自此存在于进程内存（Redactor 登记表），后续全部持久化出口
// 必须仍只见占位，这正是否定用例要制造的最坏前提。
type gov5Fixture struct {
	db       *sql.DB
	redactor *vault.Redactor
	broker   *vault.Broker
	runs     runmodel.Store
	obs      *observability.RunStore
}

func gov5Setup(t *testing.T) *gov5Fixture {
	t.Helper()
	t.Setenv(vault.DefaultKeyEnv, gov5MasterKeyHex)
	ctx := context.Background()

	db, err := registry.OpenSQLiteDB(":memory:")
	if err != nil {
		t.Fatalf("打开共库失败: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	vaultStore, err := vault.NewStoreOn(db)
	if err != nil {
		t.Fatalf("vault 存储装配失败: %v", err)
	}
	v := vault.NewVault(vaultStore, nil)
	if err := v.PutSecret(ctx, gov5SecretKey, vault.KindCredential, []byte(gov5Plaintext)); err != nil {
		t.Fatalf("PutSecret = %v, want nil", err)
	}

	redactor := vault.NewRedactor()
	broker := vault.NewBroker(v, redactor)
	plain, err := broker.Resolve(ctx, gov5Placeholder)
	if err != nil {
		t.Fatalf("Resolve(%s) = %v, want nil", gov5Placeholder, err)
	}
	if plain != gov5Plaintext {
		t.Fatalf("Resolve 明文不一致: got %q, want %q", plain, gov5Plaintext)
	}

	runs, err := runmodel.NewStoreOn(db)
	if err != nil {
		t.Fatalf("runmodel 存储装配失败: %v", err)
	}
	obs, err := observability.NewRunStoreOn(db, redactor.Redact)
	if err != nil {
		t.Fatalf("observability 存储装配失败: %v", err)
	}
	return &gov5Fixture{db: db, redactor: redactor, broker: broker, runs: runs, obs: obs}
}

// gov5DumpTable 直读整表全部列拼为一段文本，供"原始行无明文"断言。
// 用 NullString 承接任意列类型（含 escalation.disposed_at 的 NULL）。
func gov5DumpTable(t *testing.T, db *sql.DB, table string) string {
	t.Helper()
	rows, err := db.Query("SELECT * FROM " + table)
	if err != nil {
		t.Fatalf("直读 %s 表失败: %v", table, err)
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil {
		t.Fatalf("读取 %s 列名失败: %v", table, err)
	}
	var b strings.Builder
	for rows.Next() {
		vals := make([]any, len(cols))
		for i := range vals {
			vals[i] = new(sql.NullString)
		}
		if err := rows.Scan(vals...); err != nil {
			t.Fatalf("扫描 %s 原始行失败: %v", table, err)
		}
		for _, v := range vals {
			if ns := v.(*sql.NullString); ns.Valid {
				b.WriteString(ns.String)
				b.WriteByte('\n')
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("遍历 %s 原始行失败: %v", table, err)
	}
	return b.String()
}

func gov5CreateRun(t *testing.T, store runmodel.Store, runID string) *runmodel.Run {
	t.Helper()
	now := time.Now().UTC()
	run := &runmodel.Run{
		RunID:     runID,
		Mode:      runmodel.ModeReplay,
		SkillRef:  "search-and-compare@ecom-x",
		Inputs:    map[string]any{"query": "机械键盘", "password": gov5Placeholder},
		Tier:      "T1",
		Identity:  runmodel.Identity{Profile: "default", Seed: "seed-01"},
		Status:    runmodel.StatusQueued,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := store.CreateRun(context.Background(), run); err != nil {
		t.Fatalf("CreateRun = %v, want nil", err)
	}
	return run
}

// TestGov5RunRecordOnlyPlaceholder：含密码输入的 Run 落库后，run 表原始行
// 只见 %vault:...% 占位、无明文（spec run-model「Run 记录字段与统一承载」）。
func TestGov5RunRecordOnlyPlaceholder(t *testing.T) {
	fx := gov5Setup(t)
	gov5CreateRun(t, fx.runs, "run_gov5_record")

	dump := gov5DumpTable(t, fx.db, "run")
	// 先证占位在场：否则"无明文"断言会因根本没写入而空转。
	if !strings.Contains(dump, gov5Placeholder) {
		t.Fatalf("run 表原始行应含占位 %q:\n%s", gov5Placeholder, dump)
	}
	if strings.Contains(dump, gov5Plaintext) {
		t.Errorf("run 表原始行泄漏明文 %q:\n%s", gov5Plaintext, dump)
	}
}

// TestGov5RunStoreTraceRedactsEchoedSecret：页面把机密回显进 intent/定位器值/
// 断言表达时，注入 vault Redactor 的 RunStore 在落库前主动擦除为占位
// （spec vault「日志与留痕脱敏」的"页面回显机密被擦除"等价断言）。
func TestGov5RunStoreTraceRedactsEchoedSecret(t *testing.T) {
	fx := gov5Setup(t)
	ctx := context.Background()
	run := gov5CreateRun(t, fx.runs, "run_gov5_trace")

	steps := []observability.StepTrace{{
		NodeID: "n1",
		Type:   "type",
		Intent: "输入密码 " + gov5Plaintext,
		Status: "ok",
		LocatorAttempts: []observability.StepLocatorAttempt{
			{Kind: "css", Value: "input[value='" + gov5Plaintext + "']", Rank: 0.9, Hit: true},
		},
		Assertions: []observability.StepAssertion{
			{Kind: "value_equals", Expr: "value == " + gov5Plaintext, Passed: true, OnFail: "heal"},
		},
	}}
	if err := fx.obs.SaveTrace(ctx, run.RunID, steps); err != nil {
		t.Fatalf("SaveTrace = %v, want nil", err)
	}

	dump := gov5DumpTable(t, fx.db, "obs_step_trace")
	if !strings.Contains(dump, gov5Placeholder) {
		t.Fatalf("obs_step_trace 原始行应含占位 %q（擦除应替换为占位而非删除）:\n%s", gov5Placeholder, dump)
	}
	if strings.Contains(dump, gov5Plaintext) {
		t.Errorf("obs_step_trace 原始行泄漏明文 %q:\n%s", gov5Plaintext, dump)
	}

	// 回看接口（人/Agent 消费面）同样只见占位。
	got, err := fx.obs.Trace(ctx, run.RunID)
	if err != nil || len(got) != 1 {
		t.Fatalf("Trace = (%d 步, %v), want (1 步, nil)", len(got), err)
	}
	if want := "输入密码 " + gov5Placeholder; got[0].Intent != want {
		t.Errorf("回看 intent = %q, want %q", got[0].Intent, want)
	}
}

// TestGov5HealEscalationRowsNoPlaintext：HEAL_EVENT/ESCALATION 落库后表原始行
// 无明文；escalation 的 reason/context_ref 以占位承载机密引用
// （spec run-model「HEAL_EVENT 完整持久化」「ESCALATION 持久化」）。
func TestGov5HealEscalationRowsNoPlaintext(t *testing.T) {
	fx := gov5Setup(t)
	ctx := context.Background()
	run := gov5CreateRun(t, fx.runs, "run_gov5_events")
	now := time.Now().UTC()

	heal := &runmodel.HealEvent{
		ID: "heal_gov5_1", RunID: run.RunID, Step: "n1",
		Level: runmodel.HealL1, Outcome: runmodel.HealSucceeded, At: now,
	}
	if err := fx.runs.AppendHealEvent(ctx, heal); err != nil {
		t.Fatalf("AppendHealEvent = %v, want nil", err)
	}
	esc := &runmodel.Escalation{
		ID: "esc_gov5_1", RunID: run.RunID, Kind: runmodel.EscalationNeedsHuman,
		Reason:     "需要人工回填 " + gov5Placeholder,
		ContextRef: "vaultref:" + gov5Placeholder,
		At:         now, Disposition: runmodel.DispositionPending,
	}
	if err := fx.runs.AppendEscalation(ctx, esc); err != nil {
		t.Fatalf("AppendEscalation = %v, want nil", err)
	}

	for _, table := range []string{"heal_event", "escalation"} {
		if dump := gov5DumpTable(t, fx.db, table); strings.Contains(dump, gov5Plaintext) {
			t.Errorf("%s 表原始行泄漏明文 %q:\n%s", table, gov5Plaintext, dump)
		}
	}
	if dump := gov5DumpTable(t, fx.db, "escalation"); !strings.Contains(dump, gov5Placeholder) {
		t.Errorf("escalation 原始行应以占位承载机密引用 %q:\n%s", gov5Placeholder, dump)
	}
}

// TestGov5VaultFileNoPlaintextBytes：文件型 SQLite 落一条机密后整库文件字节
// 不含明文、可找到 base64 密文特征（spec vault「Vault 加密静态存储」的
// "库文件直读不得明文"scenario）。
func TestGov5VaultFileNoPlaintextBytes(t *testing.T) {
	t.Setenv(vault.DefaultKeyEnv, gov5MasterKeyHex)
	ctx := context.Background()

	dbPath := filepath.Join(t.TempDir(), "vault.db")
	store, err := vault.OpenSQLite(dbPath)
	if err != nil {
		t.Fatalf("OpenSQLite(%s) = %v, want nil", dbPath, err)
	}
	v := vault.NewVault(store, nil)
	if err := v.PutSecret(ctx, gov5SecretKey, vault.KindCredential, []byte(gov5Plaintext)); err != nil {
		t.Fatalf("PutSecret = %v, want nil", err)
	}
	rec, err := store.Get(ctx, gov5SecretKey)
	if err != nil {
		t.Fatalf("Store.Get = %v, want nil", err)
	}

	raw, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("直读库文件失败: %v", err)
	}
	if bytes.Contains(raw, []byte(gov5Plaintext)) {
		t.Errorf("库文件字节含明文 %q：机密未加密落盘", gov5Plaintext)
	}
	// 密文特征在场：base64 编码的密文原样存在于文件中，且密文自身不含明文
	// 字节串——证明是加密（AES-256-GCM）而非可逆编码。
	if !bytes.Contains(raw, []byte(base64.StdEncoding.EncodeToString(rec.Ciphertext))) {
		t.Error("库文件中找不到 base64 密文特征：落盘形态与存储契约不符")
	}
	if bytes.Contains(rec.Ciphertext, []byte(gov5Plaintext)) {
		t.Error("密文包含明文字节串：疑似仅做了编码而非加密")
	}
}

// TestGov5StatuszNoPlaintextNoBareKey：机密已在进程内存被解引用的前提下，
// 完整装配的 daemon /statusz 输出不含明文与裸 key
// （spec vault「日志与留痕脱敏」对 /statusz 出口的要求）。
func TestGov5StatuszNoPlaintextNoBareKey(t *testing.T) {
	// fixture 的意义在于制造前提：明文已被 Resolve 进本进程内存。
	gov5Setup(t)

	path := writeTempConfig(t, `
daemon:
  listen: "127.0.0.1:0"
  log:
    format: json
    level: info
cognition:
  api_key: "`+gov5Placeholder+`"
vault: {}
`)
	cfg, _, err := config.Load(path)
	if err != nil {
		t.Fatalf("config.Load = %v, want nil", err)
	}

	d, srv := assembleDaemon(t, cfg, discardLogger())
	sigs, errCh := startDaemon(t, d, srv)
	code, body := httpGetBody(t, "http://"+srv.Addr()+"/statusz")
	stopDaemon(t, sigs, errCh)

	if code != http.StatusOK {
		t.Fatalf("statusz = %d, want 200", code)
	}
	for _, banned := range []string{gov5Plaintext, gov5SecretKey} {
		if strings.Contains(body, banned) {
			t.Errorf("statusz body 不得包含 %q:\n%s", banned, body)
		}
	}
}
