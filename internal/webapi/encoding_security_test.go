package webapi

import (
	"bytes"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func multipartRequest(t *testing.T, files []struct{ name, content string }) *http.Request {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for _, file := range files {
		part, err := writer.CreateFormFile("file", file.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write([]byte(file.content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/batches", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	return req
}

func uploadOptions(dir string, max int64) MultipartOptions {
	return MultipartOptions{
		TempDir: dir, FieldName: "file", MaxBytes: max, MaxFiles: 1, Timeout: time.Second,
		AllowedFormats: map[string][]string{".csv": {"text/plain", "text/csv"}, ".xlsx": {"application/zip"}},
	}
}

func TestReceiveMultipartFileStreamsToRandomTempAndCleans(t *testing.T) {
	dir := t.TempDir()
	req := multipartRequest(t, []struct{ name, content string }{{"orders.csv", "id,name\n1,A\n"}})
	upload, err := ReceiveMultipartFile(httptest.NewRecorder(), req, uploadOptions(dir, 1024))
	if err != nil {
		t.Fatal(err)
	}
	if upload.Size == 0 || upload.Format != "csv" || filepath.Dir(upload.Path) != dir || filepath.Base(upload.Path) == "orders.csv" {
		t.Fatalf("upload=%#v", upload)
	}
	info, err := os.Stat(upload.Path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("stat=%#v err=%v", info, err)
	}
	if err := upload.Cleanup(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(upload.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("temporary file remains: %v", err)
	}
}

func TestReceiveMultipartFileNegativeMatrixLeavesNoTempFiles(t *testing.T) {
	tests := []struct {
		name  string
		files []struct{ name, content string }
		max   int64
	}{
		{name: "oversize", files: []struct{ name, content string }{{"orders.csv", strings.Repeat("x", 64)}}, max: 4},
		{name: "unsupported extension", files: []struct{ name, content string }{{"orders.exe", "MZ"}}, max: 1024},
		{name: "malicious unix filename", files: []struct{ name, content string }{{"../orders.csv", "id\n1\n"}}, max: 1024},
		{name: "malicious windows filename", files: []struct{ name, content string }{{`..\\orders.csv`, "id\n1\n"}}, max: 1024},
		{name: "too many files", files: []struct{ name, content string }{{"one.csv", "id\n1\n"}, {"two.csv", "id\n2\n"}}, max: 1024},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			req := multipartRequest(t, tc.files)
			if _, err := ReceiveMultipartFile(httptest.NewRecorder(), req, uploadOptions(dir, tc.max)); err == nil {
				t.Fatal("expected upload rejection")
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("temporary files leaked: %#v", entries)
			}
		})
	}
}

func TestMapErrorNeverExposesUnknownError(t *testing.T) {
	status, apiErr := MapError(errors.New("SQL postgres://user:password@db /Users/private/db"))
	if status != http.StatusInternalServerError || apiErr.Code != CodeInternal || apiErr.Message != "internal error" {
		t.Fatalf("status=%d error=%#v", status, apiErr)
	}
}
