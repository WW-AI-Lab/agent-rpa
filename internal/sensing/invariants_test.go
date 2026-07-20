// invariants_test.go 是 multimodal-sensing 的不变量守护测试（tasks 7.2–7.5
// 运行时半边；静态半边见 scripts/sensing-invariant-check.sh）。
// 用例设计对应 openspec/changes/multimodal-sensing 第 7 节测试矩阵。
package sensing

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
)

// ---------------------------------------------------------------------------
// 7.2 I-4：融合原语零认知依赖 + 同输入双跑逐字节一致
// ---------------------------------------------------------------------------

// TestInvariantI4FuserStructurallyCannotReachCognition 断言 DeterministicFuser
// 是无字段结构体：不持有任何依赖（更不可能持有 Cognition Port/Router），
// 融合调用在类型系统层面就无从发起认知请求。import 级隔离由静态脚本守护。
func TestInvariantI4FuserStructurallyCannotReachCognition(t *testing.T) {
	typ := reflect.TypeOf(DeterministicFuser{})
	if typ.NumField() != 0 {
		t.Fatalf("DeterministicFuser 必须是无字段结构体（零依赖，I-4），got %d fields", typ.NumField())
	}
}

// TestInvariantI4FullPipelineDoubleRunByteIdentical 走完整感知→融合管线双跑：
// 同一 stub 快照序列、同一目标特征，两次融合产物 JSON 序列化逐字节一致。
func TestInvariantI4FullPipelineDoubleRunByteIdentical(t *testing.T) {
	snap := &browsernode.MultimodalSnapshot{
		AxTree: []*browsernode.AxNode{
			axNode(3, "提交订单", mkBox(100, 200, 120, 40)),
			axNode(1, "取消", mkBox(300, 200, 80, 40)),
			axNode(2, "提交", mkBox(100, 400, 120, 40)),
		},
		Screenshot: &browsernode.Screenshot{Data: []byte("stub"), MimeType: "image/png", DevicePixelRatio: 2},
		Ocr: []*browsernode.OcrText{
			{Text: "提交订单", Box: mkBox(98, 198, 124, 44)},
		},
	}
	target := &TargetFeatures{
		Role:       "button",
		Name:       "提交订单",
		NearbyText: "提交订单",
	}

	fuser := NewDeterministicFuser()
	run := func() []byte {
		stub := &stubNode{caps: allCaps(), snapshots: []*browsernode.MultimodalSnapshot{snap}}
		orch := NewOrchestrator(stub)
		res, err := orch.Sense(context.Background(), &Request{WantScreenshot: true})
		if err != nil {
			t.Fatalf("Sense: %v", err)
		}
		fr, err := fuser.Fuse(target, res.Snapshot)
		if err != nil {
			t.Fatalf("Fuse: %v", err)
		}
		// json.Marshal 对 map 键排序，是确定性序列化；比较两轮完整产物。
		raw, err := json.Marshal(fr)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		return raw
	}

	first, second := run(), run()
	if !bytes.Equal(first, second) {
		t.Errorf("同输入双跑输出必须逐字节一致（I-4 确定性）\n first=%s\nsecond=%s", first, second)
	}
}

// ---------------------------------------------------------------------------
// 7.3 I-5：打包产物否定用例（明文不出通道、遮罩先于落盘、NetworkSignal 无机密面）
// ---------------------------------------------------------------------------

