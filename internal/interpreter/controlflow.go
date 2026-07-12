// controlflow.go 实现控制流（tasks 3.4，切片 C，spec「控制流 loop 与
// branch」）：loop（over/as/body_entry/collect_into/limit 顺序迭代）、
// branch（cond→then/else）、http（仅经契约 Fetch 走浏览器自身请求已验证
// 端点，不引入旁路 TLS 层）。控制流求值只依赖绑定变量与页面状态，
// 不引入时间/随机（design Risks：确定性可复现）。
package interpreter

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/pkg/skillpkg"
)

// iterCollector 是活跃 loop 的迭代收集缓冲（seam 由主 agent 冻结）：
// 循环体内 extract 写 buf，每轮结束由 execLoop 把 buf 快照追加进
// collect_into 目标集合。
type iterCollector struct {
	target string // collect_into 目标（去 "output." 前缀后的产出字段名）
	buf    map[string]any
}

// execLoop 执行 loop 节点：枚举 over 定位的列表项（受 limit 截断），
// 每轮把迭代项绑定 as 变量、从 body_entry 执行子图、收集产出。
func (e *engine) execLoop(ctx context.Context, id string, n skillpkg.Node) error {
	// skillpkg 校验已拒缺失字段的技能包；RunRequest.Package 直构路径绕过
	// 校验，防御兜底保持诚实报错而非空指针崩溃。
	if n.Over == nil || n.As == "" || n.BodyEntry == "" {
		return fmt.Errorf("interpreter: 节点 %q 的 loop 缺少 over/as/body_entry", id)
	}
	// M1 迭代来源仅支持 ax：契约 Resolve 只返回单元素，无法枚举列表；
	// 多模态快照的 AX 通道是恒必含且确定性的列表枚举途径。css/visual 等
	// 其余模态的枚举能力留给 multimodal-sensing。
	if n.Over.Kind != skillpkg.LocatorAX {
		return fmt.Errorf("interpreter: 节点 %q 的 loop over kind %q 不受支持（M1 仅支持 ax）", id, n.Over.Kind)
	}

	expr, err := e.bindString(id, n.Over.Value)
	if err != nil {
		return err
	}
	preds, err := parseAxMatcher(id, expr)
	if err != nil {
		return err
	}
	limit, hasLimit, err := e.bindLimit(id, n.Over.Limit)
	if err != nil {
		return err
	}

	resp, err := e.client.Snapshot(ctx, &browsernode.SnapshotRequest{Session: e.session, Page: e.page})
	if err != nil {
		return fmt.Errorf("interpreter: 节点 %q 的 loop 快照采集失败: %w", id, err)
	}
	var items []*browsernode.AxNode
	for _, ax := range resp.GetSnapshot().GetAxTree() {
		if axMatch(ax, preds) {
			items = append(items, ax)
		}
	}
	if hasLimit && len(items) > limit {
		items = items[:limit]
	}

	target := strings.TrimPrefix(n.CollectInto, "output.")
	for _, ax := range items {
		ref := ax.GetRef().GetId()
		// Scope 是 ${card} 裸引用的渲染形态（"ref=N"）：循环体 extract 用
		// 它把抽取限定到当前项，跨轮确定性区分同构卡片。
		item := LoopItem{
			Scope:  fmt.Sprintf("ref=%d", ref),
			Fields: map[string]any{"ref": ref, "role": ax.GetRole(), "name": ax.GetName()},
		}
		restore := e.rc.PushLoopVar(n.As, item)
		prevCollect := e.collect
		if n.CollectInto != "" {
			e.collect = &iterCollector{target: target, buf: map[string]any{}}
		}

		bodyErr := e.execChain(ctx, n.BodyEntry, true)
		if bodyErr == nil && n.CollectInto != "" && len(e.collect.buf) > 0 {
			// 轮末快照追加：collect_into 是产出出口，过脱敏闸（I-5）。
			e.rc.AppendOutput(target, e.rc.RedactValue(e.collect.buf).(map[string]any))
		}
		// 无论成败都还原收集缓冲与迭代变量，嵌套 loop 才能正确回到外层。
		e.collect = prevCollect
		restore()
		if bodyErr != nil {
			// 循环体失败中止整个回放：节点级 on_fail 分流已在 execAction
			// 内消化，穿透到此的是硬失败，继续迭代只会积累无效产出。
			return bodyErr
		}
	}
	return nil
}

// axPredicate 是 over 表达式解析出的单个匹配条件。
type axPredicate struct {
	key string // "role" | "name"
	sub bool   // true 表示 name~= 子串匹配
	val string
}

