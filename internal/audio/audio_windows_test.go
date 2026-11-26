package audio

import (
	"context"
	"encoding/binary"
	"math"
	"os"
	"testing"
	"time"
	"unsafe"

	"github.com/KotoType/KotoType/internal/winapi"
)

func TestAECMediaBufferRefCount(t *testing.T) {
	buf, err := allocAECBuffer(256)
	if err != nil {
		t.Fatal(err)
	}
	addr := uintptr(unsafe.Pointer(buf))
	if lookupAECBuf(addr) != buf {
		t.Fatal("allocated AEC buffer was not registered")
	}
	if refs := aecBufAddRef(addr); refs != 2 {
		t.Fatalf("AddRef = %d, want 2", refs)
	}
	if hr := aecBufSetLength(addr, 128); hr != 0 {
		t.Fatalf("SetLength(128) = 0x%x, want 0", hr)
	}
	if hr := aecBufSetLength(addr, 512); hr == 0 {
		t.Fatal("SetLength beyond maxLen must fail")
	}
	// Dropping the caller's reference must keep unmanaged memory alive while COM still holds a ref.
	if refs := aecBufRelease(addr); refs != 1 {
		t.Fatalf("first Release = %d, want 1", refs)
	}
	if lookupAECBuf(addr) != buf {
		t.Fatal("buffer freed prematurely while refcount was 1")
	}
	if refs := aecBufRelease(addr); refs != 0 {
		t.Fatalf("final Release = %d, want 0", refs)
	}
	if lookupAECBuf(addr) != nil {
		t.Fatal("buffer stayed registered after refcount reached 0")
	}
}

func TestLevel(t *testing.T) {
	if got := Level(nil); got != 0 {
		t.Fatalf("Level(nil) = %v, want 0", got)
	}
	silent := make([]byte, 1280)
	if got := Level(silent); got != 0 {
		t.Fatalf("Level(silent) = %v, want 0", got)
	}
	full := make([]byte, 64)
	for i := 0; i < len(full); i += 2 {
		binary.LittleEndian.PutUint16(full[i:], uint16(math.MaxInt16))
	}
	if got := Level(full); got < 0.99 {
		t.Fatalf("Level(full-scale) = %v, want ~1", got)
	}
}

func TestStreamChunks(t *testing.T) {
	t.Run("SplitsAndCancels", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		chunks := make(chan []byte, 4)
		calls := 0
		err := streamChunks(ctx, chunks, func(pending []byte) ([]byte, error) {
			calls++
			switch calls {
			case 1:
				return append(pending, make([]byte, 640)...), nil
			case 2:
				return append(pending, make([]byte, 1920)...), nil
			default:
				cancel()
				return pending, nil
			}
		})
		if err != nil {
			t.Fatalf("streamChunks returned error: %v", err)
		}
		if len(chunks) != 2 {
			t.Fatalf("got %d chunks, want 2", len(chunks))
		}
		for i := range 2 {
			if c := <-chunks; len(c) != 1280 {
				t.Fatalf("chunk %d length = %d, want 1280", i, len(c))
			}
		}
	})

	t.Run("BackpressureError", func(t *testing.T) {
		chunks := make(chan []byte, 1)
		chunks <- make([]byte, 1280)
		err := streamChunks(context.Background(), chunks, func(pending []byte) ([]byte, error) {
			return append(pending, make([]byte, 1280)...), nil
		})
		if err == nil {
			t.Fatal("expected overflow error when chunks channel is full")
		}
	})
}

func TestAECCaptureAndDuck(t *testing.T) {
	if os.Getenv("KOTOTYPE_LIVE_AUDIO") == "" {
		t.Skip("set KOTOTYPE_LIVE_AUDIO=1 to run live audio hardware and volume ducking tests")
	}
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
