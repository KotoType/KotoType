package desktop

import (
	"image"
	"runtime"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/KotoType/KotoType/internal/tip"
)

func TestTipCaretRectSingleRoundTrip(t *testing.T) {
	want := windows.Rect{Left: -1920, Top: 420, Right: -1918, Bottom: 444}
	ready := make(chan uintptr, 1)
	stop := make(chan struct{})
	done := make(chan struct{})

	// Run a fake TIP message-only window on its own UI thread mimicking kototype_tip.cpp.
	go func() {
		defer close(done)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		mod, _, _ := getModuleHandle.Call(0)
		className := windows.StringToUTF16Ptr("KotoTypeFakeTipTest")
		var tipHwnd uintptr
		proc := syscall.NewCallback(func(hwnd, message, wParam, lParam uintptr) uintptr {
			if message == 0x4a && lParam != 0 {
				cds := (*copyDataStruct)(*(*unsafe.Pointer)(unsafe.Pointer(&lParam)))
				if cds.Command == tip.CmdMagic|tipCaret && wParam != 0 {
					reply := copyDataStruct{
						Command: tip.CmdMagic | tipCaret,
						Size:    uint32(unsafe.Sizeof(want)),
						Data:    unsafe.Pointer(&want),
					}
					var ignored uintptr
					sendMessageTimeout.Call(wParam, 0x4a, hwnd, uintptr(unsafe.Pointer(&reply)), 0x2, 200, uintptr(unsafe.Pointer(&ignored)))
					return 1
				}
			}
			r, _, _ := defWindowProc.Call(hwnd, message, wParam, lParam)
			return r
		})
		wc := struct {
			Size       uint32
			Style      uint32
			WndProc    uintptr
			ClsExtra   int32
			WndExtra   int32
			Instance   uintptr
			Icon       uintptr
			Cursor     uintptr
			Background uintptr
			MenuName   *uint16
			ClassName  *uint16
			IconSm     uintptr
		}{WndProc: proc, Instance: mod, ClassName: className}
		wc.Size = uint32(unsafe.Sizeof(wc))
		registerClassEx.Call(uintptr(unsafe.Pointer(&wc)))

		tipHwnd, _, _ = createWindowEx.Call(0, uintptr(unsafe.Pointer(className)), 0, 0, 0, 0, 0, 0, ^uintptr(2), 0, mod, 0)
		if tipHwnd == 0 {
			ready <- 0
			return
		}
		defer destroyWindow.Call(tipHwnd)
		ready <- tipHwnd

		tid := windows.GetCurrentThreadId()
		go func() {
			<-stop
			postThreadMessage.Call(uintptr(tid), 0x12, 0, 0) // WM_QUIT
		}()

		var m struct {
			window  uintptr
			message uint32
			_       [36]byte
		}
		for {
			if r, _, _ := getMessage.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0); int32(r) <= 0 {
				return
			}
			// No Translate/Dispatch needed for synchronous SendMessageTimeoutW,
			// which Windows delivers directly inside GetMessageW.
		}
	}()

	fakeTip := <-ready
	if fakeTip == 0 {
		t.Fatal("failed to create fake TIP window")
	}
	defer func() {
		close(stop)
		<-done
	}()

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	tipReplyWnd = createTipReplyWindow()
	if tipReplyWnd == 0 {
		t.Fatal("createTipReplyWindow failed")
	}
	defer func() {
		destroyTipReplyWindow(tipReplyWnd)
		tipReplyWnd = 0
	}()

	got, exact, ok := tipCaretRect(fakeTip)
	if !ok || !exact {
		t.Fatalf("tipCaretRect = (%v, exact=%v, ok=%v), want exact=true ok=true", got, exact, ok)
	}
	wantImg := image.Rect(int(want.Left), int(want.Top), int(want.Right), int(want.Bottom))
	if got != wantImg {
		t.Fatalf("tipCaretRect = %v, want %v", got, wantImg)
	}
}
