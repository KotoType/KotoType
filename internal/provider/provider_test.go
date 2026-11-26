package provider

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func buildMockProvider(t *testing.T, provDir, id, src string) string {
	t.Helper()
	srcDir := filepath.Join(t.TempDir(), "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "main.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(provDir, "kototype-provider-"+id+".exe")
	cmd := exec.Command("go", "build", "-o", out, filepath.Join(srcDir, "main.go"))
	if msg, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build mock provider %s: %v\n%s", id, err, msg)
	}
	return out
}

func TestDiscoverAndRecognizeMockProvider(t *testing.T) {
	provDir := filepath.Join(t.TempDir(), "providers")
	if err := os.MkdirAll(provDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mockSrc := `package main
import (
	"bufio"
	"fmt"
	"io"
	"os"
)
func main() {
	if len(os.Args) > 1 && os.Args[1] == "--manifest" {
		fmt.Println(` + "`" + `{"id":"mock","name":"Mock Provider","version":"0.1.0","fields":[{"key":"lang","label":"语言","choices":[{"value":"","name":"默认"}]}]}` + "`" + `)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "--serve" {
		os.Exit(2)
	}
	r := bufio.NewReader(os.Stdin)
	_, _ = r.ReadBytes('\n')
	_, _ = io.Copy(io.Discard, r)
	fmt.Println(` + "`" + `{"text":"hello","stable":5}` + "`" + `)
}
`
	buildMockProvider(t, provDir, "mock", mockSrc)

	list := DiscoverIn([]string{provDir})
	if len(list) != 1 || list[0].ID != "mock" || list[0].Serve || len(list[0].Fields) != 1 {
		t.Fatalf("unexpected providers: %+v", list)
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
	provDir := filepath.Join(t.TempDir(), "providers")
	if err := os.MkdirAll(provDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mockSrc := `package main
import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
)
type req struct {
	Options    map[string]string ` + "`json:\"options\"`" + `
	EndPauseMs int64             ` + "`json:\"end_pause_ms\"`" + `
}
func main() {
	if len(os.Args) > 1 && os.Args[1] == "--manifest" {
		fmt.Println(` + "`" + `{"id":"mock","name":"Mock Serve","version":"0.2.0","serve":true}` + "`" + `)
		return
	}
	r := bufio.NewReader(os.Stdin)
	pid := os.Getpid()
	total := 0
	var cur req
	emitted := false
	for {
		line, err := r.ReadString('\n')
		if err != nil && len(line) == 0 {
			return
		}
		cmd := strings.TrimRight(line, "\r\n")
		switch {
		case strings.HasPrefix(cmd, "start "):
			total = 0
			cur = req{}
			emitted = false
			_ = json.Unmarshal([]byte(strings.TrimPrefix(cmd, "start ")), &cur)
		case strings.HasPrefix(cmd, "pcm "):
			n, _ := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(cmd, "pcm ")))
			buf := make([]byte, n)
			if _, rErr := io.ReadFull(r, buf); rErr != nil {
				return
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
`
	buildMockProvider(t, provDir, "mock", mockSrc)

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
