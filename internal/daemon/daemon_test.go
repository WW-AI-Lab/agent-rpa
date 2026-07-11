package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// fakeComponent 把 Start/Stop 事件写入共享 recorder，用于断言调用顺序。
type fakeComponent struct {
	name     string
	startErr error
	stopErr  error
	// stopBlock 非 nil 时 Stop 阻塞到通道关闭且无视 ctx，模拟"不守规矩"的组件。
	stopBlock chan struct{}
	rec       *eventRecorder
}

type eventRecorder struct {
	mu     sync.Mutex
	events []string
}

func (r *eventRecorder) add(e string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
}

func (r *eventRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.events...)
}

func (c *fakeComponent) Name() string { return c.name }

func (c *fakeComponent) Start(context.Context) error {
	if c.startErr != nil {
		return c.startErr
	}
	c.rec.add("start:" + c.name)
	return nil
}

func (c *fakeComponent) Stop(context.Context) error {
	if c.stopBlock != nil {
		<-c.stopBlock
	}
	if c.stopErr != nil {
		return c.stopErr
	}
	c.rec.add("stop:" + c.name)
	return nil
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func assertEvents(t *testing.T, got, want []string) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
}

func TestRegistryStartOrder(t *testing.T) {
	rec := &eventRecorder{}
	reg := NewRegistry(discardLogger())
	for _, n := range []string{"a", "b", "c"} {
		if err := reg.Register(&fakeComponent{name: n, rec: rec}); err != nil {
			t.Fatal(err)
		}
	}
	if err := reg.StartAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertEvents(t, rec.snapshot(), []string{"start:a", "start:b", "start:c"})
}

func TestRegistryStopReverseOrder(t *testing.T) {
	rec := &eventRecorder{}
	reg := NewRegistry(discardLogger())
	for _, n := range []string{"a", "b", "c"} {
		if err := reg.Register(&fakeComponent{name: n, rec: rec}); err != nil {
			t.Fatal(err)
		}
	}
	if err := reg.StartAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := reg.StopAll(context.Background()); err != nil {
		t.Fatal(err)
	}
	assertEvents(t, rec.snapshot(), []string{
		"start:a", "start:b", "start:c",
		"stop:c", "stop:b", "stop:a",
	})
}

func TestRegistryStartFailureRollback(t *testing.T) {
	rec := &eventRecorder{}
	reg := NewRegistry(discardLogger())
	boom := errors.New("boom")
	comps := []*fakeComponent{
		{name: "a", rec: rec},
		{name: "b", rec: rec},
		{name: "c", startErr: boom, rec: rec},
	}
	for _, c := range comps {
		if err := reg.Register(c); err != nil {
			t.Fatal(err)
		}
	}
	err := reg.StartAll(context.Background())
	if !errors.Is(err, boom) {
		t.Fatalf("StartAll error = %v, want wrapping %v", err, boom)
	}
	assertEvents(t, rec.snapshot(), []string{"start:a", "start:b", "stop:b", "stop:a"})
}

func newTestDaemon(t *testing.T, reg *Registry, timeout time.Duration) *Daemon {
	t.Helper()
	srv := NewServer("127.0.0.1:0", StatusInfo{Version: "test"}, reg, discardLogger())
	return New(reg, srv, discardLogger(), timeout)
}

// waitReady 轮询 healthz 直到 daemon 就绪，避免测试对时序做假设。
func waitReady(t *testing.T, d *Daemon) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get("http://" + d.server.Addr() + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("daemon did not become ready in time")
}

