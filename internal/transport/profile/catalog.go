// Package profile 是浏览器运行时的 Identity Profile 库（profile 切片）。
//
// 职责（design.md「Boundaries and Ownership」profile 节）：登记/选取/轮换身份画像，
// 并为"一身份一进程"分配互不串味的持久化状态目录（I-3）。它只依赖叶子基础包
// internal/transport/core 定义的契约类型，不依赖 lifecycle/pool 两切片，可独立编译。
//
// 边界：本切片只保证"选哪个身份、地理是否与出口一致"这一选取逻辑正确；地理冲突的
// 最终拒启由生命周期 Warming 自检门以 GeoMismatch 完成（本切片不实现该门）。机密从不
// 经本切片处理——凭据只属 Vault，以 %vault:...% 占位引用（I-5）。
package profile

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"

	"github.com/WW-AI-Lab/Agent-RPA/internal/transport/core"
)

// profileDef 是内置画像目录中的一条：把"某 OS/浏览器家族的指纹模板"与其确定性地理
// 绑定。完整的指纹派生 DAG 属 fingerprint-coherence，本切片只需稳定的 (OS, Geo) 归属
// 即可支撑「宿主 OS 匹配」与「地理一致约束」两条选取规则，故不在此建模指纹细节。
type profileDef struct {
	name        string   // 画像名，进入 IdentitySpec.Profile（如 mac-m4-chrome-stable）
	goos        string   // 该画像所模拟宿主的 GOOS
	goarch      string   // 该画像所模拟宿主的 GOARCH
	geo         core.Geo // 画像的确定性地理（时区/语言/国家）
	hostDefault bool     // 是否为其 (goos,goarch) 上的宿主默认画像
}

// builtinCatalog 是内置画像目录，即身份的"登记表"。顺序固定 —— 选取只依赖该固定
// 顺序做确定性遍历，保证相同输入得到字节级一致的画像（守画像稳定性）。目录刻意包含：
//   - 多张 Mac 家族画像且 Geo 不同：使 darwin 宿主既能满足 OS 匹配，又能在带代理出口时
//     选到地理一致的 Mac 画像（本地一致 + 地理一致可同时成立）；
//   - 至少一张非 Mac 画像：用于 OS 匹配的对比（darwin 宿主绝不选 windows/linux 画像）。
var builtinCatalog = []profileDef{
	{
		name: "mac-m4-chrome-stable", goos: "darwin", goarch: "arm64",
		geo:         core.Geo{Timezone: "America/Los_Angeles", Language: "en-US", Country: "US"},
		hostDefault: true,
	},
	{
		name: "mac-m3-chrome-stable", goos: "darwin", goarch: "arm64",
		geo: core.Geo{Timezone: "Europe/London", Language: "en-GB", Country: "GB"},
	},
	{
		name: "win11-x64-chrome-stable", goos: "windows", goarch: "amd64",
		geo:         core.Geo{Timezone: "Europe/Berlin", Language: "de-DE", Country: "DE"},
		hostDefault: true,
	},
	{
		name: "linux-x64-chrome-stable", goos: "linux", goarch: "amd64",
		geo:         core.Geo{Timezone: "Europe/Amsterdam", Language: "nl-NL", Country: "NL"},
		hostDefault: true,
	},
}

// pickGeoConsistent 在目录中选一张地理与出口 exit 一致的画像（守 I-3）：优先返回同时
// 满足"宿主 OS 匹配"者（本地形状最一致），否则退而取任一地理一致画像。无任何地理一致
// 画像时返回 (_, false)，交调用方回退宿主默认画像并由自检门拒启。
func (s *Store) pickGeoConsistent(exit core.Geo) (profileDef, bool) {
	var fallback profileDef
	haveFallback := false
	for _, def := range s.catalog {
		if !def.geo.Consistent(exit) {
			continue
		}
		if def.goos == s.goos && def.goarch == s.goarch {
			return def, true
		}
		if !haveFallback {
			fallback, haveFallback = def, true
		}
	}
	return fallback, haveFallback
}

// hostDefaultProfile 返回宿主 (goos,goarch) 的默认画像（本地优先，形状最一致）。
// 宿主无匹配画像时回退到目录中首个 hostDefault，最终兜底目录首项，始终确定性。
func (s *Store) hostDefaultProfile() profileDef {
	for _, def := range s.catalog {
		if def.hostDefault && def.goos == s.goos && def.goarch == s.goarch {
			return def
		}
	}
	for _, def := range s.catalog {
		if def.hostDefault {
			return def
		}
	}
	return s.catalog[0]
}

// stateDirFor 为 (profile, seed) 派生该身份专属、确定性、跨会话稳定的状态目录路径。
// 用 sha256(profile\x00seed) 的十六进制前缀作目录名：同一身份恒得同一路径（跨会话
// 连续、身份"有历史"），不同身份必得不同路径（隔离、不串味）。派生输入仅为身份标签
// (profile/seed)，绝不含任何机密，故路径天然无明文机密（守 I-5）。
//
// 本函数只"分配"路径不"创建"目录：保持 profile 切片无文件副作用（可测、无竞态），
// 目录的实际创建与写入由生命周期在会话持久化（SaveState）时完成。
func (s *Store) stateDirFor(spec core.IdentitySpec) string {
	sum := sha256.Sum256([]byte(spec.Profile + "\x00" + spec.Seed))
	name := spec.Profile + "-" + hex.EncodeToString(sum[:8])
	return filepath.Join(s.stateBase, name)
}
