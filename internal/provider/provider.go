//go:build windows

// Package provider discovers and runs external ASR provider executables.
//
// Protocol:
//   - `<plugin> --manifest` prints a JSON Manifest to stdout and exits 0.
//     Setting `"serve": true` declares support for persistent `--serve` mode.
//   - `<plugin> --recognize` reads one JSON Request line from stdin, followed by
//     raw 16 kHz mono 16-bit LE PCM bytes until EOF, and writes newline-delimited
//     JSON Event lines to stdout.
//   - `<plugin> --serve` keeps a single process alive across sessions using
//     framed stdin commands (`start <json>\n`, `pcm <len>\n<bytes>`, `end\n`,
//     `cancel\n`) and emits JSON Event lines ending each session with `done:true`.
package provider

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"github.com/KotoType/KotoType/internal/config"
)

// tailBuffer keeps the last limit bytes written to a provider's stderr so
// unexpected exits surface actionable diagnostics without unbounded growth.
type tailBuffer struct {
	mu    sync.Mutex
	buf   []byte
	limit int
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit <= 0 {
		return len(p), nil
	}
	if len(p) >= b.limit {
		b.buf = append(b.buf[:0], p[len(p)-b.limit:]...)
		return len(p), nil
	}
	if over := len(b.buf) + len(p) - b.limit; over > 0 {
		b.buf = append(b.buf[:0], b.buf[over:]...)
	}
	b.buf = append(b.buf, p...)
	return len(p), nil
}

func (b *tailBuffer) Reset() {
	b.mu.Lock()
	b.buf = b.buf[:0]
	b.mu.Unlock()
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(string(b.buf))
}

func isPipeClosed(err error) bool {
	return errors.Is(err, os.ErrClosed) ||
		errors.Is(err, io.ErrClosedPipe) ||
		errors.Is(err, windows.ERROR_BROKEN_PIPE) ||
		errors.Is(err, windows.ERROR_NO_DATA) ||
		errors.Is(err, syscall.EPIPE)
}

// hideWindow prevents console flashes when launching provider subprocesses.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}

// ErrSilence ends dictation when the provider reports prolonged silence.
var ErrSilence = errors.New("长时间没有说话，已自动停止")

// errProviderEnded stops recording immediately when the persistent provider
// finishes a session on its own (e.g. EndPause or ErrSilence).
var errProviderEnded = errors.New("provider ended session")

// Recorder streams 16 kHz mono 16-bit PCM to send until ctx ends, calling ready
// once the microphone is open.
type Recorder func(ctx context.Context, send func([]byte) error, ready func()) error

// Condition enables a field only when another field equals Value.
type Condition struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Field describes one provider-specific setting rendered dynamically in the UI.
type Field struct {
	Key         string          `json:"key"`
	Label       string          `json:"label"`
	Type        string          `json:"type,omitempty"` // "select" (default), "text", "password"
	Placeholder string          `json:"placeholder,omitempty"`
	Choices     []config.Choice `json:"choices,omitempty"`
	When        *Condition      `json:"when,omitempty"`
}

// Manifest is returned by `<plugin> --manifest`.
type Manifest struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Version string  `json:"version,omitempty"`
	Serve   bool    `json:"serve,omitempty"`
	Fields  []Field `json:"fields,omitempty"`
}

// Info pairs a discovered provider's manifest with its executable path and file fingerprint.
type Info struct {
	Manifest
	Path    string
	Size    int64
	ModTime int64
}

// Request is the first JSON line written to `<plugin> --recognize` stdin.
type Request struct {
	Options    map[string]string `json:"options,omitempty"`
	EndPauseMs int64             `json:"end_pause_ms,omitempty"`
}

// Event is one JSON line written by `<plugin> --recognize` to stdout.
type Event struct {
	Text    string `json:"text,omitempty"`
	Stable  int    `json:"stable,omitempty"`
	Error   string `json:"error,omitempty"`
	Silence bool   `json:"silence,omitempty"`
	Done    bool   `json:"done,omitempty"`
}

