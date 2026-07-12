package fingerprint

import "testing"

// Test_subSeed_Deterministic 守护 1.2：同 (namespace, seed) 恒得同 sub-seed
// （确定性、无随机/无时间源）。
func Test_subSeed_Deterministic(t *testing.T) {
	a := subSeed(namespaceFingerprint, "identity-A")
	b := subSeed(namespaceFingerprint, "identity-A")
	if a != b {
		t.Fatalf("同 (namespace, seed) 两次派生 sub-seed 不一致：%x != %x", a, b)
	}
}

// Test_subSeed_DifferentSeed 守护 1.2：不同 seed 得不同 sub-seed（分离声誉的熵源基础）。
func Test_subSeed_DifferentSeed(t *testing.T) {
	a := subSeed(namespaceFingerprint, "identity-A")
	b := subSeed(namespaceFingerprint, "identity-B")
	if a == b {
		t.Fatalf("不同 seed 派生出相同 sub-seed：%x", a)
	}
}

// Test_subSeed_NamespaceIsolation 守护 1.2 / design D9：指纹与行为命名空间隔离——
// 同一 seed 在 "fingerprint" 与 "behavior" 命名空间下派生的 sub-seed 不同，
// 故行为面命名空间的引入不会移动指纹面 sub-seed（字节级稳定不被破坏）。
func Test_subSeed_NamespaceIsolation(t *testing.T) {
	seed := "identity-A"
	fp := subSeed(namespaceFingerprint, seed)
	bh := subSeed(namespaceBehavior, seed)
	if fp == bh {
		t.Fatalf("指纹与行为命名空间对同一 seed 派生出相同 sub-seed，隔离失效：%x", fp)
	}
}

// Test_subSeed_NoDelimiterCollision 守护 1.2：0x00 分隔避免 (ns,seed) 拼接碰撞，
// 如 ("fingerprint","x") 与 ("fingerprintx","") 不得相等。
func Test_subSeed_NoDelimiterCollision(t *testing.T) {
	a := subSeed("fingerprint", "x")
	b := subSeed("fingerprintx", "")
	if a == b {
		t.Fatalf("命名空间/seed 拼接发生碰撞：%x", a)
	}
}

// Test_stream_Deterministic 守护熵流确定性：同 (root, label) 产同一序列，
// 不同 label 产不同序列（各指纹面互不干扰的基础）。
func Test_stream_Deterministic(t *testing.T) {
	root := subSeed(namespaceFingerprint, "identity-A")
	s1 := newStream(root, "webgl")
	s2 := newStream(root, "webgl")
	for i := 0; i < 64; i++ {
		if s1.next() != s2.next() {
			t.Fatalf("同 (root, label) 熵流第 %d 字节不一致", i)
		}
	}

	sa := newStream(root, "webgl")
	sb := newStream(root, "screen")
	diff := false
	for i := 0; i < 64; i++ {
		if sa.next() != sb.next() {
			diff = true
			break
		}
	}
	if !diff {
		t.Fatal("不同 label 的熵流前 64 字节完全相同，面间未隔离")
	}
}
