// locator_replay_independence_test.go 守护 locator-repository 的 I-4/I-6
// 运行时半边（change 任务 6.2，spec「回放正常路径零依赖」；gate：M1
// replay-interpreter 已落地归档）：
//   - locator 表不存在时确定性回放照常完成且 token_cost == 0；
//   - 统计馈入失败（存储已关闭）不改变回放产出；
//   - 仓库中已有未回写的重排建议时，回放仍按技能包内静态 rank 尝试定位。
//
// 静态半边（interpreter ↛ locator 的 import 隔离）见 locator_isolation_test.go。
package invariants

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"sync"
	"testing"

	"google.golang.org/grpc"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/drivers/fake"
	"github.com/WW-AI-Lab/Agent-RPA/internal/interpreter"
	"github.com/WW-AI-Lab/Agent-RPA/internal/locator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"

	_ "modernc.org/sqlite"
)

// lriDoc 是最小可回放技能包：navigate → click（ax 0.9 + attr 0.7）→ done。
// ax rank 高于 attr 是测试 3 的前提：统计将反转二者优劣，回放不得消费之。
const lriDoc = `{
  "manifest": {
    "skill_ref": "login@invariant.example", "version": "1.0.0",
    "site": "invariant.example", "name": "登录",
    "description": "I-4/I-6 运行时守护样例", "when_to_use": "仅测试",
    "status": "draft"
  },
  "io": {"inputs": {}, "secrets": [], "output_schema": {"type": "object"}},
  "action_graph": {
    "entry": "n1",
    "nodes": {
      "n1": {"type": "navigate", "intent": "打开登录页", "next": "n2",
        "args": {"url": "https://invariant.example/login"},
        "assertions": [{"kind": "url_matches", "expr": "login"}]},
      "n2": {"type": "click", "intent": "点击登录", "next": "done",
        "target_locators": [
          {"kind": "ax", "value": "role=button,name~=登录", "rank": 0.9},
          {"kind": "attr", "value": "data-testid=login", "rank": 0.7}
        ],
        "assertions": [{"kind": "element_appears", "expr": "role=dialog"}]}
    }
  },
  "provenance": {"explored_by": {"model": "fable-5", "at": "2026-07-11T00:00:00Z"}}
}`

const (
	lriAXValue   = "role=button,name~=登录"
	lriAttrValue = "data-testid=login"
)

// resolveSpy 包装契约 client，按序记录 Resolve 尝试的候选 value：
// 回放消费哪个定位器、以什么顺序，是"仍按包内静态 rank"断言的观测面。
type resolveSpy struct {
	browsernode.BrowserNodeClient
	mu     sync.Mutex
	values []string
}

func (s *resolveSpy) Resolve(ctx context.Context, in *browsernode.ResolveRequest, opts ...grpc.CallOption) (*browsernode.ResolveResponse, error) {
	s.mu.Lock()
	for _, c := range in.GetLocator().GetCandidates() {
		s.values = append(s.values, c.GetValue())
	}
	s.mu.Unlock()
	return s.BrowserNodeClient.Resolve(ctx, in, opts...)
}

func (s *resolveSpy) attempted() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.values...)
}

// lriReplay 对文档执行一次确定性回放（Doc 路径：先过 skillpkg 校验）。
func lriReplay(t *testing.T, client browsernode.BrowserNodeClient, doc []byte) *interpreter.RunResult {
	t.Helper()
	ctx := context.Background()
	launched, err := client.LaunchSession(ctx, &browsernode.LaunchSessionRequest{})
	if err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}
	t.Cleanup(func() {
		_, _ = client.CloseSession(ctx, &browsernode.CloseSessionRequest{Session: launched.GetSession()})
	})
	res, err := interpreter.NewInterpreter(nil).Run(ctx, interpreter.RunRequest{
		Doc: doc, Client: client, Session: launched.GetSession(),
	})
	if err != nil {
		t.Fatalf("确定性回放应成功: %v", err)
	}
	return res
}

