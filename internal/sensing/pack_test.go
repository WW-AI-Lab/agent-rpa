// pack_test.go 覆盖 spec「认知上下文打包」三个 scenario（artifact 引用 /
// 无视觉文本化上下文 / 默认脱敏）+ 凭据遮罩双信号 + 写失败降级。
package sensing

import (
	"bytes"
	"errors"
	"image/color"
	"strings"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/WW-AI-Lab/Agent-RPA/internal/cognition"
)

type putCall struct {
	runID   string
	stepIdx int
	png     []byte
	masks   []*browsernode.BoundingBox
}

// recordingStore 记录 Put 调用供断言；err 非 nil 时模拟写失败。
type recordingStore struct {
	calls []putCall
	uri   string
	err   error
}

var _ ArtifactStore = (*recordingStore)(nil)

func (s *recordingStore) Put(runID string, stepIdx int, png []byte, masks []*browsernode.BoundingBox) (string, error) {
	s.calls = append(s.calls, putCall{runID: runID, stepIdx: stepIdx, png: png, masks: masks})
	if s.err != nil {
		return "", s.err
	}
	return s.uri, nil
}

func (s *recordingStore) Get(string) ([]byte, error) {
	return nil, errors.New("recordingStore: Get 未实现")
}

// sampleSnapshot 构造含 AX/截图/DOM/OCR 四通道的对齐快照。
func sampleSnapshot(t *testing.T) *browsernode.MultimodalSnapshot {
	t.Helper()
	dom := `<div><button>提交</button></div>`
	return &browsernode.MultimodalSnapshot{
		AxTree: []*browsernode.AxNode{
			{Ref: &browsernode.ElementRef{Id: 1}, Role: "button", Name: "提交",
				Box: &browsernode.BoundingBox{X: 1.4, Y: 2.5, Width: 30, Height: 10}},
			{Ref: &browsernode.ElementRef{Id: 2}, Role: "textbox", Name: "用户名",
				Box: &browsernode.BoundingBox{X: 1, Y: 20, Width: 60, Height: 12}},
		},
		Screenshot: &browsernode.Screenshot{
			Data:             makeSolidPNG(t, 16, 16, color.RGBA{B: 255, A: 255}),
			MimeType:         "image/png",
			DevicePixelRatio: 1,
		},
		DomSummary: &dom,
		Ocr: []*browsernode.OcrText{
			{Text: "登录", Box: &browsernode.BoundingBox{X: 10.6, Y: 0.4, Width: 5.5, Height: 2.4}},
		},
	}
}

// Scenario「截图经 artifact 引用携带」：ScreenshotArtifact 为 artifact://
// 前缀、可回读同一图像，信封任何字段不含图像字节。
func TestPackScreenshotViaArtifactReference(t *testing.T) {
	store := NewArtifactStore(t.TempDir())
	p := NewPacker(store, cognition.NewSanitizer(nil))
	snap := sampleSnapshot(t)

	ctx, err := p.Pack(snap, PackOptions{RunID: "r1", StepIdx: 0, AgentCaps: cognition.AgentCaps{Vision: true}})
	if err != nil {
		t.Fatalf("Pack: %v", err)
	}
	if !strings.HasPrefix(ctx.ScreenshotArtifact, "artifact://") {
		t.Fatalf("ScreenshotArtifact = %q, 应为 artifact:// 引用", ctx.ScreenshotArtifact)
	}

	const pngMagic = "\x89PNG"
	for field, text := range map[string]string{
		"screenshot_artifact": ctx.ScreenshotArtifact,
		"ax_tree":             ctx.AXTree,
		"dom_excerpt":         ctx.DOMExcerpt,
	} {
		if strings.Contains(text, pngMagic) {
			t.Errorf("%s 内联了图像字节", field)
		}
	}
	for _, span := range ctx.OCR {
		if strings.Contains(span.Text, pngMagic) {
			t.Error("ocr 文本内联了图像字节")
		}
	}

	got, err := store.Get(ctx.ScreenshotArtifact)
	if err != nil {
		t.Fatalf("经 URI 回读: %v", err)
	}
	if !bytes.Equal(got, snap.Screenshot.Data) {
		t.Fatal("无遮罩区域时经 URI 应回读同一图像")
	}
}

