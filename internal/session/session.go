// Package session runs one dictation at a time: lock the focused field, stream
// the microphone to the recognizer and keep the field in sync with the
// transcript. It is platform independent; the platform parts come in through
// Controller.
package session

import (
	"context"
	"errors"
	"image"
	"sync"
	"time"

	"github.com/KotoType/KotoType/internal/audio"
	"github.com/KotoType/KotoType/internal/config"
	"github.com/KotoType/KotoType/internal/desktop"
	"github.com/KotoType/KotoType/internal/provider"
)

type Phase int

const (
	Idle Phase = iota
	Connecting
	Listening
	Finishing // The microphone is closed; the last result is still coming.
)

type State struct {
	Phase   Phase
	Message string          // For Idle: why the last dictation ended.
	Text    string          // Raw transcript of the current dictation, unconfirmed words included.
	Anchor  image.Rectangle // Where the text goes, for placing the floating bar.
	Placed  bool            // Anchor is meaningful.
}

type Controller struct {
	Acquire   func() (desktop.Target, error)
	Recognize func(ctx context.Context, cfg config.Config, endPause time.Duration, record provider.Recorder, onText func(string, int), ready func()) error
	Config    func() config.Config // Read at the start of each dictation.
	OnState   func(State)          // Called from arbitrary goroutines.
	OnLevel   func(float64)        // Optional lock-free microphone level sink (0..1).

	mu       sync.Mutex
	starting bool
	aborted  bool
	abort    context.CancelFunc // Stop typing at once.
	finish   context.CancelFunc // Close the microphone, still type the last result.
	finished chan struct{}
}

// Toggle starts a dictation, or ends the running one gracefully.
func (c *Controller) Toggle() {
	c.mu.Lock()
	finish := c.finish
	c.mu.Unlock()
	if finish != nil {
		finish()
	} else {
		c.Start()
	}
}

// Stop ends the running dictation without waiting for pending results.
func (c *Controller) Stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.starting {
		c.aborted = true
	}
	if c.abort != nil {
		c.abort()
	}
}

func (c *Controller) Start() {
	c.mu.Lock()
	if c.starting || c.abort != nil {
		c.mu.Unlock()
		return
	}
	c.starting = true
	c.aborted = false
	prev := c.finished
	c.mu.Unlock()

	cleared := false
	defer func() {
		if !cleared {
			c.mu.Lock()
			c.starting = false
			c.mu.Unlock()
		}
	}()

	// The previous capture must have released the microphone.
	if prev != nil {
		<-prev
	}
	c.mu.Lock()
	aborted := c.aborted
	c.mu.Unlock()
	if aborted {
		return
	}

	target, err := c.Acquire()
	if err != nil {
		c.mu.Lock()
		aborted = c.aborted
		c.starting = false
		cleared = true
		c.mu.Unlock()
		if !aborted {
			c.OnState(State{Phase: Idle, Message: err.Error()})
		}
		return
	}

	c.mu.Lock()
	if c.aborted {
		c.starting = false
		cleared = true
		c.mu.Unlock()
		target.Release()
		return
	}
	ctx, abort := context.WithCancel(context.Background())
	listening, finish := context.WithCancel(ctx)
	done := make(chan struct{})
	c.starting = false
	cleared = true
	c.abort, c.finish, c.finished = abort, finish, done
	c.mu.Unlock()

	go func() {
		defer close(done)
		message := c.run(ctx, listening, target)
		target.Release()
		abort()
		c.mu.Lock()
		c.abort, c.finish = nil, nil
		c.mu.Unlock()
		c.OnState(State{Phase: Idle, Message: message})
	}()
}

// run dictates until ctx ends (abort) or listening ends and the recognizer has
// delivered its last result. It returns why the dictation ended.
func (c *Controller) run(ctx, listening context.Context, target desktop.Target) string {
	cfg := c.Config()
	anchor, placed := target.Anchor()
	var mu sync.Mutex
	state := State{Phase: Connecting, Anchor: anchor, Placed: placed}
	publish := func(change func(*State)) {
		anchor, placed := target.Anchor()
		mu.Lock()
		if placed {
			state.Anchor, state.Placed = anchor, true
		}
		change(&state)
		s := state
		mu.Unlock()
		c.OnState(s)
	}
	publish(func(*State) {})
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-target.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	setLevel := func(v float64) {
		if c.OnLevel != nil {
			c.OnLevel(v)
		}
	}
	defer setLevel(0)
	go func() {
		select {
		case <-listening.Done():
			if ctx.Err() == nil {
				setLevel(0)
				publish(func(s *State) { s.Phase = Finishing })
			}
		case <-ctx.Done():
		}
	}()
	if cfg.DuckVolumeEnabled() {
		defer audio.Duck()()
	}
	endPause, _ := time.ParseDuration(cfg.AutoStop)
	writer := typist{
		target:       target,
		confirmed:    cfg.Typing == TypingConfirmed,
		punctuation:  cfg.Punctuation,
		replacements: cfg.Replacements,
	}
	var typeErr error
	err := c.Recognize(ctx, cfg, endPause, func(recCtx context.Context, send func([]byte) error, ready func()) error {
		// Capture follows both listening (user stopped speaking) and recCtx
		// (provider finished early, e.g. EndPause or ErrSilence).
		captureCtx, stopCapture := context.WithCancel(listening)
		defer stopCapture()
		stopOnRec := context.AfterFunc(recCtx, stopCapture)
		defer stopOnRec()
		return audio.Capture(captureCtx, cfg.Microphone, cfg.EchoCancelEnabled(), func(pcm []byte) error {
			setLevel(audio.Level(pcm))
			return send(pcm)
		}, ready)
	}, func(text string, stable int) {
		publish(func(s *State) { s.Text = text })
		if typeErr == nil {
			if typeErr = writer.update(text, stable); typeErr != nil {
				cancel()
			}
		}
	}, func() {
		publish(func(s *State) { s.Phase = Listening })
	})
	select {
	case <-target.Done():
		return target.Reason()
	default:
	}
	switch {
	case typeErr != nil:
		return typeErr.Error()
	case errors.Is(err, provider.ErrSilence):
		return err.Error()
	case err != nil:
		return "识别中断：" + err.Error()
	case ctx.Err() != nil:
		return "已停止"
	}
	return "听写完成"
}
