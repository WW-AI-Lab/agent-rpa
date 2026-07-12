package sensing

import (
	"sync"
	"time"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

// cacheEntry 是一条快照缓存：只有对齐校验通过的快照才会被写入（编排器
// 保证），因此命中即可直接消费，无需二次校验。
type cacheEntry struct {
	snapshot *browsernode.MultimodalSnapshot
	// channels 是采集该快照时的有效通道集合（Caps 协商后实际请求的通道）。
	// 命中条件要求它 ⊇ 本次所需通道：缓存键只含 URL 模式 + 容器 hash +
	// 会话，不含通道维度——若不加此条件，先发生的轻通道采集会让后续
	// 需要截图/OCR 的重通道请求"命中"一份没有截图的快照，静默掩盖
	// 重通道需求；超集方向则安全（多出的通道只是附加信息）。
	channels map[browsernode.SnapshotChannel]bool
	// ocrRegions 是采集时的 OCR 局部化区域。OCR 通道的超集判断必须细到
	// 区域：同为"含 OCR"的两次请求若区域不同，缓存快照里的 OCR 文本
	// 覆盖的是旧区域，直接命中会返回错误区域的文本——这是通道超集条件
	// 在 OCR 上的自然延伸。
	ocrRegions []*browsernode.BoundingBox
	// missing 是采集时刻的降级标注（观测取向，如实记录当时事实）。
	// 命中路径返回的 MissingChannels 由编排器按本次请求重新计算，不用
	// 此字段——缓存条目可能由未请求 OCR 的调用写入，其标注不能代表
	// 本次请求的降级情况。
	missing   []browsernode.SnapshotChannel
	expiresAt time.Time
}

// snapshotCache 是进程内快照缓存（spec「快照缓存与失效」：不新增持久化，
// 进程结束即释放）。
//
// 键语义（蓝图 02 §7 + 会话隔离）：CacheKey = URLPattern + ContainerAXHash
// + SessionID。"容器内变化失效"不靠主动侦测，而是由键的结构保证——调用方
// 感知到关键容器 AX 子树变化后传入新的 ContainerAXHash，新 hash = 新键 =
// 必然 miss = 重新采集；容器之外的页面变化不影响 hash，键不变则命中。
// SessionID 维度防止多 Run 共享进程时跨会话返回陈旧快照（design 风险 5）。
type snapshotCache struct {
	mu      sync.RWMutex
	entries map[CacheKey]cacheEntry
}

func newSnapshotCache() *snapshotCache {
	return &snapshotCache{entries: make(map[CacheKey]cacheEntry)}
}

// get 返回未过期、且通道集合覆盖本次所需通道（含 OCR 区域一致）的条目。
// needed 为本次请求经 Caps 协商后的有效通道；neededOCRRegions 仅在 needed
// 含 OCR 通道时参与判断。
func (c *snapshotCache) get(key CacheKey, needed []browsernode.SnapshotChannel, neededOCRRegions []*browsernode.BoundingBox, now time.Time) (cacheEntry, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	entry, ok := c.entries[key]
	if !ok || !now.Before(entry.expiresAt) {
		// 过期条目不主动删除：进程内小容量缓存，条目会被后续同键 put
		// 覆盖，惰性淘汰足够，避免 get 路径升级写锁。
		return cacheEntry{}, false
	}
	for _, ch := range needed {
		if !entry.channels[ch] {
			return cacheEntry{}, false
		}
	}
	if channelListContains(needed, browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_OCR) &&
		!sameOCRRegions(entry.ocrRegions, neededOCRRegions) {
		return cacheEntry{}, false
	}
	return entry, true
}

func (c *snapshotCache) put(key CacheKey, entry cacheEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[key] = entry
}

// sameOCRRegions 按顺序逐盒比较坐标值。区域列表来自调用方的确定性输入
// （目标元素/canvas 包围盒），同一目标的两次请求应产生相同列表，无需
// 做集合化或浮点容差比较。
func sameOCRRegions(a, b []*browsernode.BoundingBox) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].GetX() != b[i].GetX() || a[i].GetY() != b[i].GetY() ||
			a[i].GetWidth() != b[i].GetWidth() || a[i].GetHeight() != b[i].GetHeight() {
			return false
		}
	}
	return true
}
