// workqueue.go 实现 Work Queue 批量基础设施（tasks 2.4，spec「Work Queue
// 批量基础设施」，蓝图 05 §3）：业务键幂等去重、失败指数退避重入队、连续
// 失败健康信号、身份分片并行消费（每身份内串行）。消费一律经 Run Manager
// 创建 Run 并过准入门。参数模板生成与 CSV/XLSX 导入本体不在本包（M4
// batch-parameter-template 边界，design Risks）。
package orchestrator

import (
	"context"
	"sync"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/runmodel"
)

// WorkItem 是一个工作项：{skill_ref, inputs, priority} + 可选业务键。
// Identity 决定分片归属——同身份的项串行执行以贴近真人节奏（I-3）。
type WorkItem struct {
	SkillRef string
	Inputs   map[string]any
	// Priority 数值越大越先被消费；同优先级按入队顺序。
	Priority int
	// BusinessKey 非空时按键幂等去重：同键只执行一次（防写动作重复副作用，
	// design D5 幂等边界）。
	BusinessKey string
	Identity    runmodel.Identity
	Tier        string
	Domain      string
	HighRisk    bool
}

// SkillHealthSignal 是技能健康下降信号（供 trust_score / 重探索消费）。
type SkillHealthSignal struct {
	SkillRef            string
	ConsecutiveFailures int
	LastReason          string
}

// SkillHealthFunc 是健康信号出口回调。
type SkillHealthFunc func(sig SkillHealthSignal)

// QueueConfig 是队列护栏参数；零值取保守默认。
type QueueConfig struct {
	// MaxRetries 是单项失败后的最大重试次数（不含首次执行），默认 3。
	MaxRetries int
	// BaseBackoff 是首次重试延迟，之后按 2^n 指数增长，默认 1s。
	BaseBackoff time.Duration
	// FailureThreshold 是同一技能连续失败产生健康信号的阈值，默认 3。
	FailureThreshold int
}

func (c QueueConfig) withDefaults() QueueConfig {
	if c.MaxRetries <= 0 {
		c.MaxRetries = 3
	}
	if c.BaseBackoff <= 0 {
		c.BaseBackoff = time.Second
	}
	if c.FailureThreshold <= 0 {
		c.FailureThreshold = 3
	}
	return c
}

// queuedItem 是入队后的工作项：重试计数与退避后的最早可执行时刻。
type queuedItem struct {
	item      WorkItem
	attempts  int
	notBefore time.Time
	seq       int
}

// WorkQueue 是身份分片工作队列。
type WorkQueue struct {
	mgr    *RunManager
	cfg    QueueConfig
	health SkillHealthFunc
	now    func() time.Time
	sleep  func(ctx context.Context, d time.Duration) error

	mu      sync.Mutex
	shards  map[runmodel.Identity][]*queuedItem
	keys    map[string]bool // 已见业务键（入队即登记：同键只执行一次）
	streaks map[string]int  // skill_ref → 连续失败计数
	seq     int
	// pendingSignals 在未注册回调时兜底积累信号：健康信号 MUST NOT 静默
	// 丢弃，装配缺回调时仍可查询取走。
	pendingSignals []SkillHealthSignal
}

// QueueOption 配置 WorkQueue 的可注入项。
type QueueOption func(*WorkQueue)

// WithQueueClock 注入时钟与休眠（退避行为的确定性测试用）。
func WithQueueClock(now func() time.Time, sleep func(ctx context.Context, d time.Duration) error) QueueOption {
	return func(q *WorkQueue) {
		q.now = now
		q.sleep = sleep
	}
}

// WithSkillHealth 注册技能健康信号出口。
func WithSkillHealth(fn SkillHealthFunc) QueueOption {
	return func(q *WorkQueue) { q.health = fn }
}

// NewWorkQueue 构造工作队列；消费经 mgr 创建 Run 并过准入门。
func NewWorkQueue(mgr *RunManager, cfg QueueConfig, opts ...QueueOption) *WorkQueue {
	q := &WorkQueue{
		mgr:     mgr,
		cfg:     cfg.withDefaults(),
		now:     time.Now,
		shards:  make(map[runmodel.Identity][]*queuedItem),
		keys:    make(map[string]bool),
		streaks: make(map[string]int),
		sleep: func(ctx context.Context, d time.Duration) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(d):
				return nil
			}
		},
	}
	for _, o := range opts {
		o(q)
	}
	return q
}

// Enqueue 入队一个工作项；携带已见业务键的项被去重丢弃并返回 false。
func (q *WorkQueue) Enqueue(item WorkItem) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if item.BusinessKey != "" {
		if q.keys[item.BusinessKey] {
			return false
		}
		q.keys[item.BusinessKey] = true
	}
	q.seq++
	q.shards[item.Identity] = append(q.shards[item.Identity], &queuedItem{
		item: item,
		seq:  q.seq,
	})
	return true
}

// Len 返回当前待消费项数（含退避等待中的项）。
func (q *WorkQueue) Len() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := 0
	for _, s := range q.shards {
		n += len(s)
	}
	return n
}

// HealthSignals 取走兜底积累的健康信号（注册了回调时恒为空）。
func (q *WorkQueue) HealthSignals() []SkillHealthSignal {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := q.pendingSignals
	q.pendingSignals = nil
	return out
}

