// explore_seams.go 冻结探索 Run 与相邻组件的接缝类型（explore-record-crystallize
// 任务 1.1/6.4，主 agent 定稿）。探索侧实现（explore.go / observe.go / act.go /
// extract.go）只依赖本文件与 recorder 的数据契约：
//   - 传输：只经 browsernode.BrowserNodeClient 契约（I-1），经 NodeDialer 注入；
//   - 结晶：Run 达成后经 Crystallizer 接口移交轨迹（design：调用关系）；
//   - 认知：探索链路不依赖 cognition —— 思考在外部 Agent 侧（I-6）。
package orchestrator

import (
	"context"
	"errors"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/recorder"
)

// NodeDialer 建立到 BrowserNode 驱动的连接并返回契约 client 与释放函数。
// 真实驱动（transport-driver-cdp-t2 / browser-runtime-lifecycle）就绪前，
// daemon 装配注入 NoTransportDialer；测试注入 drivers/fake 的 bufconn client。
type NodeDialer func(ctx context.Context) (client browsernode.BrowserNodeClient, release func() error, err error)

// ErrNoTransport 表示传输驱动尚未装配（M1 并行变更 gate，tasks 7.6）。
var ErrNoTransport = errors.New("orchestrator: no browser transport driver configured")

// NoTransportDialer 是传输缺席时的占位拨号器：返回结构化错误而非 panic，
// 保证 daemon 起停与组件装配不被 M1 并行变更阻塞。
func NoTransportDialer(ctx context.Context) (browsernode.BrowserNodeClient, func() error, error) {
	return nil, nil, ErrNoTransport
}

// Crystallizer 是探索 Run 目标达成后移交完整录制轨迹的接缝。
// 实现由 internal/crystallizer 的四步流水线 + 注册表入库适配（cmd/praxisd 装配）。
type Crystallizer interface {
	Crystallize(ctx context.Context, meta recorder.TraceMeta, entries []recorder.Entry) (*CrystallizeOutcome, error)
}

// CrystallizeOutcome 是结晶成功后的 draft 技能包引用（spec：返回结晶结果引用）。
type CrystallizeOutcome struct {
	SkillRef string
	Version  string
	// Doc 是通过 skill-package validator 的完整技能包 JSON。
	Doc []byte
}
