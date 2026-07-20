// browser_transport_wiring_test.go 守护 browser-transport-runtime-wiring 的
// 架构不变量（tasks 4.2/4.3/4.5）：
//   - I-1 依赖边界：进程监督器 / client→core 适配器 / 真实回放器的 Go 侧不得
//     import 任何具体驱动实现库（只经 exec + BrowserNode 契约），也不得有
//     Cognition/LLM 依赖；
//   - I-3/I-4：真实回放器经会话池 Acquire 得到的租约借用底层浏览器句柄执行
//     0 Token 回放，全程不新建旁路连接，回放后经 Release 归还（护栏计数不旁路）；
//   - I-6：无驱动（空池）时会话获取以结构化错误安全失败，daemon 不崩溃。
package invariants

import (
	"context"
	"encoding/json"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/drivers/fake"
	"github.com/WW-AI-Lab/Agent-RPA/internal/orchestrator"
	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/replayrun"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/lifecycle"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/nodeadapter"
	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/profile"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// ---------------------------------------------------------------------------
// 4.2 依赖边界静态守护（I-1）
// ---------------------------------------------------------------------------

// concreteDriverImportPrefixes 是已知的具体浏览器驱动 Go 库前缀：装配层与
// 适配/监督器命中任一即违反 I-1（上层只经 BrowserNode 契约 + exec 外部进程，
// 不依赖具体驱动库）。
var concreteDriverImportPrefixes = []struct {
	prefix string
	reason string
}{
	{"github.com/playwright-community/playwright-go", "Playwright Go 绑定"},
	{"github.com/chromedp/chromedp", "chromedp"},
	{"github.com/chromedp/cdproto", "CDP proto 绑定"},
	{"github.com/go-rod/rod", "go-rod"},
	{"github.com/mafredri/cdp", "mafredri CDP"},
	{"github.com/raff/godet", "godet CDP"},
}

// TestI1DriverWiringImportBoundary 断言 driverproc/nodeadapter/replayrun 三包
// 的非测试源文件不 import 具体驱动库、Cognition 或 LLM SDK（对应 spec「监督器
// SHALL NOT 在 Go 侧 import 任何具体驱动实现库」「适配器是 I-1 落点」）。
func TestI1DriverWiringImportBoundary(t *testing.T) {
	root := moduleRoot(t)
	targets := []string{
		filepath.Join("internal", "transport", "driverproc"),
		filepath.Join("internal", "transport", "nodeadapter"),
		filepath.Join("internal", "replayrun"),
	}
	fset := token.NewFileSet()
	scanned := 0
	for _, rel := range targets {
		dir := filepath.Join(root, rel)
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			// 只扫非测试源文件：测试可 import drivers/fake 充当契约 server，
			// 生产依赖面才是 I-1 的守护对象。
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
				if p == interpreterForbiddenCognitionPrefix || strings.HasPrefix(p, interpreterForbiddenCognitionPrefix+"/") {
					t.Errorf("%s import 了 %q：驱动装配层不得依赖 Cognition（I-1/I-4）", path, p)
				}
				for _, llm := range llmImportPrefixes {
					if strings.HasPrefix(p, llm.prefix) {
						t.Errorf("%s import 了 %q（%s）：驱动装配层不得有 LLM 依赖", path, p, llm.reason)
					}
				}
				for _, drv := range concreteDriverImportPrefixes {
					if strings.HasPrefix(p, drv.prefix) {
						t.Errorf("%s import 了 %q（%s）：违反 I-1，驱动只经 BrowserNode 契约 + exec 进入", path, p, drv.reason)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("遍历 %s 失败: %v", dir, err)
		}
	}
	if scanned == 0 {
		t.Fatal("未扫描到任何源文件，检查目标目录")
	}
}

// ---------------------------------------------------------------------------
// 4.3 回放不变量端到端接线（I-3/I-4）
// ---------------------------------------------------------------------------

// wiringLease 是 transportLease 的等价物（镜像 cmd/praxisd/governance.go 的
// D1 透传语义）：经 sess.Node() 取底层适配器，借出其 RawClient 原始客户端 +
// 会话句柄。回放消费方由此借用会话，不新建旁路连接（守 I-3）。
type wiringLease struct {
	svc  *transport.Service
	sess core.Session
}

func (l *wiringLease) ID() string { return l.sess.ID() }

func (l *wiringLease) Release(ctx context.Context) error {
	return l.svc.ReleaseSession(ctx, l.sess)
}

func (l *wiringLease) BrowserSession() (browsernode.BrowserNodeClient, *browsernode.SessionHandle, *browsernode.PageRef) {
	node := l.sess.Node()
	if node == nil {
		return nil, nil, nil
	}
	raw, ok := node.(interface {
		RawClient() browsernode.BrowserNodeClient
	})
	if !ok {
		return nil, nil, nil
	}
	h := l.sess.Handle()
	p := l.sess.Page()
	var page *browsernode.PageRef
	if p.ID != "" {
		page = &browsernode.PageRef{Id: p.ID}
	}
	return raw.RawClient(), &browsernode.SessionHandle{Id: h.ID}, page
}

// wiringSkills 是最小 SkillSource：返回单个 published 技能。
type wiringSkills struct {
	ref string
	sv  *registry.SkillVersion
}

func (s *wiringSkills) GetVersion(_ context.Context, skillRef, version string) (*registry.SkillVersion, error) {
	if skillRef == s.ref && version == s.sv.Version {
		return s.sv, nil
	}
	return nil, registry.ErrVersionNotFound
}

func (s *wiringSkills) ListSkills(_ context.Context, _ registry.SkillListFilter) ([]*registry.SkillListing, error) {
	return []*registry.SkillListing{{Skill: registry.Skill{SkillRef: s.ref}, PublishedVersion: s.sv.Version}}, nil
}

func wiringPublishedSkill(t *testing.T) *wiringSkills {
	t.Helper()
	pkg := skillpkg.SkillPackage{
		Manifest: skillpkg.Manifest{
			SkillRef: "wiring-min@example.com", Version: "1.0.0", Site: "example.com",
			Name: "接线最小样例", Description: "browser-transport-runtime-wiring 4.3 用",
			WhenToUse: "仅测试", Status: skillpkg.StatusPublished,
		},
		IO: skillpkg.IO{
			Inputs:       map[string]skillpkg.InputSpec{"query": {Type: "string", Required: true}},
			Secrets:      []string{},
			OutputSchema: map[string]any{},
		},
		ActionGraph: skillpkg.ActionGraph{
			Entry: "n1",
			Nodes: map[string]skillpkg.Node{
				"n1": {
					Type:   skillpkg.NodeNavigate,
					Intent: "打开搜索页 ${inputs.query}",
					Args:   &skillpkg.NodeArgs{URL: "https://example.com/search"},
					Assertions: []skillpkg.Assertion{
						{Kind: skillpkg.AssertURLMatches, Expr: "^https://example\\.com/", OnFail: skillpkg.OnFailFail},
					},
					Next: skillpkg.NextDone,
				},
			},
		},
		Provenance: skillpkg.Provenance{ExploredBy: skillpkg.ExploredBy{Model: "fable-5", At: "2026-07-12T00:00:00Z"}},
	}
	doc, err := json.Marshal(pkg)
	if err != nil {
		t.Fatalf("marshal 技能包: %v", err)
	}
	if _, report := skillpkg.Validate(doc); !report.Valid() {
		t.Fatalf("夹具技能包未过契约校验: %s", report.Error())
	}
	return &wiringSkills{
		ref: "wiring-min@example.com",
		sv:  &registry.SkillVersion{SkillRef: "wiring-min@example.com", Version: "1.0.0", Status: skillpkg.StatusPublished, Document: doc},
	}
}

// TestReplayThroughSessionPoolZeroTokenNoBypass 端到端验证 D1 接缝（I-3/I-4）：
// 真实会话池（launcher = client→core 适配器上的 lifecycle）Acquire 出的会话，
// 经租约把底层浏览器客户端借给真实回放器执行 0 Token 回放；断言 token_cost==0、
// 借出的客户端就是池内会话的客户端（无旁路连接）、回放后经池 Release 归还且
// 会话可再次 Acquire（护栏计数不泄漏）。
func TestReplayThroughSessionPoolZeroTokenNoBypass(t *testing.T) {
	ctx := context.Background()
	logger := discardLogger()

	// 真实 BrowserNode 客户端（bufconn，经真实 protobuf 序列化路径）。
	fakeClient := fake.NewHarness(t)
	adapter := nodeadapter.New(fakeClient)

	// 真实会话池：launcher 经 client→core 适配器驱动 lifecycle 状态机；profiles
	// 是真实身份库。经 transport.Service 的 WithBrowser 注入（与 daemon 装配一致）。
	svc := transport.New(core.DefaultRuntimeConfig(), logger,
		transport.WithBrowser(
			lifecycle.New(adapter, core.DefaultRuntimeConfig(), logger),
			profile.New(core.DefaultRuntimeConfig(), logger),
		))
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("transport.Start: %v", err)
	}
	t.Cleanup(func() { _ = svc.Stop(ctx) })

	skills := wiringPublishedSkill(t)
	runner := replayrun.New(skills)

	acquireAndReplay := func(runID string) *orchestrator.ReplayResult {
		esc, err := svc.AcquireForRequest(ctx,
			core.IdentityRequest{Domain: "example.com", Identity: "A"}, core.TierUnspecified)
		if err != nil {
			t.Fatalf("会话 Acquire 失败: %v", err)
		}
		lease := &wiringLease{svc: svc, sess: esc.Session()}

		// 借出的客户端必须就是池内会话的底层客户端（无旁路连接，守 I-3）。
		gotClient, gotSession, _ := lease.BrowserSession()
		if gotClient != adapter.RawClient() {
			t.Fatal("回放借出的客户端不是池内会话的底层客户端（疑似旁路连接，违 I-3）")
		}
		if gotSession == nil || gotSession.GetId() == "" {
			t.Fatal("租约应暴露非空会话句柄")
		}

		res, err := runner.Replay(ctx, orchestrator.ReplayRequest{
			RunID:    runID,
			SkillRef: "wiring-min@example.com",
			Inputs:   map[string]any{"query": "机械键盘"},
			Lease:    lease,
		})
		if err != nil {
			t.Fatalf("回放基础设施失败: %v", err)
		}
		if !res.Succeeded {
			t.Fatalf("回放应成功, FailReason=%q", res.FailReason)
		}
		if res.TokenCost != 0 {
			t.Fatalf("确定性回放 token_cost=%d, want 0（I-4）", res.TokenCost)
		}
		// Navigate 响应产生的页面句柄必须回写到池内会话的只读 Page 视图；
		// 后续暖复用回放由 SessionLease 取得同一 current PageRef，而非恒 nil。
		_, _, currentPage := lease.BrowserSession()
		if currentPage == nil || currentPage.GetId() == "" {
			t.Fatal("回放导航后 SessionLease 应暴露非空当前 PageRef（D1）")
		}
		// 回放后经租约 Release 归还会话（配额回收经会话池单点，不旁路）。
		if err := lease.Release(ctx); err != nil {
			t.Fatalf("Release 归还会话失败: %v", err)
		}
		return res
	}

	acquireAndReplay("run-1")
	// 第二次 Acquire+回放：证明归还后会话可再取（护栏计数不泄漏、暖复用可用）。
	acquireAndReplay("run-2")
}

// ---------------------------------------------------------------------------
// 4.5 I-6 回滚：无驱动空池安全失败
// ---------------------------------------------------------------------------

// TestI6NoDriverEmptyPoolSafeFailure 断言 runtime.driver 缺省/enabled:false 时
// 会话获取以结构化错误安全失败（对应 spec「默认无驱动空池启动」）：transport.New
// 不注入 WithBrowser（空池），AcquireForRequest 返回 error 而非 panic；且驱动
// 配置解析确认 Enabled=false（缺省与显式 false 都是空池）。
func TestI6NoDriverEmptyPoolSafeFailure(t *testing.T) {
	// 缺省 runtime.driver：Enabled=false。
	def, err := core.ParseRuntimeConfig(nil)
	if err != nil {
		t.Fatalf("缺省 runtime 解析不应报错: %v", err)
	}
	if def.Driver.Enabled {
		t.Error("缺省 runtime.driver 应为禁用（无驱动空池，I-6）")
	}

	// 显式 enabled:false：同样禁用，即使无定位字段也不报错（回滚形态）。
	disabled, err := core.ParseRuntimeConfig(map[string]any{
		"driver": map[string]any{"enabled": false},
	})
	if err != nil {
		t.Fatalf("显式禁用驱动不应报错: %v", err)
	}
	if disabled.Driver.Enabled {
		t.Error("显式 enabled:false 应为禁用")
	}

	// 空池 transport（无 WithBrowser，对齐 daemon 禁用驱动分支）：会话获取
	// 返回结构化错误、daemon 不崩溃（I-6）。
	ctx := context.Background()
	svc := transport.New(disabled, discardLogger())
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("空池 transport.Start: %v", err)
	}
	t.Cleanup(func() { _ = svc.Stop(ctx) })

	if _, err := svc.AcquireForRequest(ctx,
		core.IdentityRequest{Domain: "example.com", Identity: "A"}, core.TierUnspecified); err == nil {
		t.Fatal("空池会话获取应返回结构化错误（未装配驱动，I-6），而非成功")
	}
}