// Scenario「打包内容默认脱敏」：密码输入框 value 遮罩、已知机密不出现在
// 任何文本通道、%vault:...% 占位原样保留。
func TestPackSanitizesTextChannelsByDefault(t *testing.T) {
	p := NewPacker(&recordingStore{uri: "artifact://run_r/step0.png"}, cognition.NewSanitizer([]string{"hunter2"}))
	dom := `<form><input type="password" value="hunter2"> 步骤引用 %vault:site.password%</form>`
	snap := &browsernode.MultimodalSnapshot{
		AxTree: []*browsernode.AxNode{
			{Ref: &browsernode.ElementRef{Id: 7}, Role: "textbox", Name: "密码提示 hunter2",
				Box: &browsernode.BoundingBox{X: 0, Y: 0, Width: 10, Height: 10}},
		},
		DomSummary: &dom,
		Ocr:        []*browsernode.OcrText{{Text: "hunter2", Box: &browsernode.BoundingBox{Width: 4, Height: 2}}},
	}

	ctx, err := p.Pack(snap, PackOptions{RunID: "r", AgentCaps: cognition.AgentCaps{Vision: false}})
	if err != nil {
		t.Fatalf("Pack: %v", err)
	}
	if strings.Contains(ctx.DOMExcerpt, "hunter2") {
		t.Error("dom_excerpt 泄漏明文机密")
	}
	if strings.Contains(ctx.AXTree, "hunter2") {
		t.Error("ax_tree 泄漏明文机密")
	}
	for _, span := range ctx.OCR {
		if strings.Contains(span.Text, "hunter2") {
			t.Error("ocr 泄漏明文机密")
		}
	}
	if !strings.Contains(ctx.DOMExcerpt, `value="***"`) {
		t.Errorf("密码输入框 value 未遮罩: %q", ctx.DOMExcerpt)
	}
	if !strings.Contains(ctx.DOMExcerpt, "%vault:site.password%") {
		t.Errorf("%%vault:...%% 占位应原样保留: %q", ctx.DOMExcerpt)
	}
}

