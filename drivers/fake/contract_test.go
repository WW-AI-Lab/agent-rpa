package fake_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/api/proto/contracttest"
	"github.com/WW-AI-Lab/Agent-RPA/drivers/fake"
)

// marshalProto 把消息做 protobuf 线路序列化（gRPC 跨边界传的正是这些字节），
// 供 I-5 断言在字节流中搜明文哨兵。
func marshalProto(m proto.Message) ([]byte, error) { return proto.Marshal(m) }

// TestFakeSatisfiesContract 是 I-1（驱动可替换）的可复跑接入点：
// 把 fake 的 NewHarness 喂给实现无关的契约套件。未来接入真实驱动时，
// 只需在其包内写等价的一行——换 harness 即换被测驱动，套件无需改动。
func TestFakeSatisfiesContract(t *testing.T) {
	contracttest.RunContractSuite(t, fake.NewHarness)
}

// TestFakeTierDriversSatisfyContract 证明 stealth-ladder 四档（T0/T1/T2/T3）fake 驱动
// 各自满足同一套 browsernode 契约测试、无需为某档放宽契约结构（按 Caps 裁剪）——
// 隐身阶梯 T0-T3 完备且经统一契约热切换（守 I-1，stealth-ladder-tiers 2.4-2.6 / 7.2）。
func TestFakeTierDriversSatisfyContract(t *testing.T) {
	tiers := map[string]browsernode.Tier{
		"T0": browsernode.Tier_TIER_T0,
		"T1": browsernode.Tier_TIER_T1,
		"T2": browsernode.Tier_TIER_T2,
		"T3": browsernode.Tier_TIER_T3,
	}
	for name, tier := range tiers {
		t.Run(name, func(t *testing.T) {
			contracttest.RunContractSuite(t, fake.HarnessForTier(tier))
		})
	}
}

// TestFakeT0DeclaresNoJS 断言 T0 档 fake 经 Capabilities 声明不支持 JS 执行
// （T0 无浏览器进程，stealth-ladder「T0 无浏览器 TLS-HTTP 档」/「各档能力声明」）。
func TestFakeT0DeclaresNoJS(t *testing.T) {
	client := fake.HarnessForTier(browsernode.Tier_TIER_T0)(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := client.Capabilities(ctx, &browsernode.CapabilitiesRequest{})
	if err != nil {
		t.Fatalf("Capabilities: %v", err)
	}
	if resp.GetCaps().GetJsExecution() {
		t.Fatal("T0 fake 必须声明 js_execution=false")
	}
}

// TestFakeT1T2T3DeclareJS 断言 T1/T2/T3 fake 经 Capabilities 声明支持 JS 执行
// （真实浏览器档，stealth-ladder「T1 Patchright 均衡档」「T2/T3 声明第③层能力」）。
func TestFakeT1T2T3DeclareJS(t *testing.T) {
	for name, tier := range map[string]browsernode.Tier{
		"T1": browsernode.Tier_TIER_T1,
		"T2": browsernode.Tier_TIER_T2,
		"T3": browsernode.Tier_TIER_T3,
	} {
		t.Run(name, func(t *testing.T) {
			client := fake.HarnessForTier(tier)(t)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			resp, err := client.Capabilities(ctx, &browsernode.CapabilitiesRequest{})
			if err != nil {
				t.Fatalf("Capabilities: %v", err)
			}
			if !resp.GetCaps().GetJsExecution() {
				t.Fatalf("%s fake 必须声明 js_execution=true", name)
			}
			// T2/T3 声明第③层能力包含 "Fetch 走浏览器自身"（stealth-ladder
			// 「T2/T3 声明第③层能力」）：Caps.Fetch 必须为 true。
			if (tier == browsernode.Tier_TIER_T2 || tier == browsernode.Tier_TIER_T3) && !resp.GetCaps().GetFetch() {
				t.Fatalf("%s fake 必须声明 fetch=true（Fetch 走浏览器自身）", name)
			}
		})
	}
}

// TestFakeT3ProxyCredentialPlaceholder 验证 T3 档代理凭据只经 %vault:...% 占位
// 引用、绝不入 request 明文（stealth-ladder「T3 代理凭据只经 %vault 占位」，守 I-5）。
func TestFakeT3ProxyCredentialPlaceholder(t *testing.T) {
	const plaintext = "S3cr3t-Pr0xy-Cr3d-DO-NOT-LEAK"
	const secretRef = "%vault:proxy/residential-us%"

	req := &browsernode.LaunchSessionRequest{
		Identity: &browsernode.IdentitySpec{Profile: "mac-m4-chrome-stable", Seed: "identity-A"},
		Tier:     browsernode.Tier_TIER_T3,
		Proxy: &browsernode.ProxySpec{
			Url:                 "https://residential.example:8080",
			CredentialSecretRef: secretRef,
		},
	}
	reqBytes, err := marshalProto(req)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if bytes.Contains(reqBytes, []byte(plaintext)) {
		t.Error("T3 LaunchSessionRequest 序列化后不得含代理凭据明文（I-5）")
	}
	if !bytes.Contains(reqBytes, []byte(secretRef)) {
		t.Errorf("T3 代理凭据应以 %q 占位携带", secretRef)
	}

	// 经 fake 启动 T3 会话，response 侧不回流凭据。
	client := fake.HarnessForTier(browsernode.Tier_TIER_T3)(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp, err := client.LaunchSession(ctx, req)
	if err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}
	respBytes, err := marshalProto(resp)
	if err != nil {
		t.Fatalf("marshal resp: %v", err)
	}
	if bytes.Contains(respBytes, []byte(plaintext)) || bytes.Contains(respBytes, []byte(secretRef)) {
		t.Error("T3 LaunchSessionResponse 不得回流代理凭据明文/占位（I-5）")
	}
}

// TestFakeT3GeoMismatchRejects 验证 T3 出口地理与画像地理冲突时经 SelfCheck 反映
// geo_consistent=false（交 Warming 自检门以 GeoMismatch 拒启，守 I-3；复用既有
// 判定不新增拒启原因）。fake 依据携带的 FingerprintSpec.geo.mismatch 构造报告。
func TestFakeT3GeoMismatchRejects(t *testing.T) {
	client := fake.HarnessForTier(browsernode.Tier_TIER_T3)(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	resp, err := client.LaunchSession(ctx, &browsernode.LaunchSessionRequest{
		Identity: &browsernode.IdentitySpec{Profile: "mac-m4-chrome-stable", Seed: "identity-A"},
		Tier:     browsernode.Tier_TIER_T3,
		Fingerprint: &browsernode.FingerprintSpec{
			OsFamily:  "macos",
			UserAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/125.0.0.0 Safari/537.36",
			Webgl:     &browsernode.WebglParams{UnmaskedRenderer: "Apple M4"},
			Geo:       &browsernode.GeoProfile{Mismatch: true},
		},
	})
	if err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}
	check, err := client.SelfCheck(ctx, &browsernode.SelfCheckRequest{Session: resp.GetSession()})
	if err != nil {
		t.Fatalf("SelfCheck: %v", err)
	}
	if check.GetReport().GetGeoConsistent() {
		t.Fatal("T3 地理冲突应反映 geo_consistent=false（交自检门 GeoMismatch 拒启）")
	}
}
