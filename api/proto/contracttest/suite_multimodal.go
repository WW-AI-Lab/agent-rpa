package contracttest

import (
	"bytes"
	"context"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

// 本文件承载 multimodal-sensing 演进新增的契约子测试：通道选择分级采集、
// OCR 局部化、NetworkSignal 细化。与既有套件同一原则——只经 BrowserNodeClient
// 编程、按 Caps 条件断言，因此对 in-memory fake 与真实驱动同样成立（守 I-1）。
// 单独成文件是为了让"既有 M0 契约测试不改一行仍通过"这一向后兼容验收
// 在 diff 上直接可见。

// networkKindFrozenSet 是契约冻结的 NetworkSignal.kind 取值集合。
// 用 map 而非 slice：断言点是"落在集合内"，语义上就是成员判定。
var networkKindFrozenSet = map[string]bool{
	"document": true, "xhr": true, "fetch": true, "script": true,
	"stylesheet": true, "image": true, "media": true, "font": true,
	"websocket": true, "other": true,
}

// fetchCaps 读取被测驱动的能力声明，供各子测试做条件断言：
// 契约允许驱动按能力裁剪可选通道，声明不支持的通道不产生伪失败。
func fetchCaps(ctx context.Context, t *testing.T, client browsernode.BrowserNodeClient) *browsernode.Caps {
	t.Helper()

	resp, err := client.Capabilities(ctx, &browsernode.CapabilitiesRequest{})
	if err != nil {
		t.Fatalf("Capabilities: %v", err)
	}
	caps := resp.GetCaps()
	if caps == nil {
		t.Fatalf("Capabilities 必须返回非空 Caps")
	}
	return caps
}

// snapshotWith 以给定通道/区域调 Snapshot 并做非空外壳校验，收敛各子测试
// 重复的前置样板。
func snapshotWith(ctx context.Context, t *testing.T, client browsernode.BrowserNodeClient, session *browsernode.SessionHandle, page *browsernode.PageRef, channels []browsernode.SnapshotChannel, ocrRegions []*browsernode.BoundingBox) *browsernode.MultimodalSnapshot {
	t.Helper()

	resp, err := client.Snapshot(ctx, &browsernode.SnapshotRequest{
		Session:    session,
		Page:       page,
		Channels:   channels,
		OcrRegions: ocrRegions,
	})
	if err != nil {
		t.Fatalf("Snapshot(channels=%v): %v", channels, err)
	}
	snapshot := resp.GetSnapshot()
	if snapshot == nil {
		t.Fatalf("Snapshot 必须返回非空 MultimodalSnapshot")
	}
	return snapshot
}

// testSnapshotUnsetChannelsLegacy 验证向后兼容锚点：channels 未设置时行为
// 与字段追加前的契约完全一致（至少 AX-tree 与截图）。该用例与
// Snapshot_MultimodalAligned 互补——后者验证对齐约束，本用例专门钉住
// "演进不改变默认路径"这一条。
func testSnapshotUnsetChannelsLegacy(t *testing.T, newHarness NewHarness) {
	client := newHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()

	session, page := launchAndNavigate(ctx, t, client, browsernode.Tier_TIER_T1)
	snapshot := snapshotWith(ctx, t, client, session, page, nil, nil)

	if len(snapshot.GetAxTree()) == 0 {
		t.Errorf("channels 未设置时 AxTree 必须非空（既有语义）")
	}
	screenshot := snapshot.GetScreenshot()
	if screenshot == nil || len(screenshot.GetData()) == 0 {
		t.Errorf("channels 未设置时 Screenshot 必须非空（既有语义），got %v", screenshot)
	}
}

// testSnapshotLightChannels 验证分级采集：轻通道请求（AX+DOM 摘要）不得
// 产生截图与 OCR 开销——重通道是 Token/延迟成本的主要来源，契约把"只采
// 所请求的通道"定为 MUST（蓝图 12 §6）。
func testSnapshotLightChannels(t *testing.T, newHarness NewHarness) {
	client := newHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()

	caps := fetchCaps(ctx, t, client)
	session, page := launchAndNavigate(ctx, t, client, browsernode.Tier_TIER_T1)

	snapshot := snapshotWith(ctx, t, client, session, page, []browsernode.SnapshotChannel{
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_DOM_SUMMARY,
	}, nil)

	if len(snapshot.GetAxTree()) == 0 {
		t.Errorf("AX-tree 恒为必含通道，轻通道请求下也必须非空")
	}
	// "未请求即不返回"对所有驱动无条件成立：返回了就意味着采集开销已发生。
	if screenshot := snapshot.GetScreenshot(); screenshot != nil && len(screenshot.GetData()) > 0 {
		t.Errorf("未请求截图通道时不得返回截图数据，got %d bytes", len(screenshot.GetData()))
	}
	if ocr := snapshot.GetOcr(); len(ocr) > 0 {
		t.Errorf("未请求 OCR 通道时不得返回 OCR 结果，got %d 条", len(ocr))
	}
	// DOM 摘要产出与否按 Caps 条件断言：声明不支持的驱动允许缺省该通道。
	if caps.GetMultimodalDom() && snapshot.GetDomSummary() == "" {
		t.Errorf("Caps.multimodal_dom=true 的驱动在请求 DOM_SUMMARY 通道时必须返回非空摘要")
	}
}

// testSnapshotOcrOnlyWithinRegions 验证 OCR 局部化的两条 MUST：
//  1. 返回的每段 OcrText 完全落在请求区域内——这是"只对给定区域执行 OCR"
//     在契约层唯一可观察的验收面（无法直接观测驱动内部是否扫了整页）；
//  2. ocr_regions 为空时返回空 OCR——整页 OCR 被契约显式禁止。
func testSnapshotOcrOnlyWithinRegions(t *testing.T, newHarness NewHarness) {
	client := newHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()

	caps := fetchCaps(ctx, t, client)
	if !caps.GetMultimodalOcr() {
		t.Skip("驱动声明 multimodal_ocr=false，OCR 通道语义不适用（契约允许按能力裁剪）")
	}

	session, page := launchAndNavigate(ctx, t, client, browsernode.Tier_TIER_T1)

	region := &browsernode.BoundingBox{X: 100, Y: 200, Width: 400, Height: 300}
	snapshot := snapshotWith(ctx, t, client, session, page, []browsernode.SnapshotChannel{
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_OCR,
	}, []*browsernode.BoundingBox{region})

	for i, ocr := range snapshot.GetOcr() {
		box := ocr.GetBox()
		if box == nil {
			t.Errorf("Ocr[%d] 必须携带 Box，否则无法验证局部化约束", i)
			continue
		}
		if box.GetX() < region.GetX() || box.GetY() < region.GetY() ||
			box.GetX()+box.GetWidth() > region.GetX()+region.GetWidth() ||
			box.GetY()+box.GetHeight() > region.GetY()+region.GetHeight() {
			t.Errorf("Ocr[%d].Box 必须完全落在请求区域内：box=%v region=%v", i, box, region)
		}
	}

	// 反向路径：请求了 OCR 通道但未给区域 → 必须返回空，禁止退化成整页 OCR。
	snapshot = snapshotWith(ctx, t, client, session, page, []browsernode.SnapshotChannel{
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_OCR,
	}, nil)
	if ocr := snapshot.GetOcr(); len(ocr) > 0 {
		t.Errorf("ocr_regions 为空时必须返回空 OCR（整页 OCR 被禁止），got %d 条", len(ocr))
	}
}

// testNetworkSignalRefined 验证 NetworkSignal 细化后的三条契约：
//  1. 相位对——同一 request_id 下 REQUEST_SENT 与 LOADING_FINISHED 可关联，
//     这是"无需轮询 DOM 即可判定加载完成"的最小闭环；
//  2. kind 落在冻结取值集合内；
//  3. I-5——序列化字节里不得出现凭据类明文。fake 数据当然不含哨兵，该断言
//     的价值是施加给未来真实驱动：一旦其把 header/body 明文塞进消息即失败。
func testNetworkSignalRefined(t *testing.T, newHarness NewHarness) {
	client := newHarness(t)
	ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
	defer cancel()

	caps := fetchCaps(ctx, t, client)
	if !caps.GetMultimodalNetwork() {
		t.Skip("驱动声明 multimodal_network=false，网络信号通道语义不适用（契约允许按能力裁剪）")
	}

	session, page := launchAndNavigate(ctx, t, client, browsernode.Tier_TIER_T1)

	// 网络信号是"监听窗口内活动"的观察面：契约允许驱动按需启用监听
	// （成本护栏，蓝图 12 §6），启用前的流量不可追溯。因此先发一次
	// NETWORK 通道快照建立监听窗口，再触发新的网络活动（重新导航产生
	// document 请求），随后轮询快照直到信号可见——事件上报天然异步，
	// 固定单次快照会把"事件尚未到达"误判为契约违规。
	netChannels := []browsernode.SnapshotChannel{
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_AX_TREE,
		browsernode.SnapshotChannel_SNAPSHOT_CHANNEL_NETWORK,
	}
	snapshot := snapshotWith(ctx, t, client, session, page, netChannels, nil)
	signals := snapshot.GetNetwork()
	if len(signals) == 0 {
		if _, err := client.Navigate(ctx, &browsernode.NavigateRequest{
			Session: session,
			Page:    page,
			Url:     "https://example.com/contract",
		}); err != nil {
			t.Fatalf("Navigate（触发网络活动）: %v", err)
		}
		deadline := time.Now().Add(10 * time.Second)
		for len(signals) == 0 && time.Now().Before(deadline) {
			time.Sleep(200 * time.Millisecond)
			snapshot = snapshotWith(ctx, t, client, session, page, netChannels, nil)
			signals = snapshot.GetNetwork()
		}
	}
	if len(signals) == 0 {
		t.Fatalf("声明 multimodal_network=true 的驱动在监听窗口内有网络活动时必须返回信号")
	}

	// 凭据类明文哨兵：任何一条信号的线路字节中出现即视为 I-5 违规。
	forbidden := [][]byte{
		[]byte("Authorization: Bearer"),
		[]byte("S3cr3t"),
	}

	phasesByRequest := make(map[string]map[browsernode.NetworkSignal_Phase]bool)
	for i, sig := range signals {
		if kind := sig.GetKind(); !networkKindFrozenSet[kind] {
			t.Errorf("Network[%d].Kind=%q 不在冻结取值集合内", i, kind)
		}
		if id := sig.GetRequestId(); id != "" {
			if phasesByRequest[id] == nil {
				phasesByRequest[id] = make(map[browsernode.NetworkSignal_Phase]bool)
			}
			phasesByRequest[id][sig.GetPhase()] = true
		}
		raw, err := proto.Marshal(sig)
		if err != nil {
			t.Fatalf("marshal Network[%d]: %v", i, err)
		}
		for _, sentinel := range forbidden {
			if bytes.Contains(raw, sentinel) {
				t.Errorf("Network[%d] 序列化后含凭据类明文 %q（I-5）", i, sentinel)
			}
		}
	}

	hasPhasePair := false
	for _, phases := range phasesByRequest {
		if phases[browsernode.NetworkSignal_PHASE_REQUEST_SENT] &&
			phases[browsernode.NetworkSignal_PHASE_LOADING_FINISHED] {
			hasPhasePair = true
			break
		}
	}
	if !hasPhasePair {
		t.Errorf("必须存在同一 request_id 关联的 REQUEST_SENT 与 LOADING_FINISHED 相位对：上层依赖它做确定性加载完成判定")
	}
}

// testNetworkSignalLegacyMessage 是纯消息级往返（不经 client）：只填 url/kind
// 的既有消息在演进后必须仍合法，新字段全为零值。零值 = "信息缺失"语义——
// 上层不得把 phase=UNSPECIFIED 误判为某个具体相位、把 status=0 误判为失败，
// 这是字段追加式演进对旧驱动消息的兼容承诺。
func testNetworkSignalLegacyMessage(t *testing.T) {
	legacy := &browsernode.NetworkSignal{
		Url:  "https://example.com/legacy.js",
		Kind: "script",
	}
	raw, err := proto.Marshal(legacy)
	if err != nil {
		t.Fatalf("marshal 旧式 NetworkSignal: %v", err)
	}
	decoded := &browsernode.NetworkSignal{}
	if err := proto.Unmarshal(raw, decoded); err != nil {
		t.Fatalf("unmarshal 旧式 NetworkSignal: %v", err)
	}

	if decoded.GetUrl() != legacy.GetUrl() || decoded.GetKind() != legacy.GetKind() {
		t.Errorf("既有字段必须原样往返：got url=%q kind=%q", decoded.GetUrl(), decoded.GetKind())
	}
	if decoded.GetPhase() != browsernode.NetworkSignal_PHASE_UNSPECIFIED {
		t.Errorf("旧消息的 phase 必须为 UNSPECIFIED（信息缺失），got %v", decoded.GetPhase())
	}
	if decoded.GetMethod() != "" {
		t.Errorf("旧消息的 method 必须为空（信息缺失），got %q", decoded.GetMethod())
	}
	if decoded.GetStatus() != 0 {
		t.Errorf("旧消息的 status 必须为 0（信息缺失），got %d", decoded.GetStatus())
	}
	if decoded.GetRequestId() != "" {
		t.Errorf("旧消息的 request_id 必须为空（信息缺失），got %q", decoded.GetRequestId())
	}
	if decoded.GetTimestampMs() != 0 {
		t.Errorf("旧消息的 timestamp_ms 必须为 0（信息缺失），got %d", decoded.GetTimestampMs())
	}
}
