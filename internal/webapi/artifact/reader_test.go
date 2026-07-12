package artifact

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
)

var pngBytes = []byte("\x89PNG\r\n\x1a\ncontrolled-payload")

func writePNG(t *testing.T, root, runID, name string, content []byte) string {
	t.Helper()
	dir := filepath.Join(root, "run_"+runID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func newReader(t *testing.T, root string) *FSReader {
	t.Helper()
	reader, err := NewFSReader(root)
	if err != nil {
		t.Fatal(err)
	}
	return reader
}

func TestOpenReturnsControlledStreamAndContentETag(t *testing.T) {
	root := t.TempDir()
	writePNG(t, root, "r1", "step3.png", pngBytes)
	reader := newReader(t, root)
	got, err := reader.Open(context.Background(), "r1", "artifact://run_r1/step3.png")
	if err != nil {
		t.Fatal(err)
	}
	defer got.Body.Close()
	data, err := io.ReadAll(got.Body)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(pngBytes)
	wantETag := `"` + hex.EncodeToString(sum[:]) + `"`
	if string(data) != string(pngBytes) || got.Ref != "artifact://run_r1/step3.png" || got.Name != "step3.png" || got.ContentType != "image/png" || got.Size != int64(len(pngBytes)) || got.ETag != wantETag {
		t.Fatalf("unexpected artifact: %+v data=%q", got, data)
	}
}

func TestDescriptorReturnsRelativeLinksWithoutOpeningFile(t *testing.T) {
	descriptor, err := Descriptor("r1", "artifact://run_r1/step3.png")
	if err != nil {
		t.Fatal(err)
	}
	if descriptor.Name != "step3.png" || descriptor.ContentType != "image/png" || !descriptor.Previewable || descriptor.PreviewURL != "/api/v1/runs/r1/artifacts/step3.png?disposition=inline" || descriptor.DownloadURL != "/api/v1/runs/r1/artifacts/step3.png?disposition=attachment" {
		t.Fatalf("descriptor=%+v", descriptor)
	}
	if _, err := Descriptor("r2", "artifact://run_r1/step3.png"); err == nil {
		t.Fatal("cross-run descriptor accepted")
	}
}

func TestIsVerifiedPNGRequiresUnchangedFSReaderProjection(t *testing.T) {
	root := t.TempDir()
	writePNG(t, root, "r1", "step1.png", pngBytes)
	reader := newReader(t, root)
	got, err := reader.Open(context.Background(), "r1", "artifact://run_r1/step1.png")
	if err != nil {
		t.Fatal(err)
	}
	defer got.Body.Close()
	if !IsVerifiedPNG(got) {
		t.Fatal("FSReader PNG was not recognized as verified")
	}

	copy := *got
	copy.Name = "step2.png"
	if IsVerifiedPNG(&copy) {
		t.Fatal("mutated FSReader projection was recognized as verified")
	}
	fake := &webapi.Artifact{
		Ref:         got.Ref,
		Name:        got.Name,
		ContentType: got.ContentType,
		Size:        got.Size,
		Body:        io.NopCloser(strings.NewReader(string(pngBytes))),
	}
	if IsVerifiedPNG(fake) {
		t.Fatal("metadata-only PNG was recognized as verified")
	}
}

func TestOpenRejectsTraversalCrossRunAndUnknownExtensions(t *testing.T) {
	root := t.TempDir()
	writePNG(t, root, "r1", "step1.png", pngBytes)
	reader := newReader(t, root)
	cases := []struct {
		name string
		run  string
		ref  string
		kind ErrorKind
	}{
		{"parent traversal", "r1", "artifact://run_r1/../../vault.db", InvalidRef},
		{"absolute path", "r1", "artifact:///etc/passwd", InvalidRef},
		{"backslash", "r1", `artifact://run_r1/..\\vault.db`, InvalidRef},
		{"single encoded", "r1", "artifact://run_r1/%2e%2e%2fvault.db", InvalidRef},
		{"double encoded", "r1", "artifact://run_r1/%252e%252e%252fvault.db", InvalidRef},
		{"query", "r1", "artifact://run_r1/step1.png?path=/etc/passwd", InvalidRef},
		{"cross run", "r2", "artifact://run_r1/step1.png", Forbidden},
		{"unknown extension", "r1", "artifact://run_r1/step1.svg", InvalidRef},
		{"unexpected png name", "r1", "artifact://run_r1/report.png", InvalidRef},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := reader.Open(context.Background(), tc.run, tc.ref)
			kind, ok := KindOf(err)
			if !ok || kind != tc.kind {
				t.Fatalf("kind=%q ok=%v err=%v", kind, ok, err)
			}
			if strings.Contains(err.Error(), root) {
				t.Fatalf("error leaked root: %v", err)
			}
		})
	}
}

