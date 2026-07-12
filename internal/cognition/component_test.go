// component_test.go 验证装配接线（agent-driver-adapters 任务 6.1，
// spec「装配注册与零配置降级（I-6）」）：零配置仅 human、Probe 失败降级
// 告警不阻断启动、Stop 逐一释放。fake 注册表/工厂在本文件内定义——
// 父包测试不得 import adapters 子包（import 环），真实工厂的装配闭环
// 由 test/integration 的 SC9 用例覆盖。
package cognition

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"testing"
)

// asmRegistry 是测试用注册表（并发安全、重名拒注，语义对齐 adapters.Registry）。
type asmRegistry struct {
	mu sync.Mutex
	m  map[string]Adapter
}

func newAsmRegistry() *asmRegistry { return &asmRegistry{m: map[string]Adapter{}} }

func (r *asmRegistry) Register(name string, a Adapter) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.m[name]; ok {
		return fmt.Errorf("duplicate adapter %q", name)
	}
	r.m[name] = a
	return nil
}

func (r *asmRegistry) Resolve(name string) (Adapter, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.m[name]
	return a, ok
}

func (r *asmRegistry) Names() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	names := make([]string, 0, len(r.m))
	for n := range r.m {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// asmAdapter 是可编程 fake：记录 Configure/Probe/Close 调用。
type asmAdapter struct {
	mu           sync.Mutex
	configureErr error
	probeErr     error
	closeCount   int
	configured   []AdapterConfig
}

func (a *asmAdapter) Configure(cfg AdapterConfig) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.configured = append(a.configured, cfg)
	return a.configureErr
}

func (a *asmAdapter) Probe(ctx context.Context) error { return a.probeErr }

func (a *asmAdapter) Invoke(ctx context.Context, env *Envelope) (*Result, error) {
	return &Result{Value: &LocatorBundle{Locators: []Locator{{Strategy: "css", Value: "#x", Confidence: 0.9}}}}, nil
}

func (a *asmAdapter) Capabilities() AgentCaps { return AgentCaps{StructuredOutput: true} }

func (a *asmAdapter) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.closeCount++
	return nil
}

func (a *asmAdapter) CloseCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.closeCount
}

// scenario「零配置照常启动」：settings 缺省时装配成功且注册表仅含 human，
// 认知需求经 human fallback 返回 needs-human（无 LLM 调用、进程不崩溃）。
func TestAssembly_ZeroConfigOnlyHuman(t *testing.T) {
	reg := newAsmRegistry()
	svc := New(WithAdapterRuntime(reg, func(cfg AdapterConfig) (Adapter, error) {
		t.Fatalf("零配置不得构造任何适配器，收到 %+v", cfg)
		return nil, nil
	}))

	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("零配置 Start 必须成功: %v", err)
	}
	if names := reg.Names(); len(names) != 1 || names[0] != HumanAdapterName {
		t.Fatalf("零配置注册表应仅含 human, got %v", names)
	}
	router := svc.Router()
	if router == nil {
		t.Fatal("装配后 Router 不得为 nil")
	}

	env := &Envelope{
		RequestType:  RequestRelocate,
		RunID:        "run-zero",
		ReturnSchema: SchemaLocatorBundle,
	}
	res, err := router.Dispatch(context.Background(), env)
	if err != nil {
		t.Fatalf("无驱动 Dispatch 必须降级而非报错: %v", err)
	}
	if !res.NeedsHuman {
		t.Error("无驱动请求必须落 needs-human")
	}
	if res.Usage.Total() != 0 {
		t.Errorf("human fallback 不得产生 token 用量: %+v", res.Usage)
	}
	if err := svc.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

// scenario「Probe 失败不阻断启动」：探测失败产生结构化告警、适配器保留注册。
func TestAssembly_ProbeFailureDegradesToAlert(t *testing.T) {
	bad := &asmAdapter{probeErr: errors.New("backend unreachable")}
	reg := newAsmRegistry()
	var alerts []string
	svc := New(
		WithSettings(&CognitionSettings{
			AttachedPreferCaller: true,
			DefaultHealer:        DriverRef{Adapter: "bad-healer", Model: DefaultModel},
			DefaultExplorer:      DriverRef{Model: DefaultModel},
			Adapters: map[string]AdapterConfig{
				"bad-healer": {Name: "bad-healer", Type: AdapterOpenAICompatible},
			},
			Fallback: HumanAdapterName,
		}),
		WithAdapterRuntime(reg, func(cfg AdapterConfig) (Adapter, error) { return bad, nil }),
		WithAssemblyAlert(func(name string, err error) {
			alerts = append(alerts, fmt.Sprintf("%s: %v", name, err))
		}),
	)

	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("Probe 失败不得令 Start 失败: %v", err)
	}
	if len(alerts) != 1 {
		t.Fatalf("应产生一条 Probe 告警, got %v", alerts)
	}
	if _, ok := reg.Resolve("bad-healer"); !ok {
		t.Error("Probe 失败的适配器必须保留注册")
	}
	if err := svc.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

