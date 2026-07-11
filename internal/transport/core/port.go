package core

import (
	"context"
	"errors"
	"fmt"
)

// BrowserNode 是运行时消费的 BrowserNode 契约最小子集（守 I-1）。
// 生命周期只经此接口与浏览器交互；in-memory FakeNode 与"真实 gRPC 驱动客户端
// 的适配器"都实现它，替换驱动无需改动生命周期/池代码。
//
// 方法子集对应本 change 用到的契约方法：Capabilities/LaunchSession/SelfCheck/
// SaveState/CloseSession（其余 14 方法中的交互原语由回放解释器消费，不在本包）。
type BrowserNode interface {
	Capabilities(ctx context.Context) (Caps, error)
	LaunchSession(ctx context.Context, id IdentitySpec, tier Tier, proxy *ProxySpec) (SessionHandle, error)
	SelfCheck(ctx context.Context, s SessionHandle) (CoherenceReport, error)
	SaveState(ctx context.Context, s SessionHandle) (StateRef, error)
	CloseSession(ctx context.Context, s SessionHandle) error
}

// RejectReason 是 Warming 自检门的拒启原因（browser-lifecycle spec，I-3）。
// 池调度器据此决策换身份/换出口重试。至少区分 CoherenceFail 与 GeoMismatch。
type RejectReason string

const (
	// RejectCoherenceFail：指纹面不自洽（webdriver/headless 痕迹或跨面矛盾）。
	RejectCoherenceFail RejectReason = "CoherenceFail"
	// RejectGeoMismatch：出口 IP 地理与画像时区/语言不一致。
	RejectGeoMismatch RejectReason = "GeoMismatch"
)

// LaunchError 是自检门拒启（Warming→LaunchFailed）时返回的结构化错误，
// 携带可判定的 RejectReason，供池调度器区分重试策略。
type LaunchError struct {
	Reason RejectReason
	Detail string
}

func (e *LaunchError) Error() string {
	if e.Detail == "" {
		return fmt.Sprintf("启动自检拒启：%s", e.Reason)
	}
	return fmt.Sprintf("启动自检拒启：%s（%s）", e.Reason, e.Detail)
}

// RejectReasonOf 从 error 中提取自检门拒启原因；非 LaunchError 返回 ("", false)。
func RejectReasonOf(err error) (RejectReason, bool) {
	var le *LaunchError
	if errors.As(err, &le) {
		return le.Reason, true
	}
	return "", false
}

// ---------------------------------------------------------------------------
// 跨切片交接接口（tasks.md 5.3 由主 agent 钉定，三切片只依赖不修改）
// ---------------------------------------------------------------------------

// ProfileStore 是 profile 切片对外暴露、被 session-pool 与 browser-lifecycle
// 消费的接口。Select 返回稳定身份画像；实现内部按配置阈值做身份轮换与
// 地理一致约束（profile spec）。
type ProfileStore interface {
	// Select 为一次会话请求选取身份：同一逻辑身份返回字节级稳定的 (profile, seed)；
	// 未指定 profile 时按宿主 OS 匹配；达轮换阈值时从候选集轮换；带 ProxyGeo 时
	// 选取地理一致的身份（不一致交自检门以 GeoMismatch 拒启）。
	Select(req IdentityRequest) (Identity, error)
}

// Session 是 browser-lifecycle 切片对外暴露、被 session-pool 消费的单会话句柄。
// 池只经此接口驱动复用/回收/关闭，不感知状态机内部实现。
type Session interface {
	ID() string
	State() State
	Identity() Identity
	Tier() Tier

	// MarkBusy 执行 Ready→Busy（动作开始）。
	MarkBusy(ctx context.Context) error
	// Complete 执行 Busy→Ready（动作完成）。
	Complete(ctx context.Context) error
	// Recover 处理 Busy→Recovering：从 checkpoint 重建并再次经 Warming 自检门；
	// 成功→Ready，重试超限→Failed（返回错误）。
	Recover(ctx context.Context, cp Checkpoint) error

	// Reuse 执行 Parked→Ready（暖复用命中）：复用后仍经 Warming 自检门复检。
	Reuse(ctx context.Context) error
	// Drain 执行 Ready→Draining→Parked：Draining 中调用 SaveState 持久化。
	Drain(ctx context.Context) error
	// Close 关闭底层进程并释放句柄/临时资源，状态归 Idle（Parked→Idle 或失败清理）。
	Close(ctx context.Context) error
}

// Launcher 是 browser-lifecycle 切片对外暴露、被 session-pool 消费的冷启动入口。
// Launch 执行 Idle→Launching→Warming(自检门)→Ready，返回处于 Ready 的会话；
// 自检拒启返回 *LaunchError（带 RejectReason）。
type Launcher interface {
	Launch(ctx context.Context, id Identity, tier Tier, proxy *ProxySpec) (Session, error)
}