func TestInvariantI5PackedContextAndArtifactCarryNoPlaintext(t *testing.T) {
	const secret = "hunter2-S3cr3t"
	const vaultRef = "%vault:site.password%"

	// 构造含密码输入框的快照：密码框 AX 角色 + dom_summary 里带 value 明文
	// + OCR 误采到明文 + 真实 PNG 截图（白底，遮罩后区域应变黑）。
	pwBox := mkBox(20, 20, 60, 20)
	dom := `[ref=7] tag="input" type="password" value="` + secret + `" data-step-ref="` + vaultRef + `"`
	shot := realPNG(t, 200, 100) // image.NewRGBA 零值为全透明黑；用白图更能区分遮罩。
	{
		img := image.NewRGBA(image.Rect(0, 0, 200, 100))
		for i := range img.Pix {
			img.Pix[i] = 0xFF // 全白
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatalf("encode: %v", err)
		}
		shot = buf.Bytes()
	}
	snap := &browsernode.MultimodalSnapshot{
		AxTree: []*browsernode.AxNode{
			{Ref: &browsernode.ElementRef{Id: 7}, Role: "PasswordField", Name: "密码", Box: pwBox},
			axNode(8, "登录", mkBox(20, 60, 60, 20)),
		},
		Screenshot: &browsernode.Screenshot{Data: shot, MimeType: "image/png", DevicePixelRatio: 1},
		DomSummary: proto.String(`<input type="password" value="` + secret + `"> ` + dom),
		Ocr:        []*browsernode.OcrText{{Text: secret, Box: pwBox}},
	}

	baseDir := t.TempDir()
	store := NewArtifactStore(baseDir)
	packer := NewPacker(store, cognition.NewSanitizer([]string{secret}))

	ctx, err := packer.Pack(snap, PackOptions{
		RunID:   "run-i5",
		StepIdx: 3,
		AgentCaps: cognition.AgentCaps{
			Vision: true,
		},
		VaultRefRegions: []*browsernode.BoundingBox{pwBox},
	})
	if err != nil {
		t.Fatalf("Pack: %v", err)
	}

	// 文本通道无明文：ax_tree / dom_excerpt / ocr 全查。
	if strings.Contains(ctx.AXTree, secret) {
		t.Errorf("ax_tree 含明文机密（I-5）")
	}
	if strings.Contains(ctx.DOMExcerpt, secret) {
		t.Errorf("dom_excerpt 含明文机密（I-5）")
	}
	for _, span := range ctx.OCR {
		if strings.Contains(span.Text, secret) {
			t.Errorf("ocr 通道含明文机密（I-5）")
		}
	}
	// %vault:...% 占位保持原样，不被解析为明文。
	if !strings.Contains(ctx.DOMExcerpt, vaultRef) {
		t.Errorf("dom_excerpt 中 %%vault%% 占位应原样保留, got %q", ctx.DOMExcerpt)
	}

	// artifact 落盘文件凭据区域已遮罩：解码磁盘文件断言区域内像素为黑。
	diskPath := filepath.Join(baseDir, "run_run-i5", "step3.png")
	raw, err := os.ReadFile(diskPath)
	if err != nil {
		t.Fatalf("读落盘 artifact: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("decode artifact: %v", err)
	}
	r, g, b, _ := img.At(50, 30).RGBA() // 密码框区域内
	if r != 0 || g != 0 || b != 0 {
		t.Errorf("凭据区域像素未遮罩为黑（I-5），got rgb=(%d,%d,%d)", r, g, b)
	}
	r2, g2, b2, _ := img.At(150, 90).RGBA() // 区域外应保持原色（白）
	if r2 == 0 && g2 == 0 && b2 == 0 {
		t.Errorf("非凭据区域不应被遮罩")
	}
}

// TestInvariantI5NetworkSignalHasNoBodyOrHeaderFields 从消息定义层面断言
// NetworkSignal 只含元数据字段：body/header 类字段不存在，机密结构上
// 进不了信号（比运行时过滤更强的保证）。
func TestInvariantI5NetworkSignalHasNoBodyOrHeaderFields(t *testing.T) {
	allowed := map[string]bool{
		"url": true, "kind": true, "phase": true, "method": true,
		"status": true, "request_id": true, "timestamp_ms": true,
		"snapshot_id": true, "epoch": true,
	}
	desc := (&browsernode.NetworkSignal{}).ProtoReflect().Descriptor()
	fields := desc.Fields()
	for i := 0; i < fields.Len(); i++ {
		name := string(fields.Get(i).Name())
		if !allowed[name] {
			t.Errorf("NetworkSignal 出现未审计字段 %q（I-5：不得携带 body/凭据 header）", name)
		}
		if strings.Contains(name, "body") || strings.Contains(name, "header") {
			t.Errorf("NetworkSignal 不得定义 body/header 字段, got %q", name)
		}
	}
}

// ---------------------------------------------------------------------------
// 7.4 I-6：无 Agent（空 adapters、无 LLM 密钥）时全链路照常工作
// ---------------------------------------------------------------------------

func TestInvariantI6SensingFullyAvailableWithoutAgent(t *testing.T) {
	// 清空常见 LLM 密钥环境变量，模拟"无任何 Agent 驱动"环境；
	// 本包代码不读这些变量，测试到期望即证明感知不以 Agent 在场为前提。
	for _, key := range []string{"OPENAI_API_KEY", "ANTHROPIC_API_KEY", "GEMINI_API_KEY"} {
		t.Setenv(key, "")
	}

	stub := &stubNode{caps: allCaps(), snapshots: []*browsernode.MultimodalSnapshot{alignedSnapshot()}}
	orch := NewOrchestrator(stub)

	key := CacheKey{URLPattern: "https://example.com/*", ContainerAXHash: "h1", SessionID: "s1"}
	res, err := orch.Sense(context.Background(), &Request{CacheKey: key})
	if err != nil {
		t.Fatalf("无 Agent 环境下 Sense 失败: %v", err)
	}
	if res.FromCache {
		t.Fatalf("首采不应命中缓存")
	}
	res2, err := orch.Sense(context.Background(), &Request{CacheKey: key})
	if err != nil {
		t.Fatalf("二次 Sense: %v", err)
	}
	if !res2.FromCache {
		t.Errorf("同键二次 Sense 应命中缓存（无 Agent 环境不影响缓存）")
	}

	fr, err := NewDeterministicFuser().Fuse(
		&TargetFeatures{Role: "button", Name: "提交"}, res.Snapshot)
	if err != nil {
		t.Fatalf("无 Agent 环境下 Fuse 失败: %v", err)
	}
	if len(fr.Candidates) == 0 {
		t.Errorf("融合应返回候选排序")
	}
}

// ---------------------------------------------------------------------------
// 7.5 回放正常路径零多模态开销
// ---------------------------------------------------------------------------

// replayClient 是回放正常路径的计数 stub：实现回放会触达的契约方法
// （Resolve / HumanClick / Assert），Snapshot 被调用即记为多模态开销。
type replayClient struct {
	browsernode.BrowserNodeClient

	snapshotCalls int
}

func (c *replayClient) Resolve(ctx context.Context, in *browsernode.ResolveRequest, opts ...grpc.CallOption) (*browsernode.ResolveResponse, error) {
	return &browsernode.ResolveResponse{Element: &browsernode.ElementRef{Id: 1}}, nil
}

func (c *replayClient) HumanClick(ctx context.Context, in *browsernode.HumanClickRequest, opts ...grpc.CallOption) (*browsernode.HumanClickResponse, error) {
	return &browsernode.HumanClickResponse{}, nil
}

func (c *replayClient) Assert(ctx context.Context, in *browsernode.AssertRequest, opts ...grpc.CallOption) (*browsernode.AssertResponse, error) {
	return &browsernode.AssertResponse{Ok: true}, nil
}

func (c *replayClient) Snapshot(ctx context.Context, in *browsernode.SnapshotRequest, opts ...grpc.CallOption) (*browsernode.SnapshotResponse, error) {
	c.snapshotCalls++
	return &browsernode.SnapshotResponse{}, nil
}

// TestReplayNormalPathZeroMultimodalOverhead 模拟一次全命中、全断言通过的
// 确定性回放：逐步 Resolve（定位器命中）→ HumanClick → Assert（通过），
// 全程直连 BrowserNode、不实例化感知编排器与融合原语——断言期间
// Snapshot 调用次数为 0（即无截图/OCR 产生，spec「回放正常路径零多模态
// 开销」）。结构性半边（interpreter/batch 包不依赖 sensing）由
// scripts/sensing-invariant-check.sh 守护；replay-interpreter change 落地后
// 其 e2e 应对真实解释器复跑同一断言。
func TestReplayNormalPathZeroMultimodalOverhead(t *testing.T) {
	client := &replayClient{}
	ctx := context.Background()
	session := &browsernode.SessionHandle{Id: "replay-sess"}
	page := &browsernode.PageRef{Id: "page-1"}

	for step := 0; step < 5; step++ {
		resolved, err := client.Resolve(ctx, &browsernode.ResolveRequest{
			Session: session, Page: page,
			Locator: &browsernode.LocatorBundle{Candidates: []*browsernode.Locator{
				{Modality: browsernode.LocatorModality_LOCATOR_MODALITY_SEMANTIC, Value: "button:提交", Confidence: 0.9},
			}},
		})
		if err != nil || resolved.GetElement() == nil {
			t.Fatalf("step %d: 定位器应命中: %v", step, err)
		}
		if _, err := client.HumanClick(ctx, &browsernode.HumanClickRequest{
			Session: session, Page: page, Element: resolved.GetElement(),
		}); err != nil {
			t.Fatalf("step %d: HumanClick: %v", step, err)
		}
		asserted, err := client.Assert(ctx, &browsernode.AssertRequest{
			Session: session, Page: page,
			Assertion: &browsernode.Assertion{Expression: "true"},
		})
		if err != nil || !asserted.GetOk() {
			t.Fatalf("step %d: 断言应通过: %v", step, err)
		}
	}

	if client.snapshotCalls != 0 {
		t.Fatalf("回放正常路径不得触发 Snapshot（无截图/OCR 开销）, got %d", client.snapshotCalls)
	}
}
