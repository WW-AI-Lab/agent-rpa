// helpers_test.go 提供测试共享的轨迹夹具与 cognition 侧内存桩
// （AdapterRegistry / AuditRecorder），全部零网络零 LLM。
package crystallizer

import (
	"sync"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// searchMeta / searchTrace 是"搜索图书并抽取价格"的标准成功轨迹：
// navigate → type(意图参数) → click → extract，覆盖四步默认路径。
func searchMeta() recorder.TraceMeta {
	return recorder.TraceMeta{
		RunID:           "run-001",
		Site:            "books.example.com",
		Intent:          "搜索图书并抽取价格",
		ExploredByModel: "fable-5",
		StartedAt:       "2026-07-11T03:00:00Z",
	}
}

func searchTrace() []recorder.Entry {
	return []recorder.Entry{
		{
			StepID: "s1", Action: recorder.ActionNavigate, Intent: "打开图书站首页",
			Input: &recorder.InputBinding{Source: recorder.SourceConstant, Value: "https://books.example.com"},
			Assertions: []recorder.AssertionCandidate{
				{Kind: skillpkg.AssertURLMatches, Expr: "https://books\\.example\\.com/.*"},
			},
			PageFingerprint: "fp-home",
		},
		{
			StepID: "s2", Action: recorder.ActionTypeText, Intent: "输入搜索关键词",
			Input: &recorder.InputBinding{Source: recorder.SourceIntentParam, Value: "golang", ParamHint: "query"},
			Locators: []recorder.LocatorCandidate{
				{Kind: skillpkg.LocatorCSS, Value: "#search-input"},
				{Kind: skillpkg.LocatorAX, Value: "role=searchbox name=搜索"},
			},
			Assertions: []recorder.AssertionCandidate{
				{Kind: skillpkg.AssertValueEquals, Expr: "#search-input"},
			},
		},
		{
			StepID: "s3", Action: recorder.ActionClick, Intent: "提交搜索",
			Locators: []recorder.LocatorCandidate{
				{Kind: skillpkg.LocatorAX, Value: "role=button name=搜索"},
				{Kind: skillpkg.LocatorCSS, Value: "#submit"},
			},
			Assertions: []recorder.AssertionCandidate{
				{Kind: skillpkg.AssertElementAppears, Expr: ".results"},
			},
			PageFingerprint: "fp-results",
		},
		{
			StepID: "s4", Action: recorder.ActionExtract, Intent: "抽取图书标题与价格",
			ExtractSchema: map[string]skillpkg.ExtractField{
				"title": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".title"}, Type: "string"},
				"price": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".price"}, Type: "number", Regex: "[0-9.]+"},
			},
			OutputFields: []string{"title", "price"},
			Assertions: []recorder.AssertionCandidate{
				{Kind: skillpkg.AssertNonempty, Expr: "title"},
			},
		},
	}
}

// loginMeta / loginTrace 覆盖四种输入来源 + wait/select 节点：
// navigate(常量) → type(无 hint 意图参数) → type(机密) → click →
// wait(候选条件) → extract → type(步间引用) → select(常量)。
func loginMeta() recorder.TraceMeta {
	return recorder.TraceMeta{
		RunID:           "run-002",
		Site:            "shop.example.com",
		Intent:          "登录并按昵称搜索",
		ExploredByModel: "fable-5",
		StartedAt:       "2026-07-11T04:00:00Z",
	}
}

func loginTrace() []recorder.Entry {
	twoKinds := func(css string) []recorder.LocatorCandidate {
		return []recorder.LocatorCandidate{
			{Kind: skillpkg.LocatorAX, Value: "role=textbox name=" + css},
			{Kind: skillpkg.LocatorCSS, Value: css},
		}
	}
	return []recorder.Entry{
		{
			StepID: "l1", Action: recorder.ActionNavigate, Intent: "打开登录页",
			Input: &recorder.InputBinding{Source: recorder.SourceConstant, Value: "https://shop.example.com/login"},
		},
		{
			StepID: "l2", Action: recorder.ActionTypeText, Intent: "输入用户名",
			Input:    &recorder.InputBinding{Source: recorder.SourceIntentParam, Value: "alice"},
			Locators: twoKinds("#username"),
		},
		{
			StepID: "l3", Action: recorder.ActionTypeText, Intent: "输入密码",
			Input:    &recorder.InputBinding{Source: recorder.SourceSecret, Value: "%vault:shop/password%"},
			Locators: twoKinds("#password"),
		},
		{
			StepID: "l4", Action: recorder.ActionClick, Intent: "点击登录按钮",
			Locators: []recorder.LocatorCandidate{
				{Kind: skillpkg.LocatorAX, Value: "role=button name=登录"},
				{Kind: skillpkg.LocatorCSS, Value: "#login-btn"},
			},
		},
		{
			StepID: "l5", Action: recorder.ActionWait, Intent: "等待跳转到主页",
			Assertions: []recorder.AssertionCandidate{
				{Kind: skillpkg.AssertCustom, Expr: "dashboard-loaded"},
			},
		},
		{
			StepID: "l6", Action: recorder.ActionExtract, Intent: "抽取用户昵称",
			ExtractSchema: map[string]skillpkg.ExtractField{
				"nickname": {Locator: skillpkg.LocatorRef{Kind: skillpkg.LocatorCSS, Value: ".nickname"}, Type: "string"},
			},
			OutputFields: []string{"nickname"},
		},
		{
			StepID: "l7", Action: recorder.ActionTypeText, Intent: "把昵称填入搜索框",
			Input: &recorder.InputBinding{
				Source: recorder.SourceStepOutput, FromStepID: "l6", FromField: "nickname",
			},
			Locators: twoKinds("#search"),
		},
		{
			StepID: "l8", Action: recorder.ActionSelect, Intent: "选择排序方式",
			Input:    &recorder.InputBinding{Source: recorder.SourceConstant, Value: "价格从低到高"},
			Locators: twoKinds("#sort"),
		},
	}
}

// memRegistry 是 cognition.AdapterRegistry 的内存桩（辅助计量测试用）。
type memRegistry struct{ m map[string]cognition.Adapter }

func newMemRegistry() *memRegistry { return &memRegistry{m: map[string]cognition.Adapter{}} }

func (r *memRegistry) Register(name string, a cognition.Adapter) error {
	r.m[name] = a
	return nil
}

func (r *memRegistry) Resolve(name string) (cognition.Adapter, bool) {
	a, ok := r.m[name]
	return a, ok
}

func (r *memRegistry) Names() []string {
	names := make([]string, 0, len(r.m))
	for n := range r.m {
		names = append(names, n)
	}
	return names
}

// memAudit 是记录型 AuditRecorder：断言"辅助调用被计量"scenario 用。
type memAudit struct {
	mu      sync.Mutex
	entries []cognition.AuditEntry
}

func (m *memAudit) Record(e cognition.AuditEntry) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries = append(m.entries, e)
}

func (m *memAudit) Entries() []cognition.AuditEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]cognition.AuditEntry(nil), m.entries...)
}