func TestDaemonGracefulShutdownOnSignal(t *testing.T) {
	rec := &eventRecorder{}
	reg := NewRegistry(discardLogger())
	for _, n := range []string{"a", "b"} {
		if err := reg.Register(&fakeComponent{name: n, rec: rec}); err != nil {
			t.Fatal(err)
		}
	}
	d := newTestDaemon(t, reg, time.Second)

	sigs := make(chan os.Signal, 2)
	errCh := make(chan error, 1)
	go func() { errCh <- d.RunWithSignals(context.Background(), sigs) }()

	waitReady(t, d)
	sigs <- syscall.SIGTERM

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("RunWithSignals = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("daemon did not exit after signal")
	}
	assertEvents(t, rec.snapshot(), []string{"start:a", "start:b", "stop:b", "stop:a"})
}

func TestDaemonStopTimeout(t *testing.T) {
	rec := &eventRecorder{}
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })

	reg := NewRegistry(discardLogger())
	if err := reg.Register(&fakeComponent{name: "hang", stopBlock: block, rec: rec}); err != nil {
		t.Fatal(err)
	}
	d := newTestDaemon(t, reg, 50*time.Millisecond)

	sigs := make(chan os.Signal, 2)
	errCh := make(chan error, 1)
	go func() { errCh <- d.RunWithSignals(context.Background(), sigs) }()

	waitReady(t, d)
	sigs <- syscall.SIGTERM

	select {
	case err := <-errCh:
		if !errors.Is(err, ErrShutdownTimeout) {
			t.Fatalf("RunWithSignals = %v, want ErrShutdownTimeout", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("daemon did not exit after stop timeout")
	}
}

func TestDaemonSecondSignalForceKill(t *testing.T) {
	rec := &eventRecorder{}
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })

	reg := NewRegistry(discardLogger())
	if err := reg.Register(&fakeComponent{name: "hang", stopBlock: block, rec: rec}); err != nil {
		t.Fatal(err)
	}
	// 超时设得远大于测试时长：确保退出只能由第二次信号触发。
	d := newTestDaemon(t, reg, time.Minute)

	sigs := make(chan os.Signal, 2)
	errCh := make(chan error, 1)
	go func() { errCh <- d.RunWithSignals(context.Background(), sigs) }()

	waitReady(t, d)
	sigs <- syscall.SIGTERM
	sigs <- syscall.SIGTERM

	select {
	case err := <-errCh:
		if !errors.Is(err, ErrForceKilled) {
			t.Fatalf("RunWithSignals = %v, want ErrForceKilled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("daemon did not exit after second signal")
	}
}

func TestDaemonStartFailureAborts(t *testing.T) {
	rec := &eventRecorder{}
	reg := NewRegistry(discardLogger())
	boom := errors.New("boom")
	if err := reg.Register(&fakeComponent{name: "a", rec: rec}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(&fakeComponent{name: "bad", startErr: boom, rec: rec}); err != nil {
		t.Fatal(err)
	}
	d := newTestDaemon(t, reg, time.Second)

	err := d.RunWithSignals(context.Background(), make(chan os.Signal))
	if !errors.Is(err, boom) {
		t.Fatalf("RunWithSignals = %v, want wrapping %v", err, boom)
	}
	assertEvents(t, rec.snapshot(), []string{"start:a", "stop:a"})
}

func TestHealthzStateMachine(t *testing.T) {
	srv := NewServer("127.0.0.1:0", StatusInfo{Version: "test"}, NewRegistry(discardLogger()), discardLogger())
	handler := srv.Handler()

	get := func() int {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		return w.Code
	}

	if code := get(); code != http.StatusServiceUnavailable {
		t.Fatalf("healthz during starting = %d, want 503", code)
	}
	srv.SetPhase(PhaseReady)
	if code := get(); code != http.StatusOK {
		t.Fatalf("healthz when ready = %d, want 200", code)
	}
	srv.SetPhase(PhaseStopping)
	if code := get(); code != http.StatusServiceUnavailable {
		t.Fatalf("healthz during stopping = %d, want 503", code)
	}
}

func TestStatuszFields(t *testing.T) {
	rec := &eventRecorder{}
	reg := NewRegistry(discardLogger())
	if err := reg.Register(&fakeComponent{name: "a", rec: rec}); err != nil {
		t.Fatal(err)
	}
	if err := reg.StartAll(context.Background()); err != nil {
		t.Fatal(err)
	}

	srv := NewServer("127.0.0.1:0", StatusInfo{Version: "v0.1.0", CognitionConfigured: false}, reg, discardLogger())
	// 注入时钟，让 uptime 断言确定而非依赖真实流逝时间。
	srv.now = func() time.Time { return srv.startedAt.Add(42 * time.Second) }

	w := httptest.NewRecorder()
	srv.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/statusz", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("statusz status = %d, want 200", w.Code)
	}

	var body struct {
		Version       string `json:"version"`
		StartedAt     string `json:"started_at"`
		UptimeSeconds *int64 `json:"uptime_seconds"`
		Components    []struct {
			Name  string `json:"name"`
			State string `json:"state"`
		} `json:"components"`
		Cognition *struct {
			Configured bool `json:"configured"`
		} `json:"cognition"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("statusz body is not valid JSON: %v", err)
	}
	if body.Version != "v0.1.0" {
		t.Errorf("version = %q, want v0.1.0", body.Version)
	}
	if _, err := time.Parse(time.RFC3339, body.StartedAt); err != nil {
		t.Errorf("started_at %q is not RFC3339: %v", body.StartedAt, err)
	}
	if body.UptimeSeconds == nil || *body.UptimeSeconds != 42 {
		t.Errorf("uptime_seconds = %v, want 42", body.UptimeSeconds)
	}
	if len(body.Components) != 1 || body.Components[0].Name != "a" || body.Components[0].State != string(StateRunning) {
		t.Errorf("components = %+v, want [{a running}]", body.Components)
	}
	if body.Cognition == nil || body.Cognition.Configured {
		t.Errorf("cognition = %+v, want {configured:false}", body.Cognition)
	}
}

func TestNewLoggerJSONOutput(t *testing.T) {
	var buf bytes.Buffer
	logger, err := NewLogger(&buf, LogFormatJSON, "info")
	if err != nil {
		t.Fatal(err)
	}
	logger.With("component", "daemon").Info("daemon started", "version", "v0.1.0")
	logger.Warn("something odd")

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d log lines, want 2", len(lines))
	}
	for _, line := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("log line is not valid JSON: %q (%v)", line, err)
		}
		for _, key := range []string{"time", "level", "msg"} {
			if _, ok := m[key]; !ok {
				t.Errorf("log line missing %q field: %q", key, line)
			}
		}
	}

	var first map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatal(err)
	}
	if first["component"] != "daemon" {
		t.Errorf("component field = %v, want daemon", first["component"])
	}
}

func TestNewLoggerLevelFiltering(t *testing.T) {
	var buf bytes.Buffer
	logger, err := NewLogger(&buf, LogFormatJSON, "warn")
	if err != nil {
		t.Fatal(err)
	}
	logger.Debug("d")
	logger.Info("i")
	if buf.Len() != 0 {
		t.Fatalf("debug/info leaked through warn level: %q", buf.String())
	}
	logger.Warn("w")
	logger.Error("e")
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d log lines, want 2 (warn+error)", len(lines))
	}
}

func TestNewLoggerRejectsInvalidInput(t *testing.T) {
	if _, err := NewLogger(io.Discard, "xml", "info"); err == nil {
		t.Error("want error for unknown format")
	}
	if _, err := NewLogger(io.Discard, LogFormatText, "verbose"); err == nil {
		t.Error("want error for unknown level")
	}
}

func TestNewLoggerTextFormat(t *testing.T) {
	var buf bytes.Buffer
	logger, err := NewLogger(&buf, LogFormatText, "debug")
	if err != nil {
		t.Fatal(err)
	}
	logger.Debug("hello")
	if !strings.Contains(buf.String(), "msg=hello") {
		t.Errorf("text output missing msg: %q", buf.String())
	}
}