// Drain 消费队列直至清空（含退避重试）：每个身份分片一个串行 worker、多分片
// 并行（spec「身份分片并行消费」）。外层循环兜住消费期间新入队的分片。
func (q *WorkQueue) Drain(ctx context.Context) error {
	for {
		q.mu.Lock()
		var identities []runmodel.Identity
		for id, items := range q.shards {
			if len(items) > 0 {
				identities = append(identities, id)
			}
		}
		q.mu.Unlock()
		if len(identities) == 0 {
			return ctx.Err()
		}

		var wg sync.WaitGroup
		for _, id := range identities {
			wg.Add(1)
			go func(identity runmodel.Identity) {
				defer wg.Done()
				q.drainShard(ctx, identity)
			}(id)
		}
		wg.Wait()
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
}

// drainShard 串行消费一个身份分片直至清空。退避等待中的项经注入的 sleep
// 等到最早可执行时刻——分片内串行由单 worker 结构性保证。
func (q *WorkQueue) drainShard(ctx context.Context, identity runmodel.Identity) {
	for {
		qi, wait := q.popReady(identity)
		if qi == nil && wait <= 0 {
			return // 分片已空
		}
		if qi == nil {
			if err := q.sleep(ctx, wait); err != nil {
				return
			}
			continue
		}
		q.process(ctx, qi)
		if ctx.Err() != nil {
			return
		}
	}
}

// popReady 取出分片内已到可执行时刻、优先级最高（同级按入队序）的项。
// 无就绪项但分片非空时返回距最早可执行的等待时长。
func (q *WorkQueue) popReady(identity runmodel.Identity) (*queuedItem, time.Duration) {
	q.mu.Lock()
	defer q.mu.Unlock()
	items := q.shards[identity]
	if len(items) == 0 {
		return nil, 0
	}
	now := q.now()
	best := -1
	var earliest time.Time
	for i, qi := range items {
		if qi.notBefore.After(now) {
			if earliest.IsZero() || qi.notBefore.Before(earliest) {
				earliest = qi.notBefore
			}
			continue
		}
		if best == -1 || items[i].item.Priority > items[best].item.Priority ||
			(items[i].item.Priority == items[best].item.Priority && items[i].seq < items[best].seq) {
			best = i
		}
	}
	if best == -1 {
		return nil, earliest.Sub(now)
	}
	qi := items[best]
	q.shards[identity] = append(items[:best], items[best+1:]...)
	return qi, 0
}

// process 经 Run Manager 执行一个工作项并按结局路由：成功清连败计数；失败
// 记连败、未超限则指数退避重入队；暂停（NeedsHuman）交审批回环、不算失败
// 也不重试（重复提交会造成重复副作用）。
func (q *WorkQueue) process(ctx context.Context, qi *queuedItem) {
	qi.attempts++
	run, err := q.mgr.Submit(ctx, ExecRequest{
		Mode:     runmodel.ModeReplay,
		SkillRef: qi.item.SkillRef,
		Inputs:   qi.item.Inputs,
		Tier:     qi.item.Tier,
		Identity: qi.item.Identity,
		Domain:   qi.item.Domain,
		HighRisk: qi.item.HighRisk,
		Origin:   OriginQueue,
	})

	switch {
	case err != nil:
		q.onFailure(qi, "提交失败: "+err.Error())
	case run.Status == runmodel.StatusSucceeded:
		q.mu.Lock()
		q.streaks[qi.item.SkillRef] = 0
		q.mu.Unlock()
	case run.Status == runmodel.StatusNeedsHuman:
		// 审批点归 Approve/Reject 回环处置，队列侧视为已移交。
	default: // Failed / Rejected
		q.onFailure(qi, lastTransitionReason(run))
	}
}

// onFailure 记连败并决定重试：指数退避 BaseBackoff * 2^(attempts-1)，超过
// MaxRetries 即丢弃（该项终止，连败计数保留供健康信号）。
func (q *WorkQueue) onFailure(qi *queuedItem, reason string) {
	q.mu.Lock()
	q.streaks[qi.item.SkillRef]++
	streak := q.streaks[qi.item.SkillRef]
	var sig *SkillHealthSignal
	if streak >= q.cfg.FailureThreshold {
		sig = &SkillHealthSignal{
			SkillRef:            qi.item.SkillRef,
			ConsecutiveFailures: streak,
			LastReason:          reason,
		}
		if q.health == nil {
			q.pendingSignals = append(q.pendingSignals, *sig)
			sig = nil
		}
	}
	requeue := qi.attempts <= q.cfg.MaxRetries
	if requeue {
		backoff := q.cfg.BaseBackoff << (qi.attempts - 1)
		qi.notBefore = q.now().Add(backoff)
		q.shards[qi.item.Identity] = append(q.shards[qi.item.Identity], qi)
	}
	q.mu.Unlock()

	if sig != nil {
		q.health(*sig) // 回调在锁外：出口实现可能回查队列。
	}
}

// lastTransitionReason 取 Run 最后一次迁移原因作为失败摘要。
func lastTransitionReason(run *runmodel.Run) string {
	if n := len(run.Transitions); n > 0 {
		return run.Transitions[n-1].Reason
	}
	return string(run.Status)
}