// SearchDirs returns the directories scanned for provider executables in
// priority order: `<exe dir>/providers` first, then `<config dir>/providers`.
func SearchDirs() []string {
	var dirs []string
	add := func(d string) {
		if d == "" {
			return
		}
		d = filepath.Clean(d)
		for _, existing := range dirs {
			if strings.EqualFold(existing, d) {
				return
			}
		}
		dirs = append(dirs, d)
	}
	if exe, err := os.Executable(); err == nil {
		add(filepath.Join(filepath.Dir(exe), "providers"))
	}
	if cfgFile, err := config.FilePath(); err == nil {
		add(filepath.Join(filepath.Dir(cfgFile), "providers"))
	}
	return dirs
}

// Discover scans SearchDirs for `kototype-provider-*` executables and probes
// each via `--manifest`. Duplicate IDs keep the higher-priority directory entry.
func Discover() []Info { return DiscoverIn(SearchDirs()) }

// DiscoverIn scans dirs in order and returns all valid provider manifests.
func DiscoverIn(dirs []string) []Info {
	list, _ := scanProviders(dirs, nil)
	return list
}

func fileFingerprint(path string) (size, modTime int64, ok bool) {
	fi, err := os.Stat(path)
	if err != nil || fi.IsDir() {
		return 0, 0, false
	}
	return fi.Size(), fi.ModTime().UnixNano(), true
}

func scanProviders(dirs []string, prev map[string]probedManifest) ([]Info, map[string]probedManifest) {
	seen := map[string]bool{}
	nextProbed := map[string]probedManifest{}
	var list []Info
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			name := e.Name()
			low := strings.ToLower(name)
			if !strings.HasPrefix(low, "kototype-provider-") || !strings.HasSuffix(low, ".exe") {
				continue
			}
			full := filepath.Join(dir, name)
			size, modTime, ok := fileFingerprint(full)
			if !ok {
				continue
			}
			key := strings.ToLower(full)
			entry, hit := prev[key]
			if !hit || entry.size != size || entry.modTime != modTime {
				mf, pErr := probeManifest(full)
				entry = probedManifest{
					size:     size,
					modTime:  modTime,
					manifest: mf,
					valid:    pErr == nil && mf.ID != "",
				}
			}
			nextProbed[key] = entry
			if !entry.valid || seen[entry.manifest.ID] {
				continue
			}
			seen[entry.manifest.ID] = true
			mf := entry.manifest
			if mf.Name == "" {
				mf.Name = mf.ID
			}
			list = append(list, Info{
				Manifest: mf,
				Path:     full,
				Size:     size,
				ModTime:  modTime,
			})
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	return list, nextProbed
}

func probeManifest(exePath string) (Manifest, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exePath, "--manifest")
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	if err := json.Unmarshal(out, &m); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// Resolve picks the configured provider by id, or the first discovered one
// when id is empty.
func Resolve(list []Info, id string) (Info, bool) {
	if len(list) == 0 {
		return Info{}, false
	}
	if id != "" {
		for _, p := range list {
			if p.ID == id {
				return p, true
			}
		}
	}
	return list[0], true
}

