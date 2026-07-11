package daemon

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
)

// ComponentState 描述注册表视角下单个组件的状态，供 /statusz 汇报。
type ComponentState string

const (
	StateRegistered ComponentState = "registered"
	StateRunning    ComponentState = "running"
	StateStopped    ComponentState = "stopped"
	StateFailed     ComponentState = "failed"
)

// Registry 以显式注册顺序编排组件：顺序 Start、逆序 Stop。
// 选择切片式注册而非 DI 容器（design.md：显式顺序可审计，13 个组件规模下 DI 是过度设计）。
type Registry struct {
	mu         sync.Mutex
	components []Component
	states     map[string]ComponentState
	started    []Component // 仅含已成功 Start 的组件，逆序 Stop 的依据
	logger     *slog.Logger
}

func NewRegistry(logger *slog.Logger) *Registry {
	if logger == nil {
		logger = slog.Default()
	}
	return &Registry{
		states: make(map[string]ComponentState),
		logger: logger,
	}
}

// Register 追加组件；注册顺序即启动顺序。重名组件视为装配错误。
func (r *Registry) Register(c Component) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	name := c.Name()
	if _, exists := r.states[name]; exists {
		return fmt.Errorf("component %q already registered", name)
	}
	r.components = append(r.components, c)
	r.states[name] = StateRegistered
	return nil
}

// StartAll 按注册顺序启动全部组件。任一 Start 失败即逆序停止
// 已启动组件并返回错误（spec：组件启动失败中止 daemon）。
func (r *Registry) StartAll(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.components {
		r.logger.Debug("starting component", "component", c.Name())
		if err := c.Start(ctx); err != nil {
			r.states[c.Name()] = StateFailed
			r.logger.Error("component start failed", "component", c.Name(), "error", err)
			r.stopStartedLocked(ctx)
			return fmt.Errorf("start component %q: %w", c.Name(), err)
		}
		r.states[c.Name()] = StateRunning
		r.started = append(r.started, c)
		r.logger.Info("component started", "component", c.Name())
	}
	return nil
}

// StopAll 逆序停止全部已启动组件，聚合而非短路错误：
// 单个组件 Stop 失败不应阻止其余组件释放资源。
func (r *Registry) StopAll(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stopStartedLocked(ctx)
}

func (r *Registry) stopStartedLocked(ctx context.Context) error {
	var errs []error
	for i := len(r.started) - 1; i >= 0; i-- {
		c := r.started[i]
		r.logger.Debug("stopping component", "component", c.Name())
		if err := c.Stop(ctx); err != nil {
			r.states[c.Name()] = StateFailed
			r.logger.Error("component stop failed", "component", c.Name(), "error", err)
			errs = append(errs, fmt.Errorf("stop component %q: %w", c.Name(), err))
			continue
		}
		r.states[c.Name()] = StateStopped
		r.logger.Info("component stopped", "component", c.Name())
	}
	r.started = nil
	return errors.Join(errs...)
}

// ComponentStatus 是 /statusz 中 components[] 的单项。
type ComponentStatus struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

// Statuses 按注册顺序返回逐组件状态快照。
func (r *Registry) Statuses() []ComponentStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]ComponentStatus, 0, len(r.components))
	for _, c := range r.components {
		out = append(out, ComponentStatus{Name: c.Name(), State: string(r.states[c.Name()])})
	}
	return out
}
