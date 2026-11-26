package session

import (
	"context"
	"image"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/KotoType/KotoType/internal/config"
	"github.com/KotoType/KotoType/internal/desktop"
	"github.com/KotoType/KotoType/internal/provider"
)

type mockTarget struct {
	mu       sync.Mutex
	text     []rune
	done     chan struct{}
	reason   string
	released bool
	once     sync.Once
}

func newMockTarget() *mockTarget {
	return &mockTarget{done: make(chan struct{})}
}

func (m *mockTarget) Type(erase int, text string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.text = append(m.text[:max(0, len(m.text)-erase)], []rune(text)...)
	return nil
}

func (m *mockTarget) Anchor() (image.Rectangle, bool) { return image.Rect(10, 20, 12, 40), true }
func (m *mockTarget) Done() <-chan struct{}           { return m.done }

func (m *mockTarget) Reason() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.reason
}

func (m *mockTarget) Release() {
	m.mu.Lock()
	m.released = true
	m.mu.Unlock()
	m.closeWith("已停止")
}

func (m *mockTarget) closeWith(reason string) {
	m.once.Do(func() {
		m.mu.Lock()
		m.reason = reason
		m.mu.Unlock()
		close(m.done)
	})
}

func (m *mockTarget) content() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return string(m.text)
}

func TestControllerGracefulFinishViaToggle(t *testing.T) {
	target := newMockTarget()
	listeningReady := make(chan struct{})
	finishingSeen := make(chan struct{})
	idleState := make(chan State, 1)

	var mu sync.Mutex
	var phases []Phase
	var levels []float64

	ctrl := &Controller{
		Acquire: func() (desktop.Target, error) { return target, nil },
		Config:  func() config.Config { return config.Config{} },
		OnLevel: func(v float64) {
			mu.Lock()
			levels = append(levels, v)
			mu.Unlock()
		},
		OnState: func(s State) {
			mu.Lock()
			phases = append(phases, s.Phase)
			mu.Unlock()
			switch s.Phase {
			case Listening:
				select {
				case <-listeningReady:
				default:
					close(listeningReady)
				}
			case Finishing:
				select {
				case <-finishingSeen:
				default:
					close(finishingSeen)
				}
			case Idle:
				select {
				case idleState <- s:
				default:
				}
			}
		},
		Recognize: func(ctx context.Context, _ config.Config, _ time.Duration, _ provider.Recorder, onText func(string, int), ready func()) error {
			ready()
			onText("你好", 0)
			// Wait until Toggle() triggers graceful finish (Finishing phase).
			select {
			case <-finishingSeen:
			case <-ctx.Done():
				return ctx.Err()
			}
			// Deliver trailing final sentence after microphone closes.
			onText("你好，世界。", len("你好，世界。"))
			return nil
		},
	}

	ctrl.Toggle()
	select {
	case <-listeningReady:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Listening phase")
	}

	// Second Toggle must end gracefully (Finishing -> trailing text -> Idle).
	ctrl.Toggle()
	var end State
	select {
	case end = <-idleState:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Idle phase")
	}

	if end.Message != "听写完成" {
		t.Fatalf("final message = %q, want %q", end.Message, "听写完成")
	}
	if got := target.content(); got != "你好，世界。" {
		t.Fatalf("typed text = %q, want %q", got, "你好，世界。")
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Contains(phases, Finishing) {
		t.Fatalf("expected Finishing phase in %v", phases)
	}
	if len(levels) == 0 || levels[len(levels)-1] != 0 {
		t.Fatalf("expected level reset to 0 on exit, got %v", levels)
	}
}

func TestControllerAbortAndFocusLost(t *testing.T) {
	t.Run("StopAbortsImmediately", func(t *testing.T) {
		target := newMockTarget()
		started := make(chan struct{})
		idle := make(chan State, 1)
		ctrl := &Controller{
			Acquire: func() (desktop.Target, error) { return target, nil },
			Config:  func() config.Config { return config.Config{} },
			OnState: func(s State) {
				if s.Phase == Idle {
					idle <- s
				}
			},
			Recognize: func(ctx context.Context, _ config.Config, _ time.Duration, _ provider.Recorder, _ func(string, int), ready func()) error {
				ready()
				close(started)
				<-ctx.Done()
				return nil
			},
		}
		ctrl.Start()
		<-started
		ctrl.Stop()
		select {
		case end := <-idle:
			if end.Message != "已停止" {
				t.Fatalf("message = %q, want 已停止", end.Message)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for Stop")
		}
	})

	t.Run("TargetLostReportsReason", func(t *testing.T) {
		target := newMockTarget()
		started := make(chan struct{})
		idle := make(chan State, 1)
		ctrl := &Controller{
			Acquire: func() (desktop.Target, error) { return target, nil },
			Config:  func() config.Config { return config.Config{} },
			OnState: func(s State) {
				if s.Phase == Idle {
					idle <- s
				}
			},
			Recognize: func(ctx context.Context, _ config.Config, _ time.Duration, _ provider.Recorder, _ func(string, int), ready func()) error {
				ready()
				close(started)
				<-ctx.Done()
				return nil
			},
		}
		ctrl.Start()
		<-started
		target.closeWith("窗口已切换")
		select {
		case end := <-idle:
			if end.Message != "窗口已切换" {
				t.Fatalf("message = %q, want 窗口已切换", end.Message)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for target loss")
		}
	})

	t.Run("SilenceErrorSurfacesMessage", func(t *testing.T) {
		target := newMockTarget()
		idle := make(chan State, 1)
		ctrl := &Controller{
			Acquire: func() (desktop.Target, error) { return target, nil },
			Config:  func() config.Config { return config.Config{} },
			OnState: func(s State) {
				if s.Phase == Idle {
					idle <- s
				}
			},
			Recognize: func(context.Context, config.Config, time.Duration, provider.Recorder, func(string, int), func()) error {
				return provider.ErrSilence
			},
		}
		ctrl.Start()
		select {
		case end := <-idle:
			if end.Message != provider.ErrSilence.Error() {
				t.Fatalf("message = %q, want %q", end.Message, provider.ErrSilence.Error())
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for silence exit")
		}
	})
}