// Recognize runs the provider executable for one dictation session.
func Recognize(ctx context.Context, exePath string, req Request, record Recorder, onText func(text string, stable int), ready func()) error {
	cmd := exec.CommandContext(ctx, exePath, "--recognize")
	hideWindow(cmd)
	stderr := &tailBuffer{limit: 4096}
	cmd.Stderr = stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("初始化识别模块输入失败：%w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("初始化识别模块输出失败：%w", err)
	}
	if err := cmd.Start(); err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("启动识别模块失败：%w", err)
	}

	header, err := json.Marshal(req)
	if err != nil {
		stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return err
	}
	if _, err := stdin.Write(append(header, '\n')); err != nil {
		stdin.Close()
		_ = cmd.Wait()
		return fmt.Errorf("发送识别参数失败：%w", err)
	}

	readDone := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
		var lastErr error
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var ev Event
			if err := json.Unmarshal([]byte(line), &ev); err != nil {
				continue
			}
			if ev.Silence {
				lastErr = ErrSilence
				continue
			}
			if ev.Error != "" {
				lastErr = errors.New(ev.Error)
				continue
			}
			if ev.Text != "" {
				onText(ev.Text, ev.Stable)
			}
		}
		if lastErr == nil {
			if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
				lastErr = err
			}
		}
		readDone <- lastErr
	}()

	recErr := record(ctx, func(pcm []byte) error {
		if len(pcm) == 0 {
			return nil
		}
		_, err := stdin.Write(pcm)
		return err
	}, ready)
	_ = stdin.Close()

	evErr := <-readDone
	waitErr := cmd.Wait()

	if ctx.Err() != nil {
		return nil
	}
	if evErr != nil {
		return evErr
	}
	// Broken pipe on stdin is expected when the provider ended early (e.g. EndPause).
	if recErr != nil && !isPipeClosed(recErr) {
		return recErr
	}
	if waitErr != nil {
		if detail := stderr.String(); detail != "" {
			return fmt.Errorf("识别模块异常退出：%w（%s）", waitErr, detail)
		}
		return fmt.Errorf("识别模块异常退出：%w", waitErr)
	}
	return nil
}

type probedManifest struct {
	size     int64
	modTime  int64
	manifest Manifest
	valid    bool
}

// Manager caches discovered providers and keeps the active provider process
// running in `--serve` mode so dictations start without cold-launch latency.
type Manager struct {
	searchDirs func() []string

	mu        sync.Mutex
	cached    []Info
	hasCached bool
	probed    map[string]probedManifest
	proc      *serveProc

	sessionMu sync.Mutex // Serializes recognition sessions on the persistent pipe.
}

type serveProc struct {
	id        string
	path      string
	size      int64
	modTime   int64
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	stderr    *tailBuffer
	events    chan Event
	exited    chan struct{}
	closing   chan struct{}
	closeOnce sync.Once
}

func (p *serveProc) matches(info Info) bool {
	return p != nil &&
		strings.EqualFold(p.path, info.Path) &&
		p.size == info.Size &&
		p.modTime == info.ModTime
}

// NewManager creates a provider manager using the default SearchDirs.
func NewManager() *Manager {
	return &Manager{searchDirs: SearchDirs}
}

// Discover rescans installed providers and refreshes the cached list, only
// re-probing executables whose file size or modification time changed.
func (m *Manager) Discover() []Info {
	m.mu.Lock()
	prev := make(map[string]probedManifest, len(m.probed))
	for k, v := range m.probed {
		prev[k] = v
	}
	m.mu.Unlock()

	list, nextProbed := scanProviders(m.searchDirs(), prev)

	m.mu.Lock()
	m.probed = nextProbed
	m.cached = list
	m.hasCached = true
	var stale *serveProc
	if m.proc != nil {
		matched := false
		for _, info := range list {
			if info.Serve && m.proc.matches(info) {
				matched = true
				break
			}
		}
		if !matched {
			stale = m.proc
			m.proc = nil
		}
	}
	m.mu.Unlock()

	if stale != nil {
		stale.stop()
	}
	return list
}

// Resolve returns the cached provider matching id (or the first discovered one),
// scanning disk only if the cache has not been populated yet.
func (m *Manager) Resolve(id string) (Info, bool) {
	m.mu.Lock()
	list := m.cached
	ok := m.hasCached
	m.mu.Unlock()
	if !ok {
		list = m.Discover()
	}
	return Resolve(list, id)
}

func (p *serveProc) alive() bool {
	if p == nil {
		return false
	}
	select {
	case <-p.exited:
		return false
	default:
		return true
	}
}

