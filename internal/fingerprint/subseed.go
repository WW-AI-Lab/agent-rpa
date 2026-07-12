package fingerprint

import (
	"crypto/sha256"
	"encoding/binary"
)

// 指纹面与行为面从同一 seed 派生但落在互不重叠的 sub-seed 命名空间（design D9）。
// 本包定义并拥有指纹面命名空间；行为面命名空间归 behavior-synthesis。命名空间隔离
// 使两面各自可复现、互不串味，且引入行为面派生 MUST NOT 改变指纹面派生的任何字节
// （字节级稳定不被破坏，守 I-3）。
const (
	// namespaceFingerprint 是指纹面 sub-seed 命名空间（本 change 拥有）。
	namespaceFingerprint = "fingerprint"
	// namespaceBehavior 是行为面 sub-seed 命名空间（behavior-synthesis 拥有）；
	// 此处只作为"隔离约定单源"声明，本包绝不据它派生任何字段。
	namespaceBehavior = "behavior"
)

// BehaviorSubSeedStub 是行为面 sub-seed 命名空间的单源约定占位（design D9）：
// behavior-synthesis 落地时 SHALL 按此约定在 namespaceBehavior 下派生行为面 sub-seed。
// 本包以它锁定命名空间隔离守护——在行为面命名空间派生绝不影响指纹面派生结果（字节级
// 稳定不被破坏）。本包自身绝不据它派生任何指纹字段（指纹面只用 namespaceFingerprint）。
func BehaviorSubSeedStub(seed string) [32]byte {
	return subSeed(namespaceBehavior, seed)
}

// subSeed 是指纹面 sub-seed 派生 KDF（design D9）：sub_seed = SHA256(namespace || 0x00 || seed)。
// 确定性、无随机源、无时间源；同 (namespace, seed) 恒得同 sub-seed，不同任一入参得不同
// sub-seed。0x00 分隔避免 ("a","bc") 与 ("ab","c") 碰撞。
func subSeed(namespace, seed string) [32]byte {
	h := sha256.New()
	h.Write([]byte(namespace))
	h.Write([]byte{0x00})
	h.Write([]byte(seed))
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// stream 是以 sub-seed 为根的确定性伪熵流（SHA-256 计数器模式）：
// block_i = SHA256(root || label || be64(i))。它为各指纹面派生器提供统一、可复现、
// 命名空间内互不干扰的熵——同一 (root, label) 恒产同一序列，无随机/无时间源。
//
// 每个指纹面用独立 label 取流（如 "ua"/"webgl"/"canvas"），使新增/调整某一面的派生
// 不移动其它面的字节（家族面稳定，噪声面各自独立）。
type stream struct {
	root  [32]byte
	label string
	buf   []byte
	ctr   uint64
}

// newStream 为给定 sub-seed 根与面标签构造确定性熵流。
func newStream(root [32]byte, label string) *stream {
	return &stream{root: root, label: label}
}

// refill 追加一个 SHA-256 块到缓冲区。
func (s *stream) refill() {
	h := sha256.New()
	h.Write(s.root[:])
	h.Write([]byte(s.label))
	var c [8]byte
	binary.BigEndian.PutUint64(c[:], s.ctr)
	h.Write(c[:])
	s.ctr++
	s.buf = append(s.buf, h.Sum(nil)...)
}

// next 返回流中下一个字节（按需补充熵块）。
func (s *stream) next() byte {
	if len(s.buf) == 0 {
		s.refill()
	}
	b := s.buf[0]
	s.buf = s.buf[1:]
	return b
}

// uint64 从流中取 8 字节拼成一个 uint64（大端）。
func (s *stream) uint64() uint64 {
	var v uint64
	for i := 0; i < 8; i++ {
		v = v<<8 | uint64(s.next())
	}
	return v
}

// intn 返回 [0, n) 内的确定性整数（n<=0 时返回 0）。用取模——指纹面取值集小、
// 无需密码学均匀性，取模引入的偏差在人类可信取值集规模下不可观测。
func (s *stream) intn(n int) int {
	if n <= 0 {
		return 0
	}
	return int(s.uint64() % uint64(n))
}

// pickString 从候选集确定性选一个（空集返回空串）。
func (s *stream) pickString(options []string) string {
	if len(options) == 0 {
		return ""
	}
	return options[s.intn(len(options))]
}
