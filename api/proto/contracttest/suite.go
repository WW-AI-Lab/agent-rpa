package contracttest

import (
	"bytes"
	"context"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

// rpcTimeout 为单个子测试内所有 RPC 的总预算。真实 Chrome 场景会依次执行
// LaunchSession、Navigate、Snapshot/Extract 或多个拟人原语；30 秒会把正常的
// 冷启动与动作序列误判为挂死。90 秒仍为有限上界，同时覆盖较慢的本地机器。
const rpcTimeout = 90 * time.Second

const cleanupTimeout = 15 * time.Second

// RunContractSuite 对 newHarness 提供的 BrowserNode 实现运行全部契约子测试。
//
// 套件只依赖 harness 返回的 BrowserNodeClient（守 I-1：驱动可替换），因此对任何
// 实现——in-memory fake、driver-cdp、driver-pw、driver-http——都必须原样通过。
func RunContractSuite(t *testing.T, newHarness NewHarness) {
	t.Run("HumanPrimitives_BehaviorParamsOptional", func(t *testing.T) {
		testHumanPrimitives(t, newHarness)
	})
	t.Run("Capabilities_DeclaresUnsupported", func(t *testing.T) {
		testCapabilities(t, newHarness)
	})
	t.Run("Snapshot_MultimodalAligned", func(t *testing.T) {
		testSnapshotAlignment(t, newHarness)
	})
	t.Run("SecretRef_NoPlaintextOnBoundary", func(t *testing.T) {
		testSecretRefNoPlaintext(t, newHarness)
	})

	// multimodal-sensing 演进新增：通道选择 / OCR 局部化 / NetworkSignal 细化。
	// 实现见 suite_multimodal.go；此处只追加注册，不动既有用例。
	t.Run("Snapshot_UnsetChannelsKeepsLegacySemantics", func(t *testing.T) {
		testSnapshotUnsetChannelsLegacy(t, newHarness)
	})
	t.Run("Snapshot_LightChannelsNoHeavyCapture", func(t *testing.T) {
		testSnapshotLightChannels(t, newHarness)
	})
	t.Run("Snapshot_OcrOnlyWithinRegions", func(t *testing.T) {
		testSnapshotOcrOnlyWithinRegions(t, newHarness)
	})
	t.Run("NetworkSignal_RefinedFieldsAndNoSecrets", func(t *testing.T) {
		testNetworkSignalRefined(t, newHarness)
	})
	t.Run("NetworkSignal_LegacyMessageStillValid", func(t *testing.T) {
		testNetworkSignalLegacyMessage(t)
	})

	// browser-perception-state 演进新增：同 epoch PageState 与真实 extraction。
	// fake 与真实 driver 必须复用同一断言，不为真实实现放宽。
	t.Run("PageState_AlignedAndEpochMonotonic", func(t *testing.T) {
		testPageStateAlignedAndEpochMonotonic(t, newHarness)
	})
	t.Run("Extract_RestrictedDSLAndProvenance", func(t *testing.T) {
		testRestrictedExtractAndProvenance(t, newHarness)
	})

	// fingerprint-coherence 演进新增：LaunchSession 可选携带控制面派生的一致性指纹。
	// 实现见 suite_fingerprint.go；此处只追加注册，不动既有用例（向后兼容）。
	t.Run("Fingerprint_CarriedInjection", func(t *testing.T) {
		testFingerprintCarriedInjection(t, newHarness)
	})
	t.Run("Fingerprint_UnsetKeepsLegacySemantics", func(t *testing.T) {
		testFingerprintUnsetKeepsLegacy(t, newHarness)
	})
	t.Run("Fingerprint_NoSecretFields", func(t *testing.T) {
		testFingerprintNoSecretFields(t, newHarness)
	})
}

// launchAndNavigate 走通 LaunchSession → Navigate 的公共前置路径，返回可用的
// session/page 句柄。抽出来是因为多数 scenario 的前置条件相同，且契约要求
// "先有会话再有页面"这一顺序本身对所有驱动一致。
func launchAndNavigate(ctx context.Context, t *testing.T, client browsernode.BrowserNodeClient, tier browsernode.Tier) (*browsernode.SessionHandle, *browsernode.PageRef) {
	t.Helper()

	launchResp, err := client.LaunchSession(ctx, &browsernode.LaunchSessionRequest{
		Identity: &browsernode.IdentitySpec{
			Profile: "contract-test-profile",
			Seed:    "contract-test-seed",
		},
		Tier: tier,
	})
	if err != nil {
		t.Fatalf("LaunchSession: %v", err)
	}
	session := launchResp.GetSession()
	if session == nil || session.GetId() == "" {
		t.Fatalf("LaunchSession 必须返回非空 session 句柄，got %v", session)
	}
	registerSessionCleanup(t, client, session)

	navResp, err := client.Navigate(ctx, &browsernode.NavigateRequest{
		Session: session,
		Url:     "https://example.com/contract",
	})
	if err != nil {
		t.Fatalf("Navigate: %v", err)
	}
	page := navResp.GetPage()
	if page == nil || page.GetId() == "" {
		t.Fatalf("Navigate 必须返回非空 page 句柄，got %v", page)
	}
	return session, page
}

// registerSessionCleanup 保证共享真实 driver harness 时每个契约场景都释放 Chrome
// 会话。清理使用独立 context，避免场景的总预算耗尽后 CloseSession 也被取消。
func registerSessionCleanup(t *testing.T, client browsernode.BrowserNodeClient, session *browsernode.SessionHandle) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
		defer cancel()
		if _, err := client.CloseSession(ctx, &browsernode.CloseSessionRequest{Session: session}); err != nil {
			t.Errorf("CloseSession(%s): %v", session.GetId(), err)
		}
	})
}

