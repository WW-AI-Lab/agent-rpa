package core

import (
	"context"
	"fmt"
	"sync"
)

// FakeNode 是 BrowserNode 契约的最小 in-memory 实现，作为本 change 全部单测/
// 集成测试的契约边界（tasks.md 1.1）。它不属于任何隐身档位，唯一职责是让
// 生命周期/池代码在真实驱动就绪前可被确定性地验证，并守住 I-1：生命周期只依赖
// BrowserNode 接口，替换为真实 gRPC 驱动客户端无需改动上层。
//
// 行为可注入：SelfCheck 报告、LaunchSession 失败、SaveState 结果、CloseSession
// 失败均可用回调覆盖，用来构造 CoherenceFail/GeoMismatch/崩溃/回收等场景。
// 同时维护存活会话计数，供"空闲回收不泄漏"回归断言（tasks.md 6.6）。
type FakeNode struct {
	mu   sync.Mutex
	seq  int
	live map[string]bool // 已 Launch 未 Close 的会话集合

	// 可注入行为（nil 时用确定性缺省：自洽 + 地理一致 + 成功）。
	CapsResult    Caps
	LaunchFunc    func(id IdentitySpec, tier Tier, proxy *ProxySpec) (SessionHandle, error)
	SelfCheckFunc func(s SessionHandle) (CoherenceReport, error)
	SaveStateFunc func(s SessionHandle) (StateRef, error)
	CloseFunc     func(s SessionHandle) error

	// 计数器，供测试断言调用次数（不含机密）。
	LaunchCount    int
	SelfCheckCount int
	SaveStateCount int
	CloseCount     int
}

var _ BrowserNode = (*FakeNode)(nil)

// NewFakeNode 返回一个默认"全部成功、指纹自洽、地理一致"的 fake。
func NewFakeNode() *FakeNode {
	return &FakeNode{
		live: map[string]bool{},
		CapsResult: Caps{
			SupportedTiers: []Tier{TierT2},
			JSExecution:    true,
		},
	}
}

func (f *FakeNode) Capabilities(ctx context.Context) (Caps, error) {
	return f.CapsResult, nil
}

func (f *FakeNode) LaunchSession(ctx context.Context, id IdentitySpec, tier Tier, proxy *ProxySpec) (SessionHandle, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.LaunchCount++
	if f.LaunchFunc != nil {
		h, err := f.LaunchFunc(id, tier, proxy)
		if err == nil {
			f.live[h.ID] = true
		}
		return h, err
	}
	f.seq++
	h := SessionHandle{ID: fmt.Sprintf("fake-sess-%d", f.seq)}
	f.live[h.ID] = true
	return h, nil
}

func (f *FakeNode) SelfCheck(ctx context.Context, s SessionHandle) (CoherenceReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.SelfCheckCount++
	if f.SelfCheckFunc != nil {
		return f.SelfCheckFunc(s)
	}
	return CoherenceReport{Coherent: true, GeoConsistent: true}, nil
}

func (f *FakeNode) SaveState(ctx context.Context, s SessionHandle) (StateRef, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.SaveStateCount++
	if f.SaveStateFunc != nil {
		return f.SaveStateFunc(s)
	}
	// 状态引用只含不透明路径，不含明文机密（I-5）。
	return StateRef{Path: "state://" + s.ID}, nil
}

func (f *FakeNode) CloseSession(ctx context.Context, s SessionHandle) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.CloseCount++
	if f.CloseFunc != nil {
		if err := f.CloseFunc(s); err != nil {
			return err
		}
	}
	delete(f.live, s.ID)
	return nil
}

// LiveCount 返回当前存活（已 Launch 未 Close）的会话数，供无泄漏断言。
func (f *FakeNode) LiveCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.live)
}

// IsLive 报告某会话是否仍存活。
func (f *FakeNode) IsLive(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.live[id]
}

// ---- 常用注入行为的工厂，便于测试表达自检门分支 ----

// CoherenceFailReport 是"指纹不自洽"报告（检出 webdriver 痕迹）。
func CoherenceFailReport() CoherenceReport {
	return CoherenceReport{Coherent: false, WebdriverTrace: true, GeoConsistent: true,
		Notes: []string{"navigator.webdriver detected"}}
}

// GeoMismatchReport 是"地理不一致"报告（指纹自洽但出口地理矛盾）。
func GeoMismatchReport() CoherenceReport {
	return CoherenceReport{Coherent: true, GeoConsistent: false,
		Notes: []string{"exit IP geo mismatches profile timezone"}}
}
