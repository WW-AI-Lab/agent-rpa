package pool

import (
	"context"
	"sync"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// domainGuard 是单个目标域的护栏：并发用信号量（channel）实现、可随 ctx 取消地
// 阻塞排队；速率用"最小创建间隔"实现、超速快速拒绝。二者上限在创建时固定，
// 计数集中于此单点，保证创建/暖复用/回收三路径下加减配对、恢复路径不介入
// （session-pool spec「按域并发与速率护栏」）。
//
// 用信号量而非计数+条件变量：channel 天然支持 select ctx.Done() 取消，避免自旋
// 与"唤醒后仍无空位"的重试竞态；容量即并发上限，占用即活动会话数。
type domainGuard struct {
	// sem 容量 = 并发上限；nil 表示不限并发（配置并发 <=0）。
	sem chan struct{}

	// minInterval = 1/RatePerSec；0 表示不限速（配置速率 <=0）。
	minInterval time.Duration
	rmu         sync.Mutex
	lastAllowed time.Time
	hasLast     bool
}

// newDomainGuard 按域护栏配置构建：并发 >0 才建信号量，速率 >0 才设最小间隔。
func newDomainGuard(dg core.DomainGuardrail) *domainGuard {
	g := &domainGuard{}
	if dg.Concurrency > 0 {
		g.sem = make(chan struct{}, dg.Concurrency)
	}
	if dg.RatePerSec > 0 {
		g.minInterval = time.Duration(float64(time.Second) / dg.RatePerSec)
	}
	return g
}

// allowRate 报告本次创建是否被速率放行：距上次放行不足最小间隔即 ErrRateLimited。
// now 由注入时钟提供，测试据此确定性地制造超速。
func (g *domainGuard) allowRate(now time.Time) error {
	if g.minInterval <= 0 {
		return nil
	}
	g.rmu.Lock()
	defer g.rmu.Unlock()
	if g.hasLast && now.Sub(g.lastAllowed) < g.minInterval {
		return ErrRateLimited
	}
	g.lastAllowed = now
	g.hasLast = true
	return nil
}

// acquireSlot 占用一个并发配额；满则阻塞直到有空位或 ctx 取消。不限并发即刻返回。
func (g *domainGuard) acquireSlot(ctx context.Context) error {
	if g.sem == nil {
		return nil
	}
	select {
	case g.sem <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// releaseSlot 归还一个并发配额。用非阻塞 select 防御"意外多归还"导致的死锁：
// 配额不足时静默丢弃而非阻塞（正常路径下 Acquire/Release 严格配对，不会触发）。
func (g *domainGuard) releaseSlot() {
	if g.sem == nil {
		return
	}
	select {
	case <-g.sem:
	default:
	}
}