// Scenario「无视觉 Agent 收到文本化上下文」：Vision=false 不触发 store、
// 无 ScreenshotArtifact，但 AX 文本、OCR 文本与 candidates/ocr bbox 照常携带。
func TestPackVisionFalseTrimsScreenshot(t *testing.T) {
	store := &recordingStore{uri: "artifact://run_r/step0.png"}
	p := NewPacker(store, cognition.NewSanitizer(nil))
	snap := sampleSnapshot(t)

	ctx, err := p.Pack(snap, PackOptions{RunID: "r", AgentCaps: cognition.AgentCaps{Vision: false}})
	if err != nil {
		t.Fatalf("Pack: %v", err)
	}
	if len(store.calls) != 0 {
		t.Fatalf("Vision=false 不得触发 artifact 写入, 实际调用 %d 次", len(store.calls))
	}
	if ctx.ScreenshotArtifact != "" {
		t.Fatalf("Vision=false 不得携带 ScreenshotArtifact, got %q", ctx.ScreenshotArtifact)
	}
	if ctx.AXTree == "" {
		t.Fatal("应保留脱敏 AX 文本")
	}
	if len(ctx.OCR) != 1 {
		t.Fatalf("OCR 通道应照常携带, got %d", len(ctx.OCR))
	}
	// math.Round: 10.6→11, 0.4→0, 5.5→6, 2.4→2。
	if want := [4]int{11, 0, 6, 2}; ctx.OCR[0].BBox != want {
		t.Errorf("ocr bbox = %v, want %v", ctx.OCR[0].BBox, want)
	}
	if len(ctx.Candidates) != 2 {
		t.Fatalf("candidates 应照常携带, got %d", len(ctx.Candidates))
	}
	c := ctx.Candidates[0]
	if c.Ref != 1 || c.Role != "button" || c.Name != "提交" {
		t.Errorf("candidate[0] = %+v", c)
	}
	// math.Round: 1.4→1, 2.5→3。
	if want := []int{1, 3, 30, 10}; !equalInts(c.BBox, want) {
		t.Errorf("candidate bbox = %v, want %v", c.BBox, want)
	}
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// design 风险 4 双信号：AX password 类角色节点 Box 与 opts.VaultRefRegions
// 均并入遮罩区域；非凭据节点不遮罩。
func TestPackCredentialMaskRegionsDualSignal(t *testing.T) {
	store := &recordingStore{uri: "artifact://run_r/step0.png"}
	p := NewPacker(store, cognition.NewSanitizer(nil))

	pwBox := &browsernode.BoundingBox{X: 5, Y: 6, Width: 40, Height: 12}
	vaultBox := &browsernode.BoundingBox{X: 100, Y: 6, Width: 40, Height: 12}
	snap := sampleSnapshot(t)
	snap.AxTree = append(snap.AxTree, &browsernode.AxNode{
		Ref: &browsernode.ElementRef{Id: 9}, Role: "PasswordField", Name: "密码", Box: pwBox,
	})

	_, err := p.Pack(snap, PackOptions{
		RunID:           "r",
		AgentCaps:       cognition.AgentCaps{Vision: true},
		VaultRefRegions: []*browsernode.BoundingBox{vaultBox},
	})
	if err != nil {
		t.Fatalf("Pack: %v", err)
	}
	if len(store.calls) != 1 {
		t.Fatalf("应恰好一次 Put, got %d", len(store.calls))
	}
	masks := store.calls[0].masks
	if !containsBox(masks, pwBox) {
		t.Error("AX password 类角色节点 Box 未并入遮罩")
	}
	if !containsBox(masks, vaultBox) {
		t.Error("VaultRefRegions 未并入遮罩")
	}
	// sampleSnapshot 的 button/textbox 非凭据角色，不应扩大遮罩。
	if len(masks) != 2 {
		t.Errorf("遮罩区域数 = %d, want 2", len(masks))
	}
}

func containsBox(boxes []*browsernode.BoundingBox, want *browsernode.BoundingBox) bool {
	for _, b := range boxes {
		if b == want {
			return true
		}
	}
	return false
}

func TestIsCredentialRole(t *testing.T) {
	cases := map[string]bool{
		"PasswordField":    true,
		"textbox password": true,
		"SecretText":       true,
		"textbox":          false,
		"button":           false,
		"combobox":         false,
	}
	for role, want := range cases {
		if got := isCredentialRole(role); got != want {
			t.Errorf("isCredentialRole(%q) = %v, want %v", role, got, want)
		}
	}
}

// design「失败/超时」条款：artifact 写失败 → 降级为无截图路径，返回可用
// ctx + 可被 errors.Is 识别的 wrapped error（含原始错误）。
func TestPackArtifactWriteFailureDegrades(t *testing.T) {
	diskErr := errors.New("disk full")
	store := &recordingStore{err: diskErr}
	p := NewPacker(store, cognition.NewSanitizer(nil))
	snap := sampleSnapshot(t)

	ctx, err := p.Pack(snap, PackOptions{RunID: "r", StepIdx: 2, AgentCaps: cognition.AgentCaps{Vision: true}})
	if ctx == nil {
		t.Fatal("降级路径必须返回可用 ctx")
	}
	if ctx.ScreenshotArtifact != "" {
		t.Errorf("降级产物不得携带 ScreenshotArtifact, got %q", ctx.ScreenshotArtifact)
	}
	if ctx.AXTree == "" || len(ctx.Candidates) == 0 || len(ctx.OCR) == 0 {
		t.Error("其余通道应照常打包")
	}
	if !errors.Is(err, ErrArtifactDegraded) {
		t.Errorf("err 应可被识别为 ErrArtifactDegraded, got %v", err)
	}
	if !errors.Is(err, diskErr) {
		t.Errorf("原始写失败错误应被包装保留, got %v", err)
	}
}

// AX 序列化确定性：同输入两次打包产出逐字节一致的 ax_tree 文本，
// 一行一节点且含 ref/role/name/box。
func TestPackAXTreeDeterministicText(t *testing.T) {
	p := NewPacker(&recordingStore{uri: "artifact://run_r/step0.png"}, cognition.NewSanitizer(nil))
	snap := sampleSnapshot(t)
	opts := PackOptions{RunID: "r", AgentCaps: cognition.AgentCaps{Vision: false}}

	a, err := p.Pack(snap, opts)
	if err != nil {
		t.Fatalf("Pack #1: %v", err)
	}
	b, err := p.Pack(snap, opts)
	if err != nil {
		t.Fatalf("Pack #2: %v", err)
	}
	if a.AXTree != b.AXTree {
		t.Fatal("同输入两次打包的 ax_tree 文本不一致")
	}
	lines := strings.Split(a.AXTree, "\n")
	if len(lines) != len(snap.AxTree) {
		t.Fatalf("ax_tree 行数 = %d, want %d（一行一节点）", len(lines), len(snap.AxTree))
	}
	for _, part := range []string{"ref=1", "role=button", `name="提交"`, "box=(1.4,2.5,30,10)"} {
		if !strings.Contains(lines[0], part) {
			t.Errorf("ax_tree 首行缺 %q: %q", part, lines[0])
		}
	}
}
