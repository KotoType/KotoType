package session

import (
	"context"
	"image"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KotoType/KotoType/internal/config"
	"github.com/KotoType/KotoType/internal/desktop"
	"github.com/KotoType/KotoType/internal/provider"
)

type mockTarget struct {
	mu       sync.Mutex
	text     string
	done     chan struct{}
	reason   string
	released bool
	once     sync.Once
}

func newMockTarget() *mockTarget {
	return &mockTarget{done: make(chan struct{})}
}

func (m *mockTarget) Compose(text string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.text = text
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
	return m.text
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

func TestControllerStartDoesNotHoldMutexDuringAcquireOrWait(t *testing.T) {
	t.Run("StopToggleAndConcurrentStartDuringSlowAcquire", func(t *testing.T) {
		target1 := newMockTarget()
		target2 := newMockTarget()
		acquireEntered := make(chan struct{})
		releaseAcquire := make(chan struct{})
		var acquireCalls atomic.Int32
		var recognizeCalls atomic.Int32
		secondIdle := make(chan State, 1)

		ctrl := &Controller{
			Acquire: func() (desktop.Target, error) {
				if acquireCalls.Add(1) == 1 {
					close(acquireEntered)
					<-releaseAcquire
					return target1, nil
				}
				return target2, nil
			},
			Config: func() config.Config { return config.Config{} },
			OnState: func(s State) {
				if s.Phase == Idle {
					select {
					case secondIdle <- s:
					default:
					}
				}
			},
			Recognize: func(_ context.Context, _ config.Config, _ time.Duration, _ provider.Recorder, _ func(string, int), ready func()) error {
				recognizeCalls.Add(1)
				ready()
				return nil
			},
		}

		startDone := make(chan struct{})
		go func() {
			defer close(startDone)
			ctrl.Start()
		}()

		select {
		case <-acquireEntered:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for Acquire to start")
		}

		// Concurrent Start, Toggle, and Stop must return immediately without waiting on Acquire.
		nonBlocking := make(chan struct{})
		go func() {
			defer close(nonBlocking)
			ctrl.Start()
			ctrl.Toggle()
			ctrl.Stop()
		}()
		select {
		case <-nonBlocking:
		case <-time.After(200 * time.Millisecond):
			t.Fatal("Start/Toggle/Stop blocked while Acquire was in flight")
		}

		close(releaseAcquire)
		select {
		case <-startDone:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for aborted Start to return")
		}

		if got := acquireCalls.Load(); got != 1 {
			t.Fatalf("Acquire called %d times, want 1", got)
		}
		if got := recognizeCalls.Load(); got != 0 {
			t.Fatalf("Recognize called %d times after Stop during Acquire, want 0", got)
		}
		target1.mu.Lock()
		released := target1.released
		target1.mu.Unlock()
		if !released {
			t.Fatal("target acquired before Stop was not released")
		}

		// Controller must remain usable for a subsequent Start.
		ctrl.Start()
		select {
		case end := <-secondIdle:
			if end.Message != "听写完成" {
				t.Fatalf("second session message = %q, want 听写完成", end.Message)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for subsequent Start to finish")
		}
		if got := recognizeCalls.Load(); got != 1 {
			t.Fatalf("Recognize called %d times after second Start, want 1", got)
		}
	})

	t.Run("WaitingForPreviousFinishDoesNotDeadlockStop", func(t *testing.T) {
		idleEntered := make(chan struct{})
		releaseIdle := make(chan struct{})
		var idleOnce sync.Once
		var acquireCalls atomic.Int32

		ctrl := &Controller{
			Acquire: func() (desktop.Target, error) {
				acquireCalls.Add(1)
				return newMockTarget(), nil
			},
			Config: func() config.Config { return config.Config{} },
			OnState: func(s State) {
				if s.Phase == Idle {
					idleOnce.Do(func() {
						close(idleEntered)
						<-releaseIdle
					})
				}
			},
			Recognize: func(_ context.Context, _ config.Config, _ time.Duration, _ provider.Recorder, _ func(string, int), ready func()) error {
				ready()
				return nil
			},
		}

		ctrl.Start()
		select {
		case <-idleEntered:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for first session Idle callback")
		}

		// First session has cleared c.abort but has not closed done yet.
		// Start() now blocks on <-prev; Stop() must not block on c.mu.
		start2Done := make(chan struct{})
		go func() {
			defer close(start2Done)
			ctrl.Start()
		}()

		// Give Start() a moment to enter <-prev, then verify Stop() returns promptly.
		time.Sleep(20 * time.Millisecond)
		stopDone := make(chan struct{})
		go func() {
			defer close(stopDone)
			ctrl.Stop()
		}()
		select {
		case <-stopDone:
		case <-time.After(200 * time.Millisecond):
			t.Fatal("Stop blocked while Start waited on previous session finish")
		}

		close(releaseIdle)
		select {
		case <-start2Done:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for second Start to exit")
		}
		if got := acquireCalls.Load(); got != 1 {
			t.Fatalf("Acquire called %d times, want 1 (aborted before second Acquire)", got)
		}
	})
}
