package reportstore

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WW-AI-Lab/Agent-RPA/internal/webapi"
)

func reportConfig() webapi.Config {
	cfg := webapi.DefaultConfig()
	cfg.UploadLimit = 1 << 20
	cfg.ReportTotalLimit = 4 << 20
	cfg.ReportCleanupLimit = 16
	return cfg
}

func TestStoreCSVAndXLSXRoundTripAcrossRestart(t *testing.T) {
	dataRoot := t.TempDir()
	cfg := reportConfig()
	store, err := New(dataRoot, cfg)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name        string
		format      webapi.ValidationReportFormat
		contentType string
		body        []byte
	}{
		{name: "csv", format: webapi.ValidationReportCSV, contentType: "text/csv; charset=utf-8", body: []byte("query,_row_id\n[redacted],row-1\n")},
		{name: "xlsx", format: webapi.ValidationReportXLSX, contentType: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", body: append([]byte("PK\x03\x04"), bytes.Repeat([]byte{0x2a}, 128)...)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			meta, err := store.Put(context.Background(), webapi.ValidationReportInput{Format: tc.format, ContentType: tc.contentType, Body: tc.body})
			if err != nil {
				t.Fatal(err)
			}
			if !reportIDPattern.MatchString(meta.ReportID) || meta.Size != int64(len(tc.body)) || meta.ETag == "" || strings.Contains(meta.Name, dataRoot) {
				t.Fatalf("unsafe or incomplete metadata: %+v", meta)
			}
			restarted, err := New(dataRoot, cfg)
			if err != nil {
				t.Fatal(err)
			}
			artifact, err := restarted.Open(context.Background(), meta.ReportID)
			if err != nil {
				t.Fatal(err)
			}
			got, err := io.ReadAll(artifact.Body)
			if closeErr := artifact.Body.Close(); err == nil {
				err = closeErr
			}
			if err != nil || !bytes.Equal(got, tc.body) {
				t.Fatalf("round trip got=%x err=%v", got, err)
			}
		})
	}
}

func TestStorePrivateAtomicAndCancelledPutLeavesNoFiles(t *testing.T) {
	dataRoot := t.TempDir()
	store, err := New(dataRoot, reportConfig())
	if err != nil {
		t.Fatal(err)
	}
	rootInfo, err := os.Stat(store.root)
	if err != nil || rootInfo.Mode().Perm() != 0o700 {
		t.Fatalf("root mode=%v err=%v", rootInfo.Mode(), err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = store.Put(ctx, webapi.ValidationReportInput{Format: webapi.ValidationReportCSV, ContentType: "text/csv", Body: bytes.Repeat([]byte("x"), 128<<10)})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Put err=%v", err)
	}
	entries, err := os.ReadDir(store.root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("cancelled Put left entries=%v err=%v", entries, err)
	}
	meta, err := store.Put(context.Background(), webapi.ValidationReportInput{Format: webapi.ValidationReportCSV, ContentType: "text/csv", Body: []byte("a,b\n1,2\n")})
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(store.root, meta.ReportID))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("report mode=%v err=%v", info.Mode(), err)
	}
	entries, err = os.ReadDir(store.root)
	if err != nil || len(entries) != 1 || strings.HasPrefix(entries[0].Name(), tempPrefix) {
		t.Fatalf("atomic final entries=%v err=%v", entries, err)
	}
}

