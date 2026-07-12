// artifact_object_test.go 覆盖对象存储 artifact 后端（service-mode 任务
// 4.2/4.3，spec service-mode「artifacts 演进为对象存储（URI 契约不变）」
// 三个 scenario 与 design D5 / I-5）。
//
// 诚实性声明：除 TestObjectArtifactRealS3RoundTrip 跑在真实 minio（经
// PRAXIS_TEST_S3_* 环境变量注入，未设置时 t.Skip）外，其余用例用测试内
// 定义的内存 fake backend——它们验证的是 objectArtifactStore 的 URI 契约
// 与遮罩语义，不构成真实 S3 验收。
package sensing

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"os"
	"strings"
	"testing"
	"time"

	browsernode "github.com/WW-AI-Lab/Agent-RPA/api/proto"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// memObjectBackend 是 objectBackend 的内存 fake（仅测试用）。
type memObjectBackend struct {
	objects map[string][]byte
}

func newMemObjectBackend() *memObjectBackend {
	return &memObjectBackend{objects: map[string][]byte{}}
}

func (b *memObjectBackend) putObject(key string, data []byte) error {
	cp := make([]byte, len(data))
	copy(cp, data)
	b.objects[key] = cp
	return nil
}

func (b *memObjectBackend) getObject(key string) ([]byte, error) {
	data, ok := b.objects[key]
	if !ok {
		return nil, fmt.Errorf("object %q not found", key)
	}
	return data, nil
}

// TestArtifactURIAcrossBackendsRoundTrip 覆盖 scenario「对象存储后端保持
// URI 契约」：对象后端 Put 返回的 URI 形态逐字正确、可按 URI 回读同字节；
// 且与本地文件后端对同一 (runID, stepIdx) 产出的 URI 字符串逐字相同——
// 同一 URI 规则跨后端成立，按该 URI 从任一后端都能回读到同一图像。
func TestArtifactURIAcrossBackendsRoundTrip(t *testing.T) {
	backend := newMemObjectBackend()
	object := &objectArtifactStore{backend: backend}
	local := NewArtifactStore(t.TempDir())
	raw := makeSolidPNG(t, 8, 6, color.RGBA{R: 200, G: 30, B: 40, A: 255})

	objURI, err := object.Put("run-1", 3, raw, nil)
	if err != nil {
		t.Fatalf("object Put: %v", err)
	}
	if want := "artifact://run_run-1/step3.png"; objURI != want {
		t.Fatalf("object uri = %q, want %q", objURI, want)
	}

	localURI, err := local.Put("run-1", 3, raw, nil)
	if err != nil {
		t.Fatalf("local Put: %v", err)
	}
	if localURI != objURI {
		t.Fatalf("URI 契约跨后端不一致：local=%q object=%q", localURI, objURI)
	}

	// 同一 URI 从两个后端回读到同一字节（无遮罩时原样往返）。
	fromObject, err := object.Get(objURI)
	if err != nil {
		t.Fatalf("object Get: %v", err)
	}
	fromLocal, err := local.Get(objURI)
	if err != nil {
		t.Fatalf("local Get: %v", err)
	}
	if !bytes.Equal(fromObject, raw) || !bytes.Equal(fromLocal, raw) {
		t.Error("跨后端按同一 URI 回读的字节与写入不一致")
	}
}