// TestLocatorReplayZeroTokenWithoutRepository 覆盖 spec「无仓库时回放照常
// 0 Token」：registry 库上从未执行 locator 迁移（两张 locator 表不存在），
// 注册的技能照常回放且 token_cost == 0。
func TestLocatorReplayZeroTokenWithoutRepository(t *testing.T) {
	ctx := context.Background()
	dsn := filepath.Join(t.TempDir(), "praxis.db")
	reg, err := registry.OpenSQLite(dsn)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = reg.Close() })
	ver, err := reg.RegisterVersion(ctx, []byte(lriDoc))
	if err != nil {
		t.Fatalf("RegisterVersion: %v", err)
	}

	// 前提确认：locator 表确实不存在（迁移从未执行）。
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var n int
	if err := db.QueryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name LIKE 'locator_%'`,
	).Scan(&n); err != nil {
		t.Fatalf("查询 sqlite_master: %v", err)
	}
	if n != 0 {
		t.Fatalf("前提破坏：库中存在 %d 张 locator 表", n)
	}

	stored, err := reg.GetVersion(ctx, ver.SkillRef, ver.Version)
	if err != nil {
		t.Fatalf("GetVersion: %v", err)
	}
	res := lriReplay(t, fake.NewHarness(t), stored.Document)
	if res.TokenCost != 0 {
		t.Fatalf("无仓库回放 token_cost = %d, want 0（I-4/I-6）", res.TokenCost)
	}
	if err := res.AssertZeroTokens(); err != nil {
		t.Fatalf("零断言应通过: %v", err)
	}
	for _, rec := range res.Journal {
		if rec.Status != interpreter.NodeStatusOK {
			t.Errorf("节点 %s 状态 = %s, want ok（产出正常）", rec.NodeID, rec.Status)
		}
	}
}

// TestLocatorStatsFeedFailureDoesNotAffectReplay 覆盖 spec「仓库不可用时
// 馈入失败不影响调用方」的回放侧：编排方回放后异步馈入统计，存储已不可用
// 时馈入返回可忽略错误；再次回放的产出与馈入前逐字节一致且仍 0 Token。
func TestLocatorStatsFeedFailureDoesNotAffectReplay(t *testing.T) {
	ctx := context.Background()
	dsn := filepath.Join(t.TempDir(), "praxis.db")
	reg, err := registry.OpenSQLite(dsn)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = reg.Close() })
	ver, err := reg.RegisterVersion(ctx, []byte(lriDoc))
	if err != nil {
		t.Fatalf("RegisterVersion: %v", err)
	}

	client := fake.NewHarness(t)
	first := lriReplay(t, client, []byte(lriDoc))

	// 存储先建后关：馈入路径存在但不可用（比"从未存在"更严格的降级面）。
	store, err := locator.OpenSQLite(dsn, reg)
	if err != nil {
		t.Fatalf("locator.OpenSQLite: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	feedErr := store.RecordHit(ctx, locator.LocatorIdentity{
		SkillRef: ver.SkillRef, NodeID: "n2",
		Kind: skillpkg.LocatorAX, Value: lriAXValue,
	})
	if feedErr == nil {
		t.Fatal("已关闭存储的馈入应返回错误（可忽略的降级结果）")
	}

	// 馈入失败被忽略后，回放产出不受任何影响。
	second := lriReplay(t, client, []byte(lriDoc))
	firstJSON, _ := json.Marshal(first.Outputs)
	secondJSON, _ := json.Marshal(second.Outputs)
	if string(firstJSON) != string(secondJSON) {
		t.Errorf("馈入失败改变了回放产出: %s vs %s", firstJSON, secondJSON)
	}
	if second.TokenCost != 0 {
		t.Errorf("token_cost = %d, want 0", second.TokenCost)
	}
}

// TestLocatorUnwrittenRerankDoesNotAffectReplay 覆盖 spec「未回写的重排不
// 影响回放」：统计使 attr 优于 ax、Rerank 建议 attr 应最高，但建议未经
// self-heal 回写产生新版本——回放仍按包内静态 rank 先试 ax。
func TestLocatorUnwrittenRerankDoesNotAffectReplay(t *testing.T) {
	ctx := context.Background()
	dsn := filepath.Join(t.TempDir(), "praxis.db")
	reg, err := registry.OpenSQLite(dsn)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = reg.Close() })
	ver, err := reg.RegisterVersion(ctx, []byte(lriDoc))
	if err != nil {
		t.Fatalf("RegisterVersion: %v", err)
	}

	store, err := locator.OpenSQLite(dsn, reg)
	if err != nil {
		t.Fatalf("locator.OpenSQLite: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.IndexVersion(ctx, ver.SkillRef, ver.Version); err != nil {
		t.Fatalf("IndexVersion: %v", err)
	}
	axID := locator.LocatorIdentity{SkillRef: ver.SkillRef, NodeID: "n2", Kind: skillpkg.LocatorAX, Value: lriAXValue}
	attrID := locator.LocatorIdentity{SkillRef: ver.SkillRef, NodeID: "n2", Kind: skillpkg.LocatorAttr, Value: lriAttrValue}
	for i := 0; i < 10; i++ {
		if err := store.RecordMiss(ctx, axID); err != nil {
			t.Fatalf("RecordMiss(ax): %v", err)
		}
		if err := store.RecordHit(ctx, attrID); err != nil {
			t.Fatalf("RecordHit(attr): %v", err)
		}
	}

	// 前提确认：重排建议确实把 attr 排到 ax 之上（仓库里存在"更优"建议）。
	pkg, report := skillpkg.Validate([]byte(lriDoc))
	if !report.Valid() {
		t.Fatalf("样例文档必须先过校验: %s", report.Error())
	}
	suggestion, err := locator.Rerank(pkg.ActionGraph.Nodes["n2"].TargetLocators, map[locator.LocatorKey]locator.Stats{
		{Kind: skillpkg.LocatorAX, Value: lriAXValue}:     {Hits: 0, Attempts: 10},
		{Kind: skillpkg.LocatorAttr, Value: lriAttrValue}: {Hits: 10, Attempts: 10},
	})
	if err != nil {
		t.Fatalf("Rerank: %v", err)
	}
	if suggestion[0].Kind != skillpkg.LocatorAttr {
		t.Fatalf("前提破坏：重排建议应把 attr 排最高, got %+v", suggestion)
	}

	// 建议未回写：registry 无新版本，回放仍按包内静态 rank（ax 0.9 优先）。
	spy := &resolveSpy{BrowserNodeClient: fake.NewHarness(t)}
	res := lriReplay(t, spy, []byte(lriDoc))
	if res.TokenCost != 0 {
		t.Errorf("token_cost = %d, want 0", res.TokenCost)
	}
	attempts := spy.attempted()
	if len(attempts) == 0 || attempts[0] != lriAXValue {
		t.Errorf("回放首个定位尝试 = %v, want 包内静态最高 rank 的 ax %q（不消费仓库建议）", attempts, lriAXValue)
	}
	versions, err := reg.ListVersions(ctx, ver.SkillRef)
	if err != nil {
		t.Fatalf("ListVersions: %v", err)
	}
	if len(versions) != 1 {
		t.Errorf("版本数 = %d, want 1（建议不产生新版本）", len(versions))
	}
}
