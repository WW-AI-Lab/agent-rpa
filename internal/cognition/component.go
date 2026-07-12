// Package cognition 拥有 Cognition Port：把认知请求委托给外部 Agent 并计量 Token。
// 本文件是 cognition 组件的装配接线（agent-driver-adapters 任务 6.1，非冻结面）：
// Start 期完成 设置 → 工厂构造 → Configure → 注册 → NewRouter 装配，
// Stop 期逐一 Close()。
//
// 依赖方向约束（design D1）：父包不 import adapters 子包——注册表实例与
// type → 构造器工厂全部经 Option 注入（daemon 装配层传入 adapters 的实现），
// 父包只对冻结契约面编程，避免 import 环。
package cognition

import (
	"context"
	"fmt"
	"sort"

	"github.com/WW-AI-Lab/Agent-RPA/internal/daemon"
)

// AdapterFactory 按装配配置构造适配器实例（adapters 包工厂的注入形态）。
type AdapterFactory func(cfg AdapterConfig) (Adapter, error)

// AssemblyAlert 承接装配期的降级告警（Probe 失败等，design D9）：
// 告警而非失败——外部 Agent 可达性不得绑架确定性能力（I-6）。
type AssemblyAlert func(adapterName string, err error)

// Service 是 cognition 组件：装配适配器注册表与 Router，管理适配器生命周期。
type Service struct {
	settings *CognitionSettings
	registry AdapterRegistry
	factory  AdapterFactory
	sessions CallerSessionSource
	audit    AuditRecorder
	alert    AssemblyAlert
	human    Adapter

	router Router
	// managed 是 Start 期装配成功的适配器（含 human），Stop 期逐一 Close。
	managed []Adapter
}

var _ daemon.Component = (*Service)(nil)

// Option 配置 Service 装配依赖。
type Option func(*Service)

// WithSettings 注入已解析校验的 cognition 设置；缺省等效零配置（仅 human）。
func WithSettings(s *CognitionSettings) Option {
	return func(svc *Service) { svc.settings = s }
}

// WithAdapterRuntime 注入注册表实例与 type → 构造器工厂（adapters 包实现）。
// 未注入时组件保持占位语义：Start/Stop 立即成功、不装配 Router。
func WithAdapterRuntime(registry AdapterRegistry, factory AdapterFactory) Option {
	return func(svc *Service) {
		svc.registry = registry
		svc.factory = factory
	}
}

// WithSessions 注入 attached 路由的会话查询源（M5 前为 inbound 桩）。
func WithSessions(sessions CallerSessionSource) Option {
	return func(svc *Service) { svc.sessions = sessions }
}

// WithAudit 注入审计记录钩子（落地存储归 M4 观测面）。
func WithAudit(audit AuditRecorder) Option {
	return func(svc *Service) { svc.audit = audit }
}

// WithAssemblyAlert 注入装配期告警钩子；nil 安全（静默降级仍不阻断启动）。
func WithAssemblyAlert(alert AssemblyAlert) Option {
	return func(svc *Service) { svc.alert = alert }
}

// WithHumanAdapter 覆写恒注册的 human 兜底实例（缺省 NewHumanEscalationAdapter()；
// 注入点用于挂接升级事件通知钩子）。
func WithHumanAdapter(a Adapter) Option {
	return func(svc *Service) { svc.human = a }
}

// New 创建 cognition 组件实例。零参调用保持占位语义向后兼容。
func New(opts ...Option) *Service {
	s := &Service{}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

func (s *Service) Name() string { return "cognition" }

// Router 返回装配产物；未装配（Start 前或占位形态）为 nil。
// 消费方（self-heal / explore / crystallizer 装配）经此取路由入口。
func (s *Service) Router() Router { return s.router }

// Registry 返回装配的注册表；占位形态为 nil。
func (s *Service) Registry() AdapterRegistry { return s.registry }

// Start 完成装配链（spec「装配注册与零配置降级（I-6）」）：
// human 恒注册 → 配置适配器逐个 工厂构造 → Configure → 注册 → Probe（失败
// 降级告警）→ NewRouter。零配置（settings 缺省）装配成功仅含 human。
// 配置形状/引用/机密/沙箱错误已由启动早期的 ParseConfig+Validate 拦截，
// 此处的 Configure 失败属适配器自身约束（如 openclaw 沙箱强制），
// 视为配置错误硬失败——它与 Probe 的"外部可达性"性质不同。
func (s *Service) Start(ctx context.Context) error {
	if s.registry == nil || s.factory == nil {
		// 占位形态（未注入 adapters 运行时）：保持既有零行为。
		return nil
	}
	settings := s.settings
	if settings == nil {
		settings = defaultSettings()
	}

	human := s.human
	if human == nil {
		human = NewHumanEscalationAdapter()
	}
	if err := s.registry.Register(HumanAdapterName, human); err != nil {
		return fmt.Errorf("cognition: 注册 human 兜底失败: %w", err)
	}
	s.managed = append(s.managed, human)

	for _, name := range sortedAdapterNames(settings.Adapters) {
		if name == HumanAdapterName {
			// human 名位保留给内置兜底：配置同名条目不得顶替降级终点。
			s.alertf(name, fmt.Errorf("cognition: 适配器名 %q 为内置保留名，忽略该配置条目", name))
			continue
		}
		cfg := settings.Adapters[name]
		adapter, err := s.factory(cfg)
		if err != nil {
			return fmt.Errorf("cognition: 适配器 %q 构造失败: %w", name, err)
		}
		if err := adapter.Configure(cfg); err != nil {
			_ = adapter.Close()
			return fmt.Errorf("cognition: 适配器 %q Configure 失败: %w", name, err)
		}
		if err := s.registry.Register(name, adapter); err != nil {
			_ = adapter.Close()
			return fmt.Errorf("cognition: 适配器 %q 注册失败: %w", name, err)
		}
		s.managed = append(s.managed, adapter)

		// Probe 失败降级为结构化告警（design D9）：适配器保留注册，
		// 运行期 Invoke 失败由 Router 既有降级兜底。
		if err := adapter.Probe(ctx); err != nil {
			s.alertf(name, fmt.Errorf("cognition: 适配器 %q 启动探测失败（保留注册，运行期失败将降级人工）: %w", name, err))
		}
	}

	s.router = NewRouter(
		s.registry,
		s.sessions,
		NewSanitizer(nil),
		NewReturnValidator(),
		s.audit,
		settings.AttachedPreferCaller,
		settings.DefaultHealer,
		settings.DefaultExplorer,
	)
	return nil
}

// Stop 逐一 Close 全部装配适配器；聚合错误但不中断释放（尽量全收）。
func (s *Service) Stop(ctx context.Context) error {
	var firstErr error
	for _, a := range s.managed {
		if err := a.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	s.managed = nil
	s.router = nil
	return firstErr
}

func (s *Service) alertf(name string, err error) {
	if s.alert != nil {
		s.alert(name, err)
	}
}

// sortedAdapterNames 让装配顺序确定（map 遍历顺序不定，注册/告警输出可复现）。
func sortedAdapterNames(m map[string]AdapterConfig) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}
