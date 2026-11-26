package provider

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	envMockMode  = "KOTOTYPE_TEST_MOCK_MODE"
	envProbeLog  = "KOTOTYPE_TEST_PROBE_LOG"
	modeOneShot  = "oneshot"
	modeServe    = "serve"
	modeCrash    = "crash"
	modeCrashSrv = "crash_serve"
)

// TestMain lets the compiled test binary act as a mock provider executable when
// KOTOTYPE_TEST_MOCK_MODE is set, avoiding slow nested `go build` invocations.
func TestMain(m *testing.M) {
	if mode := os.Getenv(envMockMode); mode != "" {
		runMockProvider(mode)
		return
	}
	os.Exit(m.Run())
}

func runMockProvider(mode string) {
	arg := ""
	if len(os.Args) > 1 {
		arg = os.Args[1]
	}
	if arg == "--manifest" {
		if logPath := os.Getenv(envProbeLog); logPath != "" {
			if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
				_, _ = f.WriteString("probe\n")
				_ = f.Close()
			}
		}
		switch mode {
		case modeOneShot, modeCrash:
			fmt.Println(`{"id":"mock","name":"Mock Provider","version":"0.1.0","fields":[{"key":"lang","label":"语言","choices":[{"value":"","name":"默认"}]},{"key":"secret","label":"密钥","type":"password","placeholder":"输入密钥"}]}`)
		case modeServe, modeCrashSrv:
			fmt.Println(`{"id":"mock","name":"Mock Serve","version":"0.2.0","serve":true}`)
		}
		os.Exit(0)
	}

	switch mode {
	case modeOneShot:
		if arg == "--serve" {
			os.Exit(2)
		}
		r := bufio.NewReader(os.Stdin)
		_, _ = r.ReadBytes('\n')
		_, _ = io.Copy(io.Discard, r)
		fmt.Println(`{"text":"hello","stable":5}`)
		os.Exit(0)

	case modeCrash:
		fmt.Fprintln(os.Stderr, "mock provider fatal diagnostic")
		os.Exit(3)

	case modeCrashSrv:
		r := bufio.NewReader(os.Stdin)
		_, _ = r.ReadString('\n') // Consume "start ..."
		fmt.Fprintln(os.Stderr, "serve worker exploded")
		os.Exit(4)

	case modeServe:
		r := bufio.NewReader(os.Stdin)
		pid := os.Getpid()
		total := 0
		var cur Request
		emitted := false
		for {
			line, err := r.ReadString('\n')
			if err != nil && len(line) == 0 {
				os.Exit(0)
			}
			cmd := strings.TrimRight(line, "\r\n")
			switch {
			case strings.HasPrefix(cmd, "start "):
				total = 0
				cur = Request{}
				emitted = false
				_ = json.Unmarshal([]byte(strings.TrimPrefix(cmd, "start ")), &cur)
				if cur.Options["mode"] == "flood" {
					payload := `{"text":"` + strings.Repeat("x", 120) + `","stable":1}` + "\n"
					for range 4000 {
						if _, wErr := io.WriteString(os.Stdout, payload); wErr != nil {
							break
						}
					}
				}
			case strings.HasPrefix(cmd, "pcm "):
				n, _ := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(cmd, "pcm ")))
				buf := make([]byte, n)
				if _, rErr := io.ReadFull(r, buf); rErr != nil {
					os.Exit(0)
				}
				total += n
				if !emitted && cur.Options["mode"] == "early_done" {
					emitted = true
					fmt.Printf("{\"text\":\"auto\",\"stable\":4}\n{\"done\":true}\n")
				} else if !emitted && cur.Options["mode"] == "silence" {
					emitted = true
					fmt.Println("{\"silence\":true,\"done\":true}")
				}
			case cmd == "end":
				if !emitted {
					emitted = true
					fmt.Printf("{\"text\":\"pid=%d bytes=%d\",\"stable\":1,\"done\":true}\n", pid, total)
				}
			case cmd == "cancel":
				if !emitted {
					emitted = true
					fmt.Println("{\"done\":true}")
				}
			}
		}
	}
	os.Exit(1)
}

