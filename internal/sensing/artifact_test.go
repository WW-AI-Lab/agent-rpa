// artifact_test.go 覆盖 spec「截图 artifact 最小本地存储」两个 scenario
// （写入返回可解析引用 / 凭据区域先遮罩再落盘）及 URI/runID 安全校验。
package sensing

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
)

// makeSolidPNG 用标准库编码生成 w×h 纯色真实 PNG（可解码、尺寸已知）。
func makeSolidPNG(t *testing.T, w, h int, c color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("编码测试 PNG: %v", err)
	}
	return buf.Bytes()
}

func decodePNG(t *testing.T, data []byte) image.Image {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("解码 PNG: %v", err)
	}
	return img
}

// Scenario「写入返回可解析引用」：Put（无遮罩）→ URI 形态正确 → Get 回读
// 逐字节一致且可解码、尺寸一致。
func TestArtifactPutGetRoundTrip(t *testing.T) {
	store := NewArtifactStore(t.TempDir())
	raw := makeSolidPNG(t, 8, 6, color.RGBA{R: 200, G: 30, B: 40, A: 255})

	uri, err := store.Put("run-1", 3, raw, nil)
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if want := "artifact://run_run-1/step3.png"; uri != want {
		t.Fatalf("uri = %q, want %q", uri, want)
	}

	got, err := store.Get(uri)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !bytes.Equal(got, raw) {
		t.Fatal("无遮罩写入应原样落盘，回读字节与写入不一致")
	}
	if b := decodePNG(t, got).Bounds(); b.Dx() != 8 || b.Dy() != 6 {
		t.Fatalf("回读图像尺寸 %dx%d, want 8x6", b.Dx(), b.Dy())
	}
}

// Scenario「凭据区域先遮罩再落盘」：直接读磁盘文件断言遮罩已生效——
// region 内像素纯黑、region 外保持原色；分数坐标向外取整（[4,11)×[5,13)）。
func TestArtifactMaskAppliedBeforeWrite(t *testing.T) {
	dir := t.TempDir()
	store := NewArtifactStore(dir)
	red := color.RGBA{R: 255, A: 255}
	raw := makeSolidPNG(t, 20, 20, red)

	region := &browsernode.BoundingBox{X: 4.4, Y: 5.5, Width: 6.2, Height: 7.1}
	if _, err := store.Put("r", 0, raw, []*browsernode.BoundingBox{region}); err != nil {
		t.Fatalf("Put: %v", err)
	}

	onDisk, err := os.ReadFile(filepath.Join(dir, "run_r", "step0.png"))
	if err != nil {
		t.Fatalf("读落盘文件: %v", err)
	}
	img := decodePNG(t, onDisk)

	for _, p := range []image.Point{{X: 4, Y: 5}, {X: 10, Y: 12}, {X: 7, Y: 8}} {
		r, g, b, _ := img.At(p.X, p.Y).RGBA()
		if r|g|b != 0 {
			t.Errorf("region 内像素 (%d,%d) 应为纯黑, got rgb=(%d,%d,%d)", p.X, p.Y, r, g, b)
		}
	}
	for _, p := range []image.Point{{X: 3, Y: 5}, {X: 11, Y: 5}, {X: 4, Y: 4}, {X: 4, Y: 13}, {X: 0, Y: 0}, {X: 19, Y: 19}} {
		r, _, _, _ := img.At(p.X, p.Y).RGBA()
		if r == 0 {
			t.Errorf("region 外像素 (%d,%d) 不应被遮罩", p.X, p.Y)
		}
	}
}

// I-5 否定用例：png 无法解码且需遮罩 → 必须失败，且失败路径不留落盘文件。
func TestArtifactUndecodableWithMasksFails(t *testing.T) {
	dir := t.TempDir()
	store := NewArtifactStore(dir)

	_, err := store.Put("r", 1, []byte("not-a-png"), []*browsernode.BoundingBox{{X: 0, Y: 0, Width: 1, Height: 1}})
	if err == nil {
		t.Fatal("无法解码且需遮罩时必须返回错误，不得裸落盘")
	}
	if _, statErr := os.Stat(filepath.Join(dir, "run_r", "step1.png")); !os.IsNotExist(statErr) {
		t.Fatal("遮罩失败路径不得留下落盘文件")
	}
}

// runID 文件名安全校验与 stepIdx 下界。
func TestArtifactRejectsUnsafeRunIDAndStep(t *testing.T) {
	store := NewArtifactStore(t.TempDir())
	raw := makeSolidPNG(t, 2, 2, color.White)

	for _, id := range []string{"", ".", "..", "a/b", `a\b`, "a b", "../x", "a\x00b"} {
		if _, err := store.Put(id, 0, raw, nil); err == nil {
			t.Errorf("runID %q 应被拒绝", id)
		}
	}
	if _, err := store.Put("ok", -1, raw, nil); err == nil {
		t.Error("负 stepIdx 应被拒绝")
	}
}

// Get 侧非法 URI / 路径穿越全部拒绝。
func TestArtifactGetRejectsBadURIs(t *testing.T) {
	store := NewArtifactStore(t.TempDir())
	bad := []string{
		"",
		"http://run_a/step0.png",
		"artifact://step0.png",
		"artifact://run_a/step0.png/extra",
		"artifact://run_../step0.png",
		"artifact://run_a/../step0.png",
		"artifact://run_a/step.png",
		"artifact://run_a/stepX.png",
		"artifact://run_a/step0.jpg",
		"artifact://a/step0.png",
		"artifact://run_missing/step0.png", // 形态合法但文件不存在
	}
	for _, uri := range bad {
		if _, err := store.Get(uri); err == nil {
			t.Errorf("Get(%q) 应返回错误", uri)
		}
	}
}
