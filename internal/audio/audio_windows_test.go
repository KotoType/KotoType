package audio

import (
	"context"
	"testing"
	"time"

	"github.com/KotoType/KotoType/internal/winapi"
)

func TestAECCaptureAndDuck(t *testing.T) {
	restore := Duck()
	restore()

	// Verify Voice Capture DSP (CLSID_CWMAudioAEC) initializes and streams directly.
	ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer cancel()
	chunks := make(chan []byte, 32)
	readyCalled := false
	err := withEnumerator(func(e *winapi.Object) error {
		return recordAEC(ctx, e, "", chunks, func() { readyCalled = true })
	})
	if err != nil {
		t.Fatalf("recordAEC directly failed: %v", err)
	}
	if !readyCalled {
		t.Fatal("recordAEC ready callback was not called")
	}
	close(chunks)
	gotBytes := 0
	for c := range chunks {
		gotBytes += len(c)
	}
	if gotBytes == 0 {
		t.Fatal("recordAEC captured 0 bytes")
	}
	t.Logf("Voice Capture DSP (AEC) directly captured %d bytes", gotBytes)
}
