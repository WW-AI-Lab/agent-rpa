// registry.go 实现 cognition.AdapterRegistry 的进程内注册表与
// AdapterConfig.Type → 构造器工厂（tasks 1.4，design D7/D9）。
package adapters

import (
	"fmt"
	"sort"
	"sync"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
)

// Registry 是并发安全的内存注册表。适配器是配置项而非代码依赖：
// 表内容完全由装配期的配置驱动（I-6）。
type Registry struct {
	mu sync.RWMutex
	m  map[string]cognition.Adapter
}

var _ cognition.AdapterRegistry = (*Registry)(nil)

// NewRegistry 创建空注册表。
func NewRegistry() *Registry {
	return &Registry{m: map[string]cognition.Adapter{}}
}

// Register 注册命名适配器；重名拒注——命名表是配置的镜像，重名意味着
// 装配逻辑错误，静默覆盖会让先注册的适配器泄漏（Close 无人调用）。
func (r *Registry) Register(name string, a cognition.Adapter) error {
	if name == "" {
		return fmt.Errorf("%w: 注册名不得为空", ErrConfig)
	}
	if a == nil {
		return fmt.Errorf("%w: 适配器实例不得为 nil", ErrConfig)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.m[name]; exists {
		return fmt.Errorf("%w: 适配器名 %q 已注册", ErrConfig, name)
	}
	r.m[name] = a
	return nil
}

// Resolve 按名解析适配器。
func (r *Registry) Resolve(name string) (cognition.Adapter, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	a, ok := r.m[name]
	return a, ok
}

// Names 返回已注册名的排序快照（输出确定性，便于日志与断言）。
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.m))
	for name := range r.m {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Deps 是工厂注入给适配器实现的共享依赖。
type Deps struct {
	// Secrets 解析 %vault:...% 占位（I-5 消费端口）；生产实现由 M4 vault
	// 注入，开发环境可用 EnvSecretResolver。
	Secrets SecretResolver
	// Sessions 供 attached 专属适配器按 run_id 取反向回调通道；
	// 真实实现由 M5 mcp-agent-interface 注入，缺省 nil（等效无在场会话）。
	Sessions CallbackSessionSource
}

// New 是 AdapterConfig.Type → 适配器实例的工厂（design D7）。
// 只构造不配置：Configure 由装配链在注册前显式调用（错误归装配期）。
func New(t cognition.AdapterType, deps Deps) (cognition.Adapter, error) {
	switch t {
	case cognition.AdapterMCPClient:
		return NewMCPClientAdapter(deps.Secrets), nil
	case cognition.AdapterOpenAICompatible:
		return NewOpenAICompatAdapter(deps.Secrets), nil
	case cognition.AdapterCLI:
		return NewOpenClawAdapter(deps.Secrets), nil
	case cognition.AdapterMCPServerInbound:
		return NewCursorCallbackAdapter(deps.Sessions), nil
	default:
		return nil, fmt.Errorf("%w: %q", ErrUnknownAdapterType, t)
	}
}
