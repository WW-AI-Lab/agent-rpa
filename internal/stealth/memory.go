// memory.go 实现升级记忆策略（capability `site-memory`，4.1-4.4）：域→最优档位/身份
// 记忆的读写、升级更新、定期重探针判定与命中供 tier-selection。
//
// 复用 skill-registry 既有 SITE_MEMORY{domain, best_tier, best_identity}（design D8）：
// 本包只定义**策略**（更新/重探针/命中），存储经注入的 MemoryBackend 端口（其唯一
// 生产实现是 skill-registry 的适配器，在装配层提供）——本包不 import registry，守
// 窄依赖边界与可测性（内存 backend 离线单测）。MUST NOT 新建第二套记忆存储、MUST NOT
// 改 SITE_MEMORY schema 或 Registry 接口。
package stealth

import (
	"context"
	"sync"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// ReprobeInterval 是记忆重探针周期（design D10 包内保守常量，配置化留 M4 治理）。
// 记忆被视为快照而非永久事实（R1 军备竞赛）：新鲜度超过该周期即判过期、触发重探针复核。
const ReprobeInterval = 24 * time.Hour

// MemoryBackend 是升级记忆的持久化端口（site-memory ↔ skill-registry 的存取面）。
// 唯一生产实现是 skill-registry SITE_MEMORY 的适配器（装配层提供）；测试用内存实现。
// best_tier/best_identity 以字符串承载（对齐 SITE_MEMORY 列），MUST NOT 含机密明文（I-5）。
type MemoryBackend interface {
	// Put 按域 upsert 最优档位（规范字符串 "T0".."T3"）与成功身份标签。
	Put(ctx context.Context, domain, bestTier, bestIdentity string) error
	// Get 按域读取；无记录返回 found=false（非错误）。
	Get(ctx context.Context, domain string) (bestTier, bestIdentity string, found bool, err error)
}

// Store 是 MemoryStore 的实现（site-memory 策略本体）。它包裹 MemoryBackend 存储，
// 叠加确定性的重探针新鲜度判定：
//
// 因 SITE_MEMORY 无时间列且本 change MUST NOT 改 schema（D8），新鲜度以**进程内账本**
// （domain→上次写入时刻）+ 注入时钟 + ReprobeInterval 判定：进程内曾写入且已超周期→过期。
// 未在本进程账本中的域（如进程重启后首次命中持久记忆）视为新鲜——信任持久记忆直接
// 用档（tier-selection「命中记忆直接用档」），跨进程 TTL 持久化留 M4 数据面接管（D8/D10）。
type Store struct {
	backend MemoryBackend
	now     func() time.Time

	mu     sync.Mutex
	ledger map[string]time.Time // domain → 本进程上次写入/验证时刻（新鲜度账本）
}

var _ MemoryStore = (*Store)(nil)

// StoreOption 注入 Store 的可替换依赖（时钟），让重探针 TTL 可确定性单测。
type StoreOption func(*Store)

// WithClock 注入时钟；缺省 time.Now。重探针过期判定读它，测试据此制造"过期"而不 sleep。
func WithClock(now func() time.Time) StoreOption {
	return func(s *Store) {
		if now != nil {
			s.now = now
		}
	}
}

// NewStore 创建升级记忆策略层，包裹给定持久化 backend。
func NewStore(backend MemoryBackend, opts ...StoreOption) *Store {
	s := &Store{
		backend: backend,
		now:     time.Now,
		ledger:  make(map[string]time.Time),
	}
	for _, o := range opts {
		o(s)
	}
	return s
}

// Lookup 按域读取记忆（4.1/4.4：命中供 tier-selection 直接用档）。无记录返回
// (Record{}, false, nil)。best_tier 字符串经 ParseTier 还原为领域档位。
func (s *Store) Lookup(ctx context.Context, domain string) (Record, bool, error) {
	tierStr, identity, found, err := s.backend.Get(ctx, domain)
	if err != nil || !found {
		return Record{}, false, err
	}
	return Record{Domain: domain, Tier: ParseTier(tierStr), Identity: identity}, true, nil
}

// Remember 写入/上调该域的最优档位与成功身份（4.2 更新策略）：确定性 upsert，零 Token。
// 升档成功传更高档=上调 best_tier；重探针发现更低档够用传更低档=下调 best_tier（4.3）——
// 策略"上调/下调"由调用方按流程传入档位表达，本函数只做确定性持久化 + 账本打戳。
// best_identity 只写身份标签（profile/seed 指向），MUST NOT 写任何凭据明文（I-5）。
func (s *Store) Remember(ctx context.Context, domain string, tier core.Tier, identity string) error {
	if err := s.backend.Put(ctx, domain, TierName(tier), identity); err != nil {
		return err
	}
	s.mu.Lock()
	s.ledger[domain] = s.now()
	s.mu.Unlock()
	return nil
}

// Expired 报告该域记忆是否过期（4.3 定期重探针）：本进程曾写入且新鲜度超过
// ReprobeInterval 则过期（应重探针复核）；未在账本中的域视为新鲜（信任持久记忆）。
// 确定性、零 Token。
func (s *Store) Expired(ctx context.Context, domain string) bool {
	s.mu.Lock()
	last, seen := s.ledger[domain]
	s.mu.Unlock()
	if !seen {
		return false
	}
	return s.now().Sub(last) >= ReprobeInterval
}