// Configure 失败与 Probe 失败性质不同：前者是用户可修的配置错误，硬失败。
func TestAssembly_ConfigureFailureIsFatal(t *testing.T) {
	bad := &asmAdapter{configureErr: errors.New("sandbox not isolated")}
	svc := New(
		WithSettings(&CognitionSettings{
			Adapters: map[string]AdapterConfig{
				"claw": {Name: "claw", Type: AdapterCLI},
			},
			Fallback: HumanAdapterName,
		}),
		WithAdapterRuntime(newAsmRegistry(), func(cfg AdapterConfig) (Adapter, error) { return bad, nil }),
	)
	if err := svc.Start(context.Background()); err == nil {
		t.Fatal("Configure 失败必须令装配硬失败")
	}
	if bad.CloseCount() != 1 {
		t.Errorf("Configure 失败的实例必须被 Close 释放, closeCount=%d", bad.CloseCount())
	}
}

// scenario「停止期资源释放」：Stop 对全部已注册适配器调用 Close。
func TestAssembly_StopClosesAllAdapters(t *testing.T) {
	a1 := &asmAdapter{}
	a2 := &asmAdapter{}
	instances := map[string]*asmAdapter{"one": a1, "two": a2}
	svc := New(
		WithSettings(&CognitionSettings{
			Adapters: map[string]AdapterConfig{
				"one": {Name: "one", Type: AdapterMCPClient},
				"two": {Name: "two", Type: AdapterOpenAICompatible},
			},
			Fallback: HumanAdapterName,
		}),
		WithAdapterRuntime(newAsmRegistry(), func(cfg AdapterConfig) (Adapter, error) {
			return instances[cfg.Name], nil
		}),
	)
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := svc.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if a1.CloseCount() != 1 || a2.CloseCount() != 1 {
		t.Errorf("Stop 必须逐一 Close: one=%d two=%d", a1.CloseCount(), a2.CloseCount())
	}
	if svc.Router() != nil {
		t.Error("Stop 后 Router 应复位为 nil")
	}
}

// 配置表中的保留名 human 不得顶替内置兜底：忽略 + 告警。
func TestAssembly_HumanNameReserved(t *testing.T) {
	reg := newAsmRegistry()
	var alerts int
	svc := New(
		WithSettings(&CognitionSettings{
			Adapters: map[string]AdapterConfig{
				HumanAdapterName: {Name: HumanAdapterName, Type: AdapterOpenAICompatible},
			},
			Fallback: HumanAdapterName,
		}),
		WithAdapterRuntime(reg, func(cfg AdapterConfig) (Adapter, error) {
			t.Fatal("保留名条目不得进工厂")
			return nil, nil
		}),
		WithAssemblyAlert(func(string, error) { alerts++ }),
	)
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if alerts != 1 {
		t.Errorf("保留名条目应产生一条告警, got %d", alerts)
	}
	human, ok := reg.Resolve(HumanAdapterName)
	if !ok {
		t.Fatal("human 必须在注册表")
	}
	if _, isBuiltin := human.(*HumanEscalationAdapter); !isBuiltin {
		t.Error("human 名下必须是内置 HumanEscalationAdapter")
	}
	_ = svc.Stop(context.Background())
}

// 占位形态向后兼容：未注入 adapters 运行时的零参 New() 起停零行为。
func TestAssembly_PlaceholderCompat(t *testing.T) {
	svc := New()
	if err := svc.Start(context.Background()); err != nil {
		t.Fatalf("占位 Start: %v", err)
	}
	if svc.Router() != nil {
		t.Error("占位形态不装配 Router")
	}
	if err := svc.Stop(context.Background()); err != nil {
		t.Fatalf("占位 Stop: %v", err)
	}
}