func stageMockProvider(t *testing.T, provDir, id string) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(provDir, "kototype-provider-"+id+".exe")
	if err := os.Link(self, out); err == nil {
		return out
	}
	src, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		t.Fatal(err)
	}
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestDiscoverAndRecognizeMockProvider(t *testing.T) {
	t.Setenv(envMockMode, modeOneShot)
	provDir := filepath.Join(t.TempDir(), "providers")
	if err := os.MkdirAll(provDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stageMockProvider(t, provDir, "mock")

	list := DiscoverIn([]string{provDir})
	if len(list) != 1 || list[0].ID != "mock" || list[0].Serve || len(list[0].Fields) != 2 {
		t.Fatalf("unexpected providers: %+v", list)
	}
	if list[0].Fields[1].Type != "password" || list[0].Fields[1].Placeholder != "输入密钥" {
		t.Fatalf("unexpected password field: %+v", list[0].Fields[1])
	}
	// Manager must seamlessly fall back to --recognize when manifest.Serve is false.
	mgr := &Manager{searchDirs: func() []string { return []string{provDir} }}
	defer mgr.Close()

	var gotText string
	var gotStable int
	err := mgr.Recognize(context.Background(), "mock", Request{Options: map[string]string{"lang": ""}},
		func(ctx context.Context, send func([]byte) error, ready func()) error {
			ready()
			return send(make([]byte, 640))
		},
		func(text string, stable int) { gotText, gotStable = text, stable },
		func() {},
	)
	if err != nil || gotText != "hello" || gotStable != 5 {
		t.Fatalf("Recognize fallback: err=%v text=%q stable=%d", err, gotText, gotStable)
	}
}

func TestManagerPersistentServe(t *testing.T) {
	t.Setenv(envMockMode, modeServe)
	provDir := filepath.Join(t.TempDir(), "providers")
	if err := os.MkdirAll(provDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stageMockProvider(t, provDir, "mock")

	mgr := &Manager{searchDirs: func() []string { return []string{provDir} }}
	defer mgr.Close()

	runOnce := func(n int) string {
		var text string
		err := mgr.Recognize(context.Background(), "mock", Request{},
			func(ctx context.Context, send func([]byte) error, ready func()) error {
				ready()
				return send(make([]byte, n))
			},
			func(s string, _ int) { text = s },
			func() {},
		)
		if err != nil {
			t.Fatalf("Recognize(%d): %v", n, err)
		}
		return text
	}

	first := runOnce(640)
	second := runOnce(1280)
	if first == "" || second == "" {
		t.Fatalf("empty results: %q / %q", first, second)
	}
	pid1 := first[:len(first)-len(" bytes=640")]
	pid2 := second[:len(second)-len(" bytes=1280")]
	if pid1 != pid2 {
		t.Fatalf("expected same persistent PID across sessions: %q vs %q", first, second)
	}

	// Early Done (simulating EndPause) must cancel the recorder's context right away.
	var earlyText string
	start := time.Now()
	err := mgr.Recognize(context.Background(), "mock", Request{Options: map[string]string{"mode": "early_done"}},
		func(ctx context.Context, send func([]byte) error, ready func()) error {
			ready()
			if err := send(make([]byte, 320)); err != nil {
				return err
			}
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(3 * time.Second):
				return errors.New("recorder ctx was not cancelled after early done")
			}
		},
		func(s string, _ int) { earlyText = s },
		func() {},
	)
	if err != nil || earlyText != "auto" || time.Since(start) > 2*time.Second {
		t.Fatalf("early done: err=%v text=%q elapsed=%v", err, earlyText, time.Since(start))
	}

	// Silence event must also stop recording immediately and return ErrSilence.
	err = mgr.Recognize(context.Background(), "mock", Request{Options: map[string]string{"mode": "silence"}},
		func(ctx context.Context, send func([]byte) error, ready func()) error {
			ready()
			_ = send(make([]byte, 320))
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(3 * time.Second):
				return errors.New("recorder ctx was not cancelled after silence")
			}
		},
		func(string, int) {},
		func() {},
	)
	if !errors.Is(err, ErrSilence) {
		t.Fatalf("silence event: got err=%v, want ErrSilence", err)
	}
}