func TestOpenRejectsSymlinkAndMIMEMismatch(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	outsideFile := writePNG(t, outside, "outside", "step1.png", pngBytes)
	if err := os.Mkdir(filepath.Join(root, "run_r1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(root, "run_r1", "step1.png")); err != nil {
		t.Fatal(err)
	}
	reader := newReader(t, root)
	_, err := reader.Open(context.Background(), "r1", "artifact://run_r1/step1.png")
	if kind, ok := KindOf(err); !ok || kind != Forbidden {
		t.Fatalf("symlink kind=%q ok=%v err=%v", kind, ok, err)
	}

	if err := os.Remove(filepath.Join(root, "run_r1", "step1.png")); err != nil {
		t.Fatal(err)
	}
	writePNG(t, root, "r1", "step1.png", []byte("not a png"))
	_, err = reader.Open(context.Background(), "r1", "artifact://run_r1/step1.png")
	if kind, ok := KindOf(err); !ok || kind != NotPreviewable {
		t.Fatalf("mime mismatch kind=%q ok=%v err=%v", kind, ok, err)
	}

	if err := os.RemoveAll(filepath.Join(root, "run_r1")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "run_outside"), filepath.Join(root, "run_r1")); err != nil {
		t.Fatal(err)
	}
	_, err = reader.Open(context.Background(), "r1", "artifact://run_r1/step1.png")
	if kind, ok := KindOf(err); !ok || kind != Forbidden {
		t.Fatalf("directory symlink kind=%q ok=%v err=%v", kind, ok, err)
	}
}

func TestOpenReportsCleanedReferenceWithoutHostPath(t *testing.T) {
	root := t.TempDir()
	reader := newReader(t, root)
	_, err := reader.Open(context.Background(), "r1", "artifact://run_r1/step9.png")
	if kind, ok := KindOf(err); !ok || kind != NotFound {
		t.Fatalf("kind=%q ok=%v err=%v", kind, ok, err)
	}
	if strings.Contains(err.Error(), root) {
		t.Fatalf("error leaked root: %v", err)
	}
}

func TestValidateDetectsReplacementAfterOpen(t *testing.T) {
	root := t.TempDir()
	path := writePNG(t, root, "r1", "step1.png", pngBytes)
	got, err := newReader(t, root).Open(context.Background(), "r1", "artifact://run_r1/step1.png")
	if err != nil {
		t.Fatal(err)
	}
	defer got.Body.Close()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	writePNG(t, root, "r1", "step1.png", pngBytes)
	validator, ok := got.Body.(interface{ Validate() error })
	if !ok {
		t.Fatal("body does not expose revalidation")
	}
	err = validator.Validate()
	if kind, ok := KindOf(err); !ok || kind != Forbidden {
		t.Fatalf("replacement kind=%q ok=%v err=%v", kind, ok, err)
	}
}

func TestOpenHonorsCanceledContext(t *testing.T) {
	root := t.TempDir()
	writePNG(t, root, "r1", "step1.png", pngBytes)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := newReader(t, root).Open(ctx, "r1", "artifact://run_r1/step1.png")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
}
