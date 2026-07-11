// Package daemon 拥有 praxisd 的生命周期编排：Component 接口、注册表、
// 信号处理与健康/状态端点。它是 daemon-runtime capability 的实现宿主。
package daemon

import "context"

// Component 是控制面组件的生命周期契约（design.md D1）。
// API 面刻意锁定为三方法：M1/M4 变更以替换实现的方式接入，
// 不得要求扩展此接口（Health/Reload 等按需另行提案）。
type Component interface {
	Name() string
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
}
