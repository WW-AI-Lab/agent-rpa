// traverse.go 是 action_graph 遍历骨架（主 agent 定稿的共享控制流，tasks 5.2
// 切片禁改）：runGraph 从 entry 沿 next/then/else/body_entry 链路驱动执行，
// execNode 按节点类型分派到各切片实现。契约未定义的节点类型报错中止
// （spec「action_graph 遍历与节点原语执行」），不得跳过或猜测执行。
package interpreter

import (
	"context"
	"fmt"

	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// runGraph 从 entry 执行到图终止（next=done）。
func (e *engine) runGraph(ctx context.Context) error {
	return e.execChain(ctx, e.pkg.ActionGraph.Entry, false)
}

// execChain 从 id 沿控制流执行直至 done（或循环体内的 loop_back）。
// inLoopBody 标记当前链路处于循环体：loop_back 在体内是合法终止哨兵，
// 体外出现属图缺陷（skillpkg 校验已拒，防御在此兜底报错）。
func (e *engine) execChain(ctx context.Context, id string, inLoopBody bool) error {
	for {
		switch id {
		case "", skillpkg.NextDone:
			return nil
		case skillpkg.NextLoopBack:
			if inLoopBody {
				return nil
			}
			return fmt.Errorf("interpreter: %q 出现在循环体外，动作图非法", skillpkg.NextLoopBack)
		}
		next, err := e.execNode(ctx, id)
		if err != nil {
			return err
		}
		id = next
	}
}

// execNode 执行单个节点并返回后继。控制流节点（loop/branch）自管 journal；
// 动作节点统一走 execAction（动作 + 断言 + on_fail 分流，assert.go）。
func (e *engine) execNode(ctx context.Context, id string) (string, error) {
	n, ok := e.pkg.ActionGraph.Nodes[id]
	if !ok {
		return "", fmt.Errorf("interpreter: 引用了不存在的节点 %q，动作图非法", id)
	}

	switch n.Type {
	case skillpkg.NodeLoop:
		// 循环体节点会各自 BeginNode，loop 自身结局按索引回写。
		idx := e.rc.BeginNode(id, n)
		if err := e.execLoop(ctx, id, n); err != nil {
			return "", err
		}
		e.rc.SetNodeStatusAt(idx, NodeStatusOK)
		return n.Next, nil

	case skillpkg.NodeBranch:
		idx := e.rc.BeginNode(id, n)
		next, err := e.execBranch(ctx, id, n)
		if err != nil {
			return "", err
		}
		e.rc.SetNodeStatusAt(idx, NodeStatusOK)
		return next, nil

	case skillpkg.NodeNavigate, skillpkg.NodeClick, skillpkg.NodeTypeText,
		skillpkg.NodeSelect, skillpkg.NodeScroll, skillpkg.NodeWait,
		skillpkg.NodeExtract, skillpkg.NodeAssert, skillpkg.NodeHTTP:
		return e.execAction(ctx, id, n)

	case skillpkg.NodeHuman:
		// human 是契约内的人工升级节点，但 M1 回放无升级通道（属 M5 接口面）；
		// 结构化报错而非静默跳过，保持与"未知类型报错"同等诚实度。
		return "", &NodeError{NodeID: id, Type: n.Type, Intent: n.Intent,
			Reason: "human 节点需人工升级通道，M1 回放不支持"}

	default:
		return "", fmt.Errorf("interpreter: 节点 %q 的类型 %q 不在 skill-package 契约内，拒绝执行", id, n.Type)
	}
}

// performAction 执行动作节点的"动作"部分（不含断言判定）。
// 各 case 由对应切片实现：
//   - navigate/click/type/select/scroll/wait → primitives.go（切片 B）
//   - extract → extract.go（切片 C）
//   - http → controlflow.go（切片 C）
//   - assert 无动作：判定全部在断言阶段（assert.go）
func (e *engine) performAction(ctx context.Context, id string, n skillpkg.Node) error {
	switch n.Type {
	case skillpkg.NodeNavigate:
		return e.execNavigate(ctx, id, n)
	case skillpkg.NodeClick, skillpkg.NodeTypeText, skillpkg.NodeSelect, skillpkg.NodeScroll:
		return e.execInteract(ctx, id, n)
	case skillpkg.NodeWait:
		return e.execWait(ctx, id, n)
	case skillpkg.NodeExtract:
		return e.execExtract(ctx, id, n)
	case skillpkg.NodeHTTP:
		return e.execHTTP(ctx, id, n)
	case skillpkg.NodeAssert:
		return nil
	}
	return fmt.Errorf("interpreter: 节点 %q 的类型 %q 无动作映射", id, n.Type)
}