func (p *serveProc) stop() {
	if p == nil {
		return
	}
	p.closeOnce.Do(func() { close(p.closing) })
	_ = p.stdin.Close()
	select {
	case <-p.exited:
	case <-time.After(time.Second):
		_ = p.cmd.Process.Kill()
		<-p.exited
	}
}

func startServe(info Info) (*serveProc, error) {
	size, modTime := info.Size, info.ModTime
	if s, mt, ok := fileFingerprint(info.Path); ok {
		size, modTime = s, mt
	}
	cmd := exec.Command(info.Path, "--serve")
	hideWindow(cmd)
	stderr := &tailBuffer{limit: 4096}
	cmd.Stderr = stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("初始化识别模块输入失败：%w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("初始化识别模块输出失败：%w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动识别模块失败：%w", err)
	}
	p := &serveProc{
		id:      info.ID,
		path:    info.Path,
		size:    size,
		modTime: modTime,
		cmd:     cmd,
		stdin:   stdin,
		stderr:  stderr,
		events:  make(chan Event, 64),
		exited:  make(chan struct{}),
		closing: make(chan struct{}),
	}
	go func() {
		defer close(p.exited)
		defer close(p.events)
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	scan:
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var ev Event
			if json.Unmarshal([]byte(line), &ev) != nil {
				continue
			}
			select {
			case <-p.closing:
				break scan
			default:
			}
			select {
			case p.events <- ev:
			case <-p.closing:
				break scan
			}
		}
		_ = stdout.Close()
		_ = cmd.Wait()
	}()
	return p, nil
}

// Ensure makes sure the provider selected by id is running in the background
// when it advertises `--serve` support. Switching providers stops any previous
// background process immediately.
func (m *Manager) Ensure(id string) (*serveProc, error) {
	info, ok := m.Resolve(id)
	if !ok {
		m.Close()
		return nil, errors.New("未找到语音识别模块，请将 kototype-provider-*.exe 放入 providers 目录")
	}
	if diskSize, diskModTime, statOK := fileFingerprint(info.Path); !statOK || diskSize != info.Size || diskModTime != info.ModTime {
		m.Discover()
		info, ok = m.Resolve(id)
		if !ok {
			m.Close()
			return nil, errors.New("未找到语音识别模块，请将 kototype-provider-*.exe 放入 providers 目录")
		}
	}
	if !info.Serve {
		m.Close()
		return nil, nil
	}
	m.mu.Lock()
	if m.proc != nil && m.proc.matches(info) && m.proc.alive() {
		p := m.proc
		m.mu.Unlock()
		return p, nil
	}
	old := m.proc
	m.proc = nil
	m.mu.Unlock()

	if old != nil {
		old.stop()
	}

	p, err := startServe(info)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	if m.proc != nil {
		if m.proc.matches(info) && m.proc.alive() {
			// Another Ensure raced ahead with the same binary; keep it.
			existing := m.proc
			m.mu.Unlock()
			p.stop()
			return existing, nil
		}
		old = m.proc
	} else {
		old = nil
	}
	m.proc = p
	m.mu.Unlock()
	if old != nil {
		old.stop()
	}
	return p, nil
}

// Close stops any background provider process.
func (m *Manager) Close() {
	m.mu.Lock()
	p := m.proc
	m.proc = nil
	m.mu.Unlock()
	if p != nil {
		p.stop()
	}
}

func (m *Manager) dropProc(p *serveProc) {
	m.mu.Lock()
	if m.proc == p {
		m.proc = nil
	}
	m.mu.Unlock()
	p.stop()
}