// Scenario「遮罩在对象存储后端一致生效」：直接读 fake backend 中的对象
// 字节断言遮罩已在上传前完成——region 内像素纯黑、region 外保持原色
// （断言手法与 artifact_test.go 的本地后端用例一致）。
func TestObjectArtifactMaskAppliedBeforeUpload(t *testing.T) {
	backend := newMemObjectBackend()
	object := &objectArtifactStore{backend: backend}
	red := color.RGBA{R: 255, A: 255}
	raw := makeSolidPNG(t, 20, 20, red)

	region := &browsernode.BoundingBox{X: 4.4, Y: 5.5, Width: 6.2, Height: 7.1}
	if _, err := object.Put("r", 0, raw, []*browsernode.BoundingBox{region}); err != nil {
		t.Fatalf("Put: %v", err)
	}

	stored, ok := backend.objects["run_r/step0.png"]
	if !ok {
		t.Fatalf("对象 key run_r/step0.png 不存在，got keys %v", backend.objects)
	}
	img := decodePNG(t, stored)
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

// I-5 否定用例：png 无法解码且需遮罩 → 必须失败，且失败路径不产生任何对象
// （对象存储中绝不出现未遮罩的凭据像素）。
func TestObjectArtifactMaskFailureUploadsNothing(t *testing.T) {
	backend := newMemObjectBackend()
	object := &objectArtifactStore{backend: backend}

	_, err := object.Put("r", 1, []byte("not-a-png"), []*browsernode.BoundingBox{{X: 0, Y: 0, Width: 1, Height: 1}})
	if err == nil {
		t.Fatal("无法解码且需遮罩时必须返回错误，不得裸上传")
	}
	if len(backend.objects) != 0 {
		t.Fatalf("遮罩失败路径不得产生任何对象，got %v", backend.objects)
	}
}

// runID / URI 安全校验与本地后端逐字一致（复用同一未导出校验实现）。
func TestObjectArtifactRejectsUnsafeRunIDAndBadURIs(t *testing.T) {
	object := &objectArtifactStore{backend: newMemObjectBackend()}
	raw := makeSolidPNG(t, 2, 2, color.White)

	for _, id := range []string{"", ".", "..", "a/b", `a\b`, "a b", "../x", "a\x00b"} {
		if _, err := object.Put(id, 0, raw, nil); err == nil {
			t.Errorf("runID %q 应被拒绝", id)
		}
	}
	if _, err := object.Put("ok", -1, raw, nil); err == nil {
		t.Error("负 stepIdx 应被拒绝")
	}
	for _, uri := range []string{
		"", "http://run_a/step0.png", "artifact://step0.png",
		"artifact://run_a/step0.png/extra", "artifact://run_../step0.png",
		"artifact://run_a/../step0.png", "artifact://run_a/stepX.png",
		"artifact://run_a/step0.jpg", "artifact://run_missing/step0.png",
	} {
		if _, err := object.Get(uri); err == nil {
			t.Errorf("Get(%q) 应返回错误", uri)
		}
	}
}

// Scenario「缺省仍本地文件」的冒烟半边：既有 NewArtifactStore 构造与
// Put/Get 行为未被本 change 触碰（完整行为已由 artifact_test.go 覆盖）。
func TestArtifactDefaultLocalBackendUnchanged(t *testing.T) {
	local := NewArtifactStore(t.TempDir())
	raw := makeSolidPNG(t, 4, 4, color.White)

	uri, err := local.Put("smoke", 0, raw, nil)
	if err != nil {
		t.Fatalf("local Put: %v", err)
	}
	if want := "artifact://run_smoke/step0.png"; uri != want {
		t.Fatalf("local uri = %q, want %q", uri, want)
	}
	got, err := local.Get(uri)
	if err != nil {
		t.Fatalf("local Get: %v", err)
	}
	if !bytes.Equal(got, raw) {
		t.Error("本地后端回读字节与写入不一致")
	}
}

// TestObjectArtifactRealS3RoundTrip 是真实 S3 兼容后端（minio）的集成用例：
// 经 NewObjectArtifactStore 构造的真实 minio 客户端完成带遮罩的 Put/Get
// 往返，并做 I-5 否定断言（URI 与错误信息不含凭据）。
func TestObjectArtifactRealS3RoundTrip(t *testing.T) {
	endpoint := os.Getenv("PRAXIS_TEST_S3_ENDPOINT")
	accessKey := os.Getenv("PRAXIS_TEST_S3_ACCESS_KEY")
	secretKey := os.Getenv("PRAXIS_TEST_S3_SECRET_KEY")
	bucket := os.Getenv("PRAXIS_TEST_S3_BUCKET")
	if endpoint == "" || accessKey == "" || secretKey == "" || bucket == "" {
		t.Skip("未设置 PRAXIS_TEST_S3_ENDPOINT/ACCESS_KEY/SECRET_KEY/BUCKET，跳过真实 minio 用例。本地启动方式：\n" +
			`  docker run -d --rm -p 19000:9000 -e MINIO_ROOT_USER=praxis -e MINIO_ROOT_PASSWORD=praxis-secret --name praxis-minio-test minio/minio server /data` + "\n" +
			`  export PRAXIS_TEST_S3_ENDPOINT=127.0.0.1:19000 PRAXIS_TEST_S3_ACCESS_KEY=praxis PRAXIS_TEST_S3_SECRET_KEY=praxis-secret PRAXIS_TEST_S3_BUCKET=praxis-artifacts`)
	}

	// bucket 准备走测试自持的 minio 客户端（bucket 生命周期归部署，
	// 不属于 ArtifactStore 接口职责）。
	admin, err := minio.New(endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(accessKey, secretKey, ""),
		Secure: false,
	})
	if err != nil {
		t.Fatalf("minio admin client: %v", err)
	}
	ctx := context.Background()
	exists, err := admin.BucketExists(ctx, bucket)
	if err != nil {
		t.Fatalf("BucketExists: %v", err)
	}
	if !exists {
		if err := admin.MakeBucket(ctx, bucket, minio.MakeBucketOptions{}); err != nil {
			t.Fatalf("MakeBucket: %v", err)
		}
	}

	store, err := NewObjectArtifactStore(endpoint, "", bucket, accessKey, secretKey, false)
	if err != nil {
		t.Fatalf("NewObjectArtifactStore: %v", err)
	}

	runID := fmt.Sprintf("it-%d", time.Now().UnixNano())
	red := color.RGBA{R: 255, A: 255}
	raw := makeSolidPNG(t, 20, 20, red)
	region := &browsernode.BoundingBox{X: 4.4, Y: 5.5, Width: 6.2, Height: 7.1}

	uri, err := store.Put(runID, 0, raw, []*browsernode.BoundingBox{region})
	if err != nil {
		t.Fatalf("Put: %v", err)
	}
	if want := "artifact://run_" + runID + "/step0.png"; uri != want {
		t.Fatalf("uri = %q, want %q", uri, want)
	}
	// I-5 否定断言：URI 不含凭据。
	if strings.Contains(uri, accessKey) || strings.Contains(uri, secretKey) {
		t.Fatalf("URI 泄漏凭据: %q", uri)
	}

	got, err := store.Get(uri)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	img := decodePNG(t, got)
	for _, p := range []image.Point{{X: 4, Y: 5}, {X: 10, Y: 12}} {
		r, g, b, _ := img.At(p.X, p.Y).RGBA()
		if r|g|b != 0 {
			t.Errorf("region 内像素 (%d,%d) 应为纯黑, got rgb=(%d,%d,%d)", p.X, p.Y, r, g, b)
		}
	}
	if r, _, _, _ := img.At(0, 0).RGBA(); r == 0 {
		t.Error("region 外像素 (0,0) 不应被遮罩")
	}

	// I-5 否定断言：回读失败的错误信息不含凭据。
	_, err = store.Get("artifact://run_" + runID + "/step99.png")
	if err == nil {
		t.Fatal("Get(不存在对象) 应返回错误")
	}
	if msg := err.Error(); strings.Contains(msg, secretKey) || strings.Contains(msg, accessKey) {
		t.Fatalf("错误信息泄漏凭据: %q", msg)
	}
}