func TestRecognizeAndServeCaptureStderr(t *testing.T) {
	t.Run("OneShotStderr", func(t *testing.T) {
		t.Setenv(envMockMode, modeCrash)
		provDir := filepath.Join(t.TempDir(), "providers")
		if err := os.MkdirAll(provDir, 0o755); err != nil {
			t.Fatal(err)
		}
		exe := stageMockProvider(t, provDir, "mock")
		err := Recognize(context.Background(), exe, Request{},
			func(ctx context.Context, send func([]byte) error, ready func()) error {
				ready()
				return nil
			},
			func(string, int) {},
			func() {},
		)
		if err == nil || !strings.Contains(err.Error(), "mock provider fatal diagnostic") {
			t.Fatalf("expected stderr detail in error, got: %v", err)
		}
	})

	t.Run("ServeStderr", func(t *testing.T) {
		t.Setenv(envMockMode, modeCrashSrv)
		provDir := filepath.Join(t.TempDir(), "providers")
		if err := os.MkdirAll(provDir, 0o755); err != nil {
			t.Fatal(err)
		}
		stageMockProvider(t, provDir, "mock")
		mgr := &Manager{searchDirs: func() []string { return []string{provDir} }}
		defer mgr.Close()

		err := mgr.Recognize(context.Background(), "mock", Request{},
			func(ctx context.Context, send func([]byte) error, ready func()) error {
				ready()
				<-ctx.Done()
				return nil
			},
			func(string, int) {},
			func() {},
		)
		if err == nil || !strings.Contains(err.Error(), "serve worker exploded") {
			t.Fatalf("expected serve stderr detail in error, got: %v", err)
		}
	})
}

