// mcp.go 是 mcp-agent-interface（M5）的 daemon 装配层（tasks 5.2）：
// 只做接线——ReplayLauncher/ApprovalService 用 agenttools.RunManagerBridge
// （真实实现见 internal/agenttools/orchestration.go），CognitionRouter 经
// lazyRouter 延迟绑定（Router 在 cognition 组件 Start 期装配）。
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
)

// defaultBatchDir 是批量模板/导出文件的落盘目录（与 artifacts 目录同级的
// 本地约定；路径配置化随存储配置 change 落地）。
func defaultBatchDir() string {
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".praxis", "batch")
	}
	return filepath.Join(os.TempDir(), "praxis-batch")
}

// lazyRouter 把 cognition.Service 的 Router 延迟绑定为 agenttools 的
// CognitionRouter 接缝：装配存在环（toolset 需要 Router、cognition 装配
// 需要 mcpserver 会话表、mcpserver 需要 toolset），且 Router 在 cognition
// 组件 Start 期才产出——调用时经 holder 解引用打破环；未装配（无驱动形态）
// 返回 ErrNoAdapter 语义（explore_task 据此结构化拒绝，I-6）。
type lazyRouter struct {
	holder *struct{ svc *cognition.Service }
}

var _ cognition.Router = (*lazyRouter)(nil)

func (r *lazyRouter) Dispatch(ctx context.Context, env *cognition.Envelope) (*cognition.Result, error) {
	if r.holder.svc != nil {
		if router := r.holder.svc.Router(); router != nil {
			return router.Dispatch(ctx, env)
		}
	}
	return nil, fmt.Errorf("praxisd: cognition 路由未装配（无驱动形态）: %w", cognition.ErrNoAdapter)
}