// Recognize runs one dictation session using `--serve` if supported by the
// provider, or transparently falls back to one-shot `--recognize` mode.
func (m *Manager) Recognize(ctx context.Context, providerID string, req Request, record Recorder, onText func(text string, stable int), ready func()) error {
	info, ok := m.Resolve(providerID)
	if !ok {
		m.Close()
		return errors.New("未找到语音识别模块，请将 kototype-provider-*.exe 放入 providers 目录")
	}
	if !info.Serve {
		return Recognize(ctx, info.Path, req, record, onText, ready)
	}

	m.sessionMu.Lock()
	defer m.sessionMu.Unlock()

	p, err := m.Ensure(info.ID)
	if err != nil {
		return err
	}
	if p == nil {
		if cur, ok := m.Resolve(providerID); ok {
			return Recognize(ctx, cur.Path, req, record, onText, ready)
		}
		return errors.New("未找到语音识别模块，请将 kototype-provider-*.exe 放入 providers 目录")
	}

	// Drain any stale events left over from a previous timed-out session.
	restarted := false
drain:
	for {
		select {
		case _, ok := <-p.events:
			if !ok {
				if restarted {
					return errors.New("识别模块启动后意外退出")
				}
				restarted = true
				m.dropProc(p)
				p, err = m.Ensure(info.ID)
				if err != nil {
					return err
				}
				if p == nil {
					return errors.New("识别模块不支持常驻模式")
				}
			}
		default:
			break drain
		}
	}

	header, err := json.Marshal(req)
	if err != nil {
		return err
	}
	p.stderr.Reset()
	startLine := append(append([]byte("start "), header...), '\n')
	if _, err := p.stdin.Write(startLine); err != nil {
		// Process died while idle; restart once and retry.
		m.dropProc(p)
		p, err = m.Ensure(info.ID)
		if err != nil {
			return err
		}
		if p == nil {
			return errors.New("识别模块不支持常驻模式")
		}
		p.stderr.Reset()
		if _, err := p.stdin.Write(startLine); err != nil {
			m.dropProc(p)
			return fmt.Errorf("发送识别参数失败：%w", err)
		}
	}

	recCtx, recCancel := context.WithCancel(ctx)
	defer recCancel()
	var providerDone atomic.Bool

	readDone := make(chan error, 1)
	go func() {
		var lastErr error
		for ev := range p.events {
			if ev.Text != "" {
				onText(ev.Text, ev.Stable)
			}
			if ev.Silence {
				lastErr = ErrSilence
			} else if ev.Error != "" {
				lastErr = errors.New(ev.Error)
			}
			if ev.Done {
				providerDone.Store(true)
				recCancel()
				readDone <- lastErr
				return
			}
		}
		providerDone.Store(true)
		recCancel()
		if lastErr == nil {
			if detail := p.stderr.String(); detail != "" {
				lastErr = fmt.Errorf("识别模块意外断开：%s", detail)
			} else {
				lastErr = errors.New("识别模块意外断开")
			}
		}
		readDone <- lastErr
	}()

	var writeMu sync.Mutex
	recErr := record(recCtx, func(pcm []byte) error {
		if providerDone.Load() {
			return errProviderEnded
		}
		if len(pcm) == 0 {
			return nil
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		if providerDone.Load() {
			return errProviderEnded
		}
		if _, err := fmt.Fprintf(p.stdin, "pcm %d\n", len(pcm)); err != nil {
			return err
		}
		_, err := p.stdin.Write(pcm)
		return err
	}, ready)

	if !providerDone.Load() {
		writeMu.Lock()
		if ctx.Err() != nil {
			_, _ = p.stdin.Write([]byte("cancel\n"))
		} else {
			_, _ = p.stdin.Write([]byte("end\n"))
		}
		writeMu.Unlock()
	}

	var evErr error
	select {
	case evErr = <-readDone:
	case <-time.After(5 * time.Second):
		// Unresponsive provider; recycle the process so the next session is clean.
		m.dropProc(p)
		evErr = <-readDone
	}

	if ctx.Err() != nil {
		return nil
	}
	if evErr != nil {
		return evErr
	}
	if recErr != nil && !errors.Is(recErr, errProviderEnded) && p.alive() {
		return recErr
	}
	return nil
}