// resolveAnyElement 用一个含多模态候选的 LocatorBundle 换取 ElementRef。
// 候选值本身是任意的：契约只约束"接受按韧性排序的候选束并返回稳定句柄"，
// 不约束具体页面内容，因此这里不对候选命中哪一条做断言。
func resolveAnyElement(ctx context.Context, t *testing.T, client browsernode.BrowserNodeClient, session *browsernode.SessionHandle, page *browsernode.PageRef) *browsernode.ElementRef {
	t.Helper()

	resolveResp, err := client.Resolve(ctx, &browsernode.ResolveRequest{
		Session: session,
		Page:    page,
		Locator: &browsernode.LocatorBundle{
			Candidates: []*browsernode.Locator{
				{
					Modality:   browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC,
					Value:      "button:Submit",
					Confidence: 0.9,
				},
				{
					Modality:   browsernode.LocatorModality_LOCATOR_MODALITY_CSS,
					Value:      "#submit",
					Confidence: 0.6,
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	element := resolveResp.GetElement()
	if element == nil {
		t.Fatalf("Resolve 必须返回非空 ElementRef")
	}
	return element
}

// testHumanPrimitives 验证三个拟人原语可调用，且 BehaviorParams 为可选字段：
// 契约把"怎么做"（轨迹/时序）留给驱动按身份画像重采样（I-2），因此不带
// Behavior 的调用必须同样合法——上层（如 0 Token 回放）不应被迫构造行为参数。
func testHumanPrimitives(t *testing.T, newHarness NewHarness) {
	client := newHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()

	session, page := launchAndNavigate(ctx, t, client, browsernode.Tier_TIER_T1)
	element := resolveAnyElement(ctx, t, client, session, page)

	// Behavior 显式置 nil：这是本 scenario 的核心断言点。
	if _, err := client.HumanClick(ctx, &browsernode.HumanClickRequest{
		Session:  session,
		Page:     page,
		Element:  element,
		Behavior: nil,
	}); err != nil {
		t.Errorf("HumanClick（无 Behavior）必须合法: %v", err)
	}

	if _, err := client.HumanType(ctx, &browsernode.HumanTypeRequest{
		Session:    session,
		Page:       page,
		Element:    element,
		TextSource: &browsernode.HumanTypeRequest_Text{Text: "hello contract"},
		Behavior:   nil,
	}); err != nil {
		t.Errorf("HumanType（明文 text、无 Behavior）必须合法: %v", err)
	}

	if _, err := client.HumanScroll(ctx, &browsernode.HumanScrollRequest{
		Session:  session,
		Page:     page,
		Target:   element,
		Behavior: nil,
	}); err != nil {
		t.Errorf("HumanScroll（无 Behavior）必须合法: %v", err)
	}

	// 反向路径：带 Behavior 同样合法，防止实现把该字段误做必填之外又误做禁用。
	if _, err := client.HumanClick(ctx, &browsernode.HumanClickRequest{
		Session: session,
		Page:    page,
		Element: element,
		Behavior: &browsernode.BehaviorParams{
			Hand:        proto.String("right"),
			Tremor:      proto.Float64(0.1),
			Wpm:         proto.Uint32(60),
			ScrollStyle: proto.String("smooth"),
		},
	}); err != nil {
		t.Errorf("HumanClick（带 Behavior）必须合法: %v", err)
	}
}

// testCapabilities 验证能力协商契约。
//
// 实现无关策略：套件不假设被测驱动落在哪个隐身档位，因此不能写死
// "JsExecution == false" 这类只对 T0 驱动成立的断言。取而代之：
//  1. 无条件断言 Caps 可读且 SupportedTiers 非空——任何驱动都必须声明自己
//     支持的档位，否则上层无从做降档决策；
//  2. 条件断言"声明不支持的能力必须显式为 false"：若驱动声明的最高档位是
//     T0（纯 TLS-HTTP，无浏览器进程），则按契约语义它不可能执行 JS，此时
//     JsExecution 必须为 false。对 T1+ 驱动该分支自动跳过，套件仍然通过。
//
// 这样同一套件跑在 T0 语义驱动上会真实检查"声明不支持 JS"，跑在其他驱动上
// 不会产生伪失败，也不依赖任何具体 fake 的存在。
func testCapabilities(t *testing.T, newHarness NewHarness) {
	client := newHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()

	resp, err := client.Capabilities(ctx, &browsernode.CapabilitiesRequest{})
	if err != nil {
		t.Fatalf("Capabilities: %v", err)
	}
	caps := resp.GetCaps()
	if caps == nil {
		t.Fatalf("Capabilities 必须返回非空 Caps")
	}
	tiers := caps.GetSupportedTiers()
	if len(tiers) == 0 {
		t.Fatalf("Caps.SupportedTiers 必须非空：上层依赖它做降档决策")
	}

	maxTier := browsernode.Tier_TIER_UNSPECIFIED
	for _, tier := range tiers {
		if tier > maxTier {
			maxTier = tier
		}
	}
	if maxTier == browsernode.Tier_TIER_UNSPECIFIED {
		t.Fatalf("Caps.SupportedTiers 不得只含 TIER_UNSPECIFIED，got %v", tiers)
	}
	if maxTier == browsernode.Tier_TIER_T0 && caps.GetJsExecution() {
		t.Errorf("仅支持 T0（无浏览器进程）的驱动必须声明 JsExecution=false，got true")
	}
}

// testSecretRefNoPlaintext 验证 I-5：走 secret_ref 分支时，跨边界序列化的
// request/response 中只出现引用占位，绝无明文凭据。
//
// 断言方式对实现无关——不 mock 传输、不假设日志格式，而是对契约消息本身做
// protobuf 线路序列化（gRPC 跨边界传的正是这些字节），再在字节流中搜明文。
// 只要驱动遵守 oneof { text | secret_ref } 且不把明文塞进任何 response 字段，
// 该断言对任意实现都成立。
func testSecretRefNoPlaintext(t *testing.T, newHarness NewHarness) {
	client := newHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()

	session, page := launchAndNavigate(ctx, t, client, browsernode.Tier_TIER_T1)
	element := resolveAnyElement(ctx, t, client, session, page)

	// 明文哨兵：若它出现在任何序列化字节里即视为泄漏。secretRef 是占位引用。
	const plaintext = "S3cr3t-P@ssw0rd-DO-NOT-LEAK"
	const secretRef = "%vault:login/password%"

	req := &browsernode.HumanTypeRequest{
		Session:    session,
		Page:       page,
		Element:    element,
		TextSource: &browsernode.HumanTypeRequest_SecretRef{SecretRef: secretRef},
	}

	// request 侧：构造即断言——secret_ref 路径下消息里不得含明文，只含引用。
	reqBytes, err := proto.Marshal(req)
	if err != nil {
		t.Fatalf("marshal HumanTypeRequest: %v", err)
	}
	if bytes.Contains(reqBytes, []byte(plaintext)) {
		t.Errorf("HumanTypeRequest 序列化后不得包含明文凭据（I-5）")
	}
	if !bytes.Contains(reqBytes, []byte(secretRef)) {
		t.Errorf("secret_ref 路径下 request 应携带引用占位 %q", secretRef)
	}

	resp, err := client.HumanType(ctx, req)
	if err != nil {
		t.Fatalf("HumanType（secret_ref）: %v", err)
	}

	// response 侧：驱动在本地解引用后，返回不得回流明文或引用。
	respBytes, err := proto.Marshal(resp)
	if err != nil {
		t.Fatalf("marshal HumanTypeResponse: %v", err)
	}
	if bytes.Contains(respBytes, []byte(plaintext)) {
		t.Errorf("HumanTypeResponse 序列化后不得包含明文凭据（I-5）")
	}

	// SaveState 的状态引用同样不得夹带明文机密。
	saveResp, err := client.SaveState(ctx, &browsernode.SaveStateRequest{Session: session})
	if err != nil {
		t.Fatalf("SaveState: %v", err)
	}
	saveBytes, err := proto.Marshal(saveResp)
	if err != nil {
		t.Fatalf("marshal SaveStateResponse: %v", err)
	}
	if bytes.Contains(saveBytes, []byte(plaintext)) {
		t.Errorf("SaveStateResponse 不得包含明文机密（I-5）")
	}
}

// testSnapshotAlignment 验证"一次采集对齐多模态"：AX 树、截图必须来自同一次
// 采集（同一时刻、同一 DPR），否则上层的视觉锚点定位与 ref 会互相错位。
func testSnapshotAlignment(t *testing.T, newHarness NewHarness) {
	client := newHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()

	session, page := launchAndNavigate(ctx, t, client, browsernode.Tier_TIER_T1)

	resp, err := client.Snapshot(ctx, &browsernode.SnapshotRequest{
		Session: session,
		Page:    page,
	})
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	snapshot := resp.GetSnapshot()
	if snapshot == nil {
		t.Fatalf("Snapshot 必须返回非空 MultimodalSnapshot")
	}

	axTree := snapshot.GetAxTree()
	if len(axTree) == 0 {
		t.Fatalf("MultimodalSnapshot.AxTree 必须非空")
	}
	hasBox := false
	for i, node := range axTree {
		if node.GetRef() == nil {
			t.Errorf("AxTree[%d] 必须带非空 Ref：ref 是后续 Resolve/HumanClick 的锚点", i)
		}
		if box := node.GetBox(); box != nil {
			hasBox = true
			if box.GetWidth() < 0 || box.GetHeight() < 0 {
				t.Errorf("AxTree[%d].Box 尺寸不得为负，got %vx%v", i, box.GetWidth(), box.GetHeight())
			}
		}
	}
	// Box 与截图共享同一坐标系（同一 DPR），至少要有一个节点携带 Box，
	// 视觉模态定位才有交叉印证的依据。
	if !hasBox {
		t.Errorf("AxTree 中至少一个节点必须携带 Box，否则无法与截图交叉印证")
	}

	screenshot := snapshot.GetScreenshot()
	if screenshot == nil {
		t.Fatalf("MultimodalSnapshot.Screenshot 必须非空")
	}
	if len(screenshot.GetData()) == 0 {
		t.Errorf("Screenshot.Data 必须非空")
	}
	// DPR 是 AX Box 坐标与截图像素之间唯一的换算系数：它必须为正且随快照
	// 一起返回，上层才能在同一次采集内做几何对齐。
	if screenshot.GetDevicePixelRatio() <= 0 {
		t.Errorf("Screenshot.DevicePixelRatio 必须 > 0，got %v", screenshot.GetDevicePixelRatio())
	}
}