func TestManagerDiscoverCachesByFileFingerprint(t *testing.T) {
	probeLog := filepath.Join(t.TempDir(), "probes.log")
	t.Setenv(envMockMode, modeOneShot)
	t.Setenv(envProbeLog, probeLog)

	provDir := filepath.Join(t.TempDir(), "providers")
	if err := os.MkdirAll(provDir, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := stageMockProvider(t, provDir, "mock")

	countProbes := func() int {
		data, err := os.ReadFile(probeLog)
		if err != nil {
			return 0
		}
		return strings.Count(string(data), "probe\n")
	}

	mgr := &Manager{searchDirs: func() []string { return []string{provDir} }}
	defer mgr.Close()

	if got := mgr.Discover(); len(got) != 1 {
		t.Fatalf("first Discover = %+v", got)
	}
	if got := mgr.Discover(); len(got) != 1 {
		t.Fatalf("second Discover = %+v", got)
	}
	if got := mgr.Discover(); len(got) != 1 {
		t.Fatalf("third Discover = %+v", got)
	}
	if n := countProbes(); n != 1 {
		t.Fatalf("expected 1 manifest probe for unchanged executable, got %d", n)
	}

	// Updating mtime must invalidate the fingerprint and re-probe once.
	next := time.Now().Add(5 * time.Second)
	if err := os.Chtimes(exe, next, next); err != nil {
		t.Fatal(err)
	}
	if got := mgr.Discover(); len(got) != 1 {
		t.Fatalf("Discover after mtime change = %+v", got)
	}
	if n := countProbes(); n != 2 {
		t.Fatalf("expected 2 manifest probes after mtime update, got %d", n)
	}
}

func copyMockProvider(t *testing.T, provDir, id string, extra []byte) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(provDir, "kototype-provider-"+id+".exe")
	src, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		t.Fatal(err)
	}
	if len(extra) > 0 {
		if _, err := dst.Write(extra); err != nil {
			dst.Close()
			t.Fatal(err)
		}
	}
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestManagerHotReloadsReplacedServeBinary(t *testing.T) {
	t.Setenv(envMockMode, modeServe)

	t.Run("DiscoverStopsStaleOnMtimeChange", func(t *testing.T) {
		provDir := filepath.Join(t.TempDir(), "providers")
		if err := os.MkdirAll(provDir, 0o755); err != nil {
			t.Fatal(err)
		}
		exe := copyMockProvider(t, provDir, "mock", nil)

		mgr := &Manager{searchDirs: func() []string { return []string{provDir} }}
		defer mgr.Close()

		p1, err := mgr.Ensure("mock")
		if err != nil || p1 == nil {
			t.Fatalf("first Ensure: p=%v err=%v", p1, err)
		}
		pid1 := p1.cmd.Process.Pid

		// Touch mtime on the binary and rescan via Discover().
		next := time.Now().Add(10 * time.Second)
		if err := os.Chtimes(exe, next, next); err != nil {
			t.Fatal(err)
		}
		list := mgr.Discover()
		if len(list) != 1 || list[0].Size <= 0 || list[0].ModTime == 0 {
			t.Fatalf("Discover after mtime update = %+v", list)
		}
		if p1.alive() {
			t.Fatal("Discover did not stop stale serveProc after mtime change")
		}

		p2, err := mgr.Ensure("mock")
		if err != nil || p2 == nil {
			t.Fatalf("second Ensure: p=%v err=%v", p2, err)
		}
		if p2.cmd.Process.Pid == pid1 {
			t.Fatalf("expected new PID after mtime reload, still got %d", pid1)
		}
	})

	t.Run("EnsureReplacesStaleOnBinaryOverwrite", func(t *testing.T) {
		tmp := t.TempDir()
		provDir := filepath.Join(tmp, "providers")
		if err := os.MkdirAll(provDir, 0o755); err != nil {
			t.Fatal(err)
		}
		exe := copyMockProvider(t, provDir, "mock", nil)

		mgr := &Manager{searchDirs: func() []string { return []string{provDir} }}
		defer mgr.Close()

		p1, err := mgr.Ensure("mock")
		if err != nil || p1 == nil {
			t.Fatalf("first Ensure: p=%v err=%v", p1, err)
		}
		pid1 := p1.cmd.Process.Pid

		// Simulate in-place upgrade on Windows: rename running exe aside and drop a new binary with different size/mtime.
		backup := filepath.Join(tmp, "mock.old.exe")
		if err := os.Rename(exe, backup); err != nil {
			t.Fatal(err)
		}
		copyMockProvider(t, provDir, "mock", []byte("updated-overlay"))

		// Without calling Discover(), Ensure() must detect the changed fingerprint on disk and restart.
		p2, err := mgr.Ensure("mock")
		if err != nil || p2 == nil {
			t.Fatalf("Ensure after replace: p=%v err=%v", p2, err)
		}
		if p1.alive() {
			t.Fatal("stale serveProc still alive after Ensure hot-reload")
		}
		if p2.cmd.Process.Pid == pid1 {
			t.Fatalf("expected new PID after binary replacement, still got %d", pid1)
		}

		// Subsequent Ensure() must reuse p2 without restarting again.
		p3, err := mgr.Ensure("mock")
		if err != nil || p3 != p2 {
			t.Fatalf("subsequent Ensure did not reuse updated proc: p3=%p p2=%p err=%v", p3, p2, err)
		}
	})
}

func TestServeProcStopFastWhenEventsFull(t *testing.T) {
	t.Setenv(envMockMode, modeServe)
	provDir := filepath.Join(t.TempDir(), "providers")
	if err := os.MkdirAll(provDir, 0o755); err != nil {
		t.Fatal(err)
	}
	stageMockProvider(t, provDir, "mock")

	mgr := &Manager{searchDirs: func() []string { return []string{provDir} }}
	defer mgr.Close()

	p, err := mgr.Ensure("mock")
	if err != nil || p == nil {
		t.Fatalf("Ensure: p=%v err=%v", p, err)
	}
	if _, err := p.stdin.Write([]byte("start {\"options\":{\"mode\":\"flood\"}}\n")); err != nil {
		t.Fatalf("write flood start: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for len(p.events) < cap(p.events) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for p.events to fill (%d/%d)", len(p.events), cap(p.events))
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Let the child fill the OS stdout pipe buffer and block on Write.
	time.Sleep(30 * time.Millisecond)

	start := time.Now()
	mgr.Close()
	elapsed := time.Since(start)
	if p.alive() {
		t.Fatal("serveProc still alive after Close")
	}
	if elapsed >= 500*time.Millisecond {
		t.Fatalf("serveProc.stop() took %v with full events buffer, want fast shutdown (<500ms)", elapsed)
	}
}
