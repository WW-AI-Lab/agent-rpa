// stealth_memory.go 是升级记忆的生产存取适配器（tasks 4.1）：把 stealth.MemoryBackend
// 端口接到 skill-registry 既有 SITE_MEMORY{domain, best_tier, best_identity} 存取接口，
// 兑现 skill-registry 的显式让渡（"档位探测与更新策略由 stealth-ladder-tiers 实现"，
// design D8）。适配器只经 registry.Registry 既有 PutSiteMemory/GetSiteMemory——不新建表、
// 不改 SITE_MEMORY schema、不改 Registry 接口。
//
// internal/stealth 不 import registry（守其窄依赖边界、可测性）：本适配器落在装配层，
// 把 registry 的 SiteMemory 实体与哨兵错误翻译为 stealth 端口的 (found, err) 语义。
package transport

import (
	"context"
	"errors"

	"github.com/WW-AI-Lab/Agent-RPA/internal/registry"
	"github.com/WW-AI-Lab/Agent-RPA/internal/stealth"
)

// registrySiteMemory 用 registry.Registry 实现 stealth.MemoryBackend。
type registrySiteMemory struct {
	reg registry.Registry
}

var _ stealth.MemoryBackend = (*registrySiteMemory)(nil)

// NewSiteMemoryBackend 返回一个经 skill-registry SITE_MEMORY 存取的记忆 backend，
// 供装配 stealth 选档器时经 stealth.WithMemory(stealth.NewStore(backend)) 注入。
func NewSiteMemoryBackend(reg registry.Registry) stealth.MemoryBackend {
	return &registrySiteMemory{reg: reg}
}

// Put 按域 upsert 最优档位与成功身份标签（复用既有 PutSiteMemory upsert 语义）。
func (a *registrySiteMemory) Put(ctx context.Context, domain, bestTier, bestIdentity string) error {
	return a.reg.PutSiteMemory(ctx, registry.SiteMemory{
		Domain:       domain,
		BestTier:     bestTier,
		BestIdentity: bestIdentity,
	})
}

// Get 按域读取；registry 的 ErrSiteMemoryNotFound 翻译为 found=false（非错误），
// 与 stealth.MemoryBackend "无记录返回 found=false" 语义对齐。
func (a *registrySiteMemory) Get(ctx context.Context, domain string) (string, string, bool, error) {
	m, err := a.reg.GetSiteMemory(ctx, domain)
	if errors.Is(err, registry.ErrSiteMemoryNotFound) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	return m.BestTier, m.BestIdentity, true, nil
}
