// options_test.go 验证套件扩展的注入点（agent-driver-adapters 任务 1.5）：
// WithAdapterConfig / WithBackendFixture 生效，且缺省行为与现状一致
// （既有调用点回归由 suite_test.go 不修改全绿承担）。
package contracttest

import (
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
)

// pickyAdapter 只接受特定 endpoint 的配置：用于证明注入配置真的被套件
// 全部子测试使用（缺省 ValidAdapterConfig 会被它拒绝）。
type pickyAdapter struct {
	FakeAdapter
	wantEndpoint string
}

func (p *pickyAdapter) Configure(cfg cognition.AdapterConfig) error {
	if cfg.Params["endpoint"] != p.wantEndpoint {
		return &configMismatchError{got: cfg.Params["endpoint"], want: p.wantEndpoint}
	}
	return p.FakeAdapter.Configure(cfg)
}

type configMismatchError struct{ got, want string }

func (e *configMismatchError) Error() string {
	return "endpoint mismatch: got " + e.got + " want " + e.want
}

func TestWithAdapterConfigInjection(t *testing.T) {
	cfg := cognition.AdapterConfig{
		Name: "picky", Type: cognition.AdapterOpenAICompatible,
		Params: map[string]string{"endpoint": "http://127.0.0.1:9/custom"},
	}
	RunAdapterContract(t, "PickyStatic", func() cognition.Adapter {
		a := &pickyAdapter{FakeAdapter: *NewFakeAdapter(), wantEndpoint: "http://127.0.0.1:9/custom"}
		return a
	}, WithAdapterConfig(cfg))
}

func TestWithBackendFixtureInjection(t *testing.T) {
	setups := 0
	cleanups := 0
	fixture := func(t *testing.T) cognition.AdapterConfig {
		setups++
		t.Cleanup(func() { cleanups++ })
		return cognition.AdapterConfig{
			Name: "picky", Type: cognition.AdapterOpenAICompatible,
			Params: map[string]string{"endpoint": "http://127.0.0.1:9/fixture"},
		}
	}
	RunAdapterContract(t, "PickyFixture", func() cognition.Adapter {
		return &pickyAdapter{FakeAdapter: *NewFakeAdapter(), wantEndpoint: "http://127.0.0.1:9/fixture"}
	}, WithBackendFixture(fixture))

	if setups == 0 {
		t.Fatal("fixture setup 从未被调用")
	}
	if cleanups != setups {
		t.Errorf("fixture 生命周期不完整: setup=%d cleanup=%d（子测试结束时 Cleanup 应已执行）",
			setups, cleanups)
	}
}

// fixture 优先于静态配置（端点是动态的）。
func TestFixtureOverridesStaticConfig(t *testing.T) {
	static := cognition.AdapterConfig{Name: "s", Type: cognition.AdapterOpenAICompatible,
		Params: map[string]string{"endpoint": "http://127.0.0.1:9/static"}}
	RunAdapterContract(t, "FixtureWins", func() cognition.Adapter {
		return &pickyAdapter{FakeAdapter: *NewFakeAdapter(), wantEndpoint: "http://127.0.0.1:9/dyn"}
	},
		WithAdapterConfig(static),
		WithBackendFixture(func(t *testing.T) cognition.AdapterConfig {
			return cognition.AdapterConfig{Name: "d", Type: cognition.AdapterOpenAICompatible,
				Params: map[string]string{"endpoint": "http://127.0.0.1:9/dyn"}}
		}))
}

// 缺省路径回归：不传 Option 时套件用 ValidAdapterConfig（与现状逐字节一致）。
func TestDefaultConfigUnchanged(t *testing.T) {
	so := &suiteOptions{}
	got := so.resolveConfig(t)
	want := ValidAdapterConfig("contract-test")
	if got.Name != want.Name || got.Type != want.Type ||
		got.Params["endpoint"] != want.Params["endpoint"] ||
		got.Params["api_key"] != want.Params["api_key"] {
		t.Errorf("缺省配置漂移: got %+v want %+v", got, want)
	}
}