func TestStoreTTLAndBoundedStartupCleanup(t *testing.T) {
	now := time.Date(2026, 7, 12, 10, 0, 0, 0, time.UTC)
	cfg := reportConfig()
	cfg.ReportTTL = time.Hour
	cfg.ReportCleanupLimit = 1
	store, err := newStore(t.TempDir(), cfg, func() time.Time { return now }, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	meta, err := store.Put(context.Background(), webapi.ValidationReportInput{Format: webapi.ValidationReportCSV, ContentType: "text/csv", Body: []byte("expired")})
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Hour)
	if _, err := store.Open(context.Background(), meta.ReportID); !errors.Is(err, ErrReportNotFound) {
		t.Fatalf("expired Open err=%v", err)
	}

	old := now.Add(-2 * time.Hour)
	for i := 0; i < 3; i++ {
		name := "vr1." + strings.Repeat(string(rune('a'+i)), 32) + "." + strings.Repeat(string(rune('a'+i)), 16) + ".csv"
		path := filepath.Join(store.root, name)
		if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := newStore(filepath.Clean(filepath.Join(store.root, "..", "..", "..")), cfg, func() time.Time { return now }, rand.Reader); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(store.root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("startup cleanup removed %d entries, want exactly one", 3-len(entries))
	}
}

func TestStoreCapacityAndSingleFileLimits(t *testing.T) {
	cfg := reportConfig()
	cfg.UploadLimit = 8
	cfg.ReportTotalLimit = 10
	cfg.ReportCleanupLimit = 1
	store, err := New(t.TempDir(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	first, err := store.Put(context.Background(), webapi.ValidationReportInput{Format: webapi.ValidationReportCSV, ContentType: "text/csv", Body: []byte("123456")})
	if err != nil {
		t.Fatal(err)
	}
	secondBody := []byte("abcdef")
	second, err := store.Put(context.Background(), webapi.ValidationReportInput{Format: webapi.ValidationReportCSV, ContentType: "text/csv", Body: secondBody})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Open(context.Background(), first.ReportID); !errors.Is(err, ErrReportNotFound) {
		t.Fatalf("capacity did not evict oldest report: %v", err)
	}
	artifact, err := store.Open(context.Background(), second.ReportID)
	if err != nil {
		t.Fatal(err)
	}
	_ = artifact.Body.Close()
	if _, err := store.Put(context.Background(), webapi.ValidationReportInput{Format: webapi.ValidationReportCSV, ContentType: "text/csv", Body: []byte("123456789")}); !errors.Is(err, ErrReportUnavailable) {
		t.Fatalf("oversize Put err=%v", err)
	}
	entries, err := os.ReadDir(store.root)
	if err != nil || len(entries) != 1 {
		t.Fatalf("oversize Put left artifact/temp entries=%v err=%v", entries, err)
	}
}

func TestStoreRejectsMaliciousIDsAndTamperingWithoutPathLeak(t *testing.T) {
	dataRoot := t.TempDir()
	store, err := New(dataRoot, reportConfig())
	if err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(dataRoot, "sentinel")
	if err := os.WriteFile(sentinel, []byte("do-not-read"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"", "../sentinel", "..%2fsentinel", "%252e%252e", "vr1.short.deadbeef.csv", "vr1." + strings.Repeat("a", 32) + "." + strings.Repeat("b", 16) + ".json"} {
		if _, err := store.Open(context.Background(), id); !errors.Is(err, ErrInvalidReportID) || strings.Contains(err.Error(), dataRoot) {
			t.Fatalf("id=%q err=%v", id, err)
		}
	}
	meta, err := store.Put(context.Background(), webapi.ValidationReportInput{Format: webapi.ValidationReportCSV, ContentType: "text/csv", Body: []byte("safe")})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store.root, meta.ReportID), []byte("evil"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Open(context.Background(), meta.ReportID); !errors.Is(err, ErrReportNotFound) || strings.Contains(err.Error(), dataRoot) {
		t.Fatalf("tampered Open err=%v", err)
	}
	got, err := os.ReadFile(sentinel)
	if err != nil || string(got) != "do-not-read" {
		t.Fatalf("sentinel changed/read failure got=%q err=%v", got, err)
	}
}

func TestStoreConcurrentPutUsesUniqueIDsAndExactBodies(t *testing.T) {
	cfg := reportConfig()
	cfg.ReportTotalLimit = 16 << 20
	store, err := New(t.TempDir(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	const count = 24
	ids := make(chan string, count)
	errs := make(chan error, count)
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			body := []byte(strings.Repeat(string(rune('a'+i%26)), i+1))
			meta, err := store.Put(context.Background(), webapi.ValidationReportInput{Format: webapi.ValidationReportCSV, ContentType: "text/csv", Body: body})
			if err != nil {
				errs <- err
				return
			}
			artifact, err := store.Open(context.Background(), meta.ReportID)
			if err != nil {
				errs <- err
				return
			}
			got, err := io.ReadAll(artifact.Body)
			_ = artifact.Body.Close()
			if err != nil || !bytes.Equal(got, body) {
				errs <- errors.New("concurrent report body mismatch")
				return
			}
			ids <- meta.ReportID
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	close(ids)
	seen := make(map[string]bool, count)
	for id := range ids {
		if seen[id] {
			t.Fatalf("duplicate report id %q", id)
		}
		seen[id] = true
	}
	if len(seen) != count {
		t.Fatalf("unique ids=%d want=%d", len(seen), count)
	}
}

func TestStoreRandomCollisionDoesNotOverwriteExistingReport(t *testing.T) {
	cfg := reportConfig()
	randomA := bytes.Repeat([]byte{0x11}, 16)
	randomB := bytes.Repeat([]byte{0x22}, 16)
	randomStream := bytes.NewReader(append(append(append([]byte(nil), randomA...), randomA...), randomB...))
	store, err := newStore(t.TempDir(), cfg, time.Now, randomStream)
	if err != nil {
		t.Fatal(err)
	}
	firstBody := []byte("first")
	first, err := store.Put(context.Background(), webapi.ValidationReportInput{Format: webapi.ValidationReportCSV, ContentType: "text/csv", Body: firstBody})
	if err != nil {
		t.Fatal(err)
	}
	second, err := store.Put(context.Background(), webapi.ValidationReportInput{Format: webapi.ValidationReportCSV, ContentType: "text/csv", Body: firstBody})
	if err != nil {
		t.Fatal(err)
	}
	if first.ReportID == second.ReportID {
		t.Fatalf("collision reused report ID %q", first.ReportID)
	}
	artifact, err := store.Open(context.Background(), first.ReportID)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(artifact.Body)
	_ = artifact.Body.Close()
	if err != nil || !bytes.Equal(got, firstBody) {
		t.Fatalf("existing report overwritten got=%q err=%v", got, err)
	}
}
