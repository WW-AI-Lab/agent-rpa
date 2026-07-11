package skillpkg

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// parseVersionLenient 把 MAJOR.MINOR.PATCH 解析为三段整数。
// 输入合法性由结构校验保证；格式坏的段按 0 处理，不 panic（纯函数容错）。
func parseVersionLenient(v string) [3]int {
	var out [3]int
	parts := strings.Split(v, ".")
	for i := 0; i < 3 && i < len(parts); i++ {
		if n, err := strconv.Atoi(strings.TrimSpace(parts[i])); err == nil && n >= 0 {
			out[i] = n
		}
	}
	return out
}

// validSemver 严格判定 MAJOR.MINOR.PATCH：恰好三段、每段非空纯数字。
func validSemver(v string) bool {
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if p == "" {
			return false
		}
		for _, c := range p {
			if c < '0' || c > '9' {
				return false
			}
		}
	}
	return true
}

// CompareVersions 数值逐段比较两个 semver 字符串，返回 -1 / 0 / +1。
func CompareVersions(a, b string) int {
	va, vb := parseVersionLenient(a), parseVersionLenient(b)
	for i := 0; i < 3; i++ {
		if va[i] < vb[i] {
			return -1
		}
		if va[i] > vb[i] {
			return 1
		}
	}
	return 0
}

// ClassifyBump 判定 prevVersion → nextVersion 递增了哪一档。
// next 未严格大于 prev 时返回 (BumpNone, false)；否则返回递增的最高变化段。
func ClassifyBump(prevVersion, nextVersion string) (BumpKind, bool) {
	if CompareVersions(nextVersion, prevVersion) <= 0 {
		return BumpNone, false
	}
	p, n := parseVersionLenient(prevVersion), parseVersionLenient(nextVersion)
	switch {
	case n[0] > p[0]:
		return BumpMajor, true
	case n[1] > p[1]:
		return BumpMinor, true
	default:
		return BumpPatch, true
	}
}

// bumpRank 是档位序：none < patch < minor < major。
func bumpRank(b BumpKind) int {
	switch b {
	case BumpMajor:
		return 3
	case BumpMinor:
		return 2
	case BumpPatch:
		return 1
	default:
		return 0
	}
}

// requiredInputSignature 提取 io.inputs 中必填变量的 名称→类型 签名。
// 签名变化（新增必填、删除必填、可选改必填、必填类型变）即不兼容（设计 D4 → major）。
func requiredInputSignature(io IO) map[string]string {
	sig := make(map[string]string)
	for name, in := range io.Inputs {
		if in.Required {
			sig[name] = in.Type
		}
	}
	return sig
}

func stringMapEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}

// jsonEqual 深度比较两个值的 JSON 语义（Go map 序列化按 key 有序，比较确定）。
func jsonEqual(a, b any) bool {
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return bytes.Equal(ja, jb)
}

// RequiredBump 依据设计 D4 判定 prev → next 内容变化要求的最小递增档位：
//   - major：必填输入变化或 output_schema 结构变化（不兼容重构）
//   - minor：节点增删、args 等行为变化、或可选输入等其余 io 变化
//   - patch：仅定位器/断言/rank 变化（自愈回写形态）
//   - none：动作图与 io/output_schema 均无变化（manifest 描述性字段变化视为 none）
//
// prev 为 nil（首版）无约束，返回 BumpNone。
func RequiredBump(prev, next *SkillPackage, diff Diff) BumpKind {
	if prev == nil {
		return BumpNone
	}
	if !stringMapEqual(requiredInputSignature(prev.IO), requiredInputSignature(next.IO)) {
		return BumpMajor
	}
	if !jsonEqual(prev.IO.OutputSchema, next.IO.OutputSchema) {
		return BumpMajor
	}
	if len(diff.Added) > 0 || len(diff.Removed) > 0 {
		return BumpMinor
	}
	for _, m := range diff.Modified {
		if m.ArgsChanged {
			return BumpMinor
		}
	}
	// 必填签名与 output_schema 已排除，此处兜住其余 io 变化：
	// 新增/删除可选输入、可选输入类型或 default 变化、secrets 变化等。
	if !jsonEqual(prev.IO, next.IO) {
		return BumpMinor
	}
	if !diff.Empty() {
		return BumpPatch
	}
	return BumpNone
}

// hasHealEntryFor 判定 heal_history 中是否存在指向 version 的新条目：
// version 字段以 "-> <version>" 结尾（如 "1.0.0 -> 1.0.1"）。
func hasHealEntryFor(pkg *SkillPackage, version string) bool {
	for _, rec := range pkg.Provenance.HealHistory {
		v := strings.TrimSpace(rec.Version)
		if strings.HasSuffix(v, "-> "+version) || strings.HasSuffix(v, "->"+version) {
			return true
		}
	}
	return false
}

// CheckVersionIncrement 综合校验新版本合法性（供 registry 写路径调用）：
//   - prev 为 nil：next 版本是合法 semver 即通过（首版无递增约束）
//   - 版本必须严格递增
//   - 实际递增档位必须 ≥ RequiredBump
//   - patch 递增且 diff 非空时必须附带指向新版本的 heal_history 条目
func CheckVersionIncrement(prev, next *SkillPackage, diff Diff) error {
	nextVer := next.Manifest.Version
	if !validSemver(nextVer) {
		return fmt.Errorf("skillpkg: version %q is not a valid MAJOR.MINOR.PATCH semver", nextVer)
	}
	if prev == nil {
		return nil
	}
	prevVer := prev.Manifest.Version
	bump, ok := ClassifyBump(prevVer, nextVer)
	if !ok {
		return fmt.Errorf("skillpkg: version %q does not strictly increase over previous version %q", nextVer, prevVer)
	}
	required := RequiredBump(prev, next, diff)
	if bumpRank(bump) < bumpRank(required) {
		return fmt.Errorf("skillpkg: version bump %s (%q -> %q) is insufficient: content changes require at least a %s increment", bump, prevVer, nextVer, required)
	}
	if bump == BumpPatch && !diff.Empty() && !hasHealEntryFor(next, nextVer) {
		return fmt.Errorf("skillpkg: patch version %q with non-empty diff requires a new provenance.heal_history entry whose version ends with %q", nextVer, "-> "+nextVer)
	}
	return nil
}