// parseAxMatcher 解析 loop over 的 AX 匹配表达式（如
// "role=listitem in role=list[结果]"）。
func parseAxMatcher(nodeID, expr string) ([]axPredicate, error) {
	// " in " 右段是容器作用域限定：契约快照的 ax_tree 是平铺的可交互子树，
	// 无父子链可做容器归属判定，M1 先只按项特征匹配；容器过滤待
	// multimodal-sensing 提供结构化 AX 树后补齐。
	if i := strings.Index(expr, " in "); i >= 0 {
		expr = expr[:i]
	}
	segs := strings.Split(expr, ",")
	preds := make([]axPredicate, 0, len(segs))
	for _, seg := range segs {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		switch {
		case strings.HasPrefix(seg, "role="):
			preds = append(preds, axPredicate{key: "role", val: seg[len("role="):]})
		case strings.HasPrefix(seg, "name~="):
			preds = append(preds, axPredicate{key: "name", sub: true, val: seg[len("name~="):]})
		case strings.HasPrefix(seg, "name="):
			preds = append(preds, axPredicate{key: "name", val: seg[len("name="):]})
		default:
			// 未知键报错而非忽略：静默放宽匹配会让 loop 枚举到意外元素，
			// 破坏"能探索成功 ≠ 能确定性复现"的验证意义。
			return nil, fmt.Errorf("interpreter: 节点 %q 的 loop over 表达式段 %q 不受支持（仅 role=/name=/name~=）", nodeID, seg)
		}
	}
	if len(preds) == 0 {
		return nil, fmt.Errorf("interpreter: 节点 %q 的 loop over 表达式无有效匹配条件", nodeID)
	}
	return preds, nil
}

// axMatch 判定单个 AX 节点是否满足全部匹配条件。
func axMatch(n *browsernode.AxNode, preds []axPredicate) bool {
	for _, p := range preds {
		got := n.GetRole()
		if p.key == "name" {
			got = n.GetName()
		}
		if p.sub {
			if !strings.Contains(got, p.val) {
				return false
			}
		} else if got != p.val {
			return false
		}
	}
	return true
}

// execBranch 求值 cond 并返回选中的分支入口（then/else）。
func (e *engine) execBranch(_ context.Context, id string, n skillpkg.Node) (string, error) {
	if n.Cond == "" {
		return "", fmt.Errorf("interpreter: 节点 %q 的 branch 缺少 cond", id)
	}
	cond, err := e.bindString(id, n.Cond)
	if err != nil {
		return "", err
	}
	// 绑定后本地确定性求值，不经驱动：页面状态判定属 wait/assert 节点的
	// 职责，branch 只对绑定变量求值，保证同输入同路径可复现（不引入
	// 时间/随机，design Risks）。
	next := n.Else
	if evalCond(cond) {
		next = n.Then
	}
	if next == "" {
		next = n.Next
	}
	if next == "" {
		next = skillpkg.NextDone
	}
	return next, nil
}

// evalCond 对绑定后的条件串做确定性求值：== / != 比较，否则真值判定。
func evalCond(s string) bool {
	if l, r, ok := strings.Cut(s, " == "); ok {
		return strings.TrimSpace(l) == strings.TrimSpace(r)
	}
	if l, r, ok := strings.Cut(s, " != "); ok {
		return strings.TrimSpace(l) != strings.TrimSpace(r)
	}
	switch s {
	case "", "false", "0":
		return false
	}
	return true
}

// vaultRefWhole 匹配整串恰为单个 %vault:...% 占位的请求体。
var vaultRefWhole = regexp.MustCompile(`^%vault:[^%\s]+%$`)

// execHTTP 执行 http 节点：绑定 request 后经契约 Fetch（会话所属浏览器
// 发出，保持 JA4/H2 一致），响应写入步输出（status/body）。
func (e *engine) execHTTP(ctx context.Context, id string, n skillpkg.Node) error {
	if n.Request == nil {
		return fmt.Errorf("interpreter: 节点 %q 的 http 缺少 request", id)
	}
	url, err := e.bindString(id, n.Request.URL)
	if err != nil {
		return err
	}
	if url == "" {
		return fmt.Errorf("interpreter: 节点 %q 的 http request 缺少 url", id)
	}
	method := n.Request.Method
	if method == "" {
		method = "GET"
	}
	var headers map[string]string
	if len(n.Request.Headers) > 0 {
		headers = make(map[string]string, len(n.Request.Headers))
		for k, v := range n.Request.Headers {
			bv, err := e.bindString(id, v)
			if err != nil {
				return err
			}
			headers[k] = bv
		}
	}

	req := &browsernode.FetchRequest{Session: e.session, Url: url, Method: method, Headers: headers}
	if body := n.Request.Body; body != "" {
		if vaultRefWhole.MatchString(body) {
			// 机密体走契约 oneof 的 secret_ref 分支，明文不过传输边界（I-5）。
			req.BodySource = &browsernode.FetchRequest_BodySecretRef{BodySecretRef: body}
		} else {
			bound, err := e.bindString(id, body)
			if err != nil {
				return err
			}
			if strings.Contains(bound, "%vault:") {
				// 混合体拒绝：Body bytes 分支不做驱动侧解引用，放行会把
				// 占位当明文发出（请求失效）或诱使上游先行拼接明文（破 I-5）。
				return fmt.Errorf("interpreter: 节点 %q 的 http body 混合了 %%vault: 占位与普通文本，机密体必须整串为单个占位", id)
			}
			req.BodySource = &browsernode.FetchRequest_Body{Body: []byte(bound)}
		}
	}

	// 经契约 Fetch 由会话所属浏览器发出请求（JA4/H2 与会话指纹一致）：
	// 解释器不建独立 HTTP client，否则旁路 TLS 层会泄漏指纹（蓝图 03）。
	resp, err := e.client.Fetch(ctx, req)
	if err != nil {
		return fmt.Errorf("interpreter: 节点 %q 的 http 请求失败: %w", id, err)
	}
	e.rc.SetStepOutput(id, "status", int64(resp.GetStatus()))
	e.rc.SetStepOutput(id, "body", e.rc.Redact(string(resp.GetBody())))
	return nil
}
