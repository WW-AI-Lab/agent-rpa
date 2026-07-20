package orchestrator

// perception_state.go 收敛 orchestrator 对感知事实的防御性复制。
// 上层可读取 PageState，但不应获得 Run 内用于 snapshot/epoch
// 绑定的可变指针。

import (
	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"google.golang.org/protobuf/proto"
)

func clonePageState(state *browsernode.PageState) *browsernode.PageState {
	if state == nil {
		return nil
	}
	return proto.Clone(state).(*browsernode.PageState)
}

func cloneAxNode(node *browsernode.AxNode) *browsernode.AxNode {
	if node == nil {
		return nil
	}
	return proto.Clone(node).(*browsernode.AxNode)
}
