package desktop

import (
	"image"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/KotoType/KotoType/internal/tip"
)

// The KotoType text service (tip/kototype_tip.cpp) is a TSF speech TIP that TSF
// loads into applications next to the keyboard IME. On every thread that gets
// a text focus it keeps a message-only window; commands sent to that window
// run on the application's UI thread, where the service edits the field as a
// composition. It is the only way text is written.

var (
	findWindowEx                = user32.NewProc("FindWindowExW")
	sendMessageTimeout          = user32.NewProc("SendMessageTimeoutW")
	registerClassEx             = user32.NewProc("RegisterClassExW")
	createWindowEx              = user32.NewProc("CreateWindowExW")
	destroyWindow               = user32.NewProc("DestroyWindow")
	defWindowProc               = user32.NewProc("DefWindowProcW")
	changeWindowMessageFilterEx = user32.NewProc("ChangeWindowMessageFilterEx")
	getModuleHandle             = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW")
	tipClass                    = windows.StringToUTF16Ptr(tip.WindowClass)
	tipReplyClass               = windows.StringToUTF16Ptr("KotoTypeTipReply")
	tipReplyClassOnce           sync.Once
)

// Commands of the text service window, see tip/kototype_tip.cpp.
const (
	tipQuery   = 1 // -> generation<<2 | state (1 editable, 2 not writable, 0 no text focus)
	tipCompose = 2 // show text as the composition
	tipCommit  = 3 // replace the composition with text, if any, and end it
	tipCaret   = 4 // read selection (1) or view (2) rect and send 16-byte RECT back to reply HWND
)

type copyDataStruct struct {
	Command uintptr
	Size    uint32
	Data    unsafe.Pointer
}

// Reply window state accessed exclusively on the desktop worker thread.
var (
	tipReplyWnd    uintptr
	caretReplyTip  uintptr
	caretReplyRect windows.Rect
	caretReplyGot  bool
)

var tipReplyCallback = syscall.NewCallback(func(hwnd, message, wParam, lParam uintptr) uintptr {
	if message == 0x4a && caretReplyTip != 0 && wParam == caretReplyTip && lParam != 0 {
		cds := (*copyDataStruct)(*(*unsafe.Pointer)(unsafe.Pointer(&lParam)))
		if cds.Command == tip.CmdMagic|tipCaret && cds.Size == uint32(unsafe.Sizeof(caretReplyRect)) && cds.Data != nil {
			caretReplyRect = *(*windows.Rect)(cds.Data)
			caretReplyGot = true
			return 1
		}
	}
	r, _, _ := defWindowProc.Call(hwnd, message, wParam, lParam)
	return r
})

func createTipReplyWindow() uintptr {
	mod, _, _ := getModuleHandle.Call(0)
	tipReplyClassOnce.Do(func() {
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
		}{
			WndProc:   tipReplyCallback,
			Instance:  mod,
			ClassName: tipReplyClass,
		}
		wc.Size = uint32(unsafe.Sizeof(wc))
		registerClassEx.Call(uintptr(unsafe.Pointer(&wc)))
	})
	hwnd, _, _ := createWindowEx.Call(0, uintptr(unsafe.Pointer(tipReplyClass)), 0, 0, 0, 0, 0, 0, ^uintptr(2), 0, mod, 0) // HWND_MESSAGE
	if hwnd != 0 {
		// Allow lower-integrity target apps to send back the 16-byte caret RECT
		// when kototype.exe itself is running elevated.
		changeWindowMessageFilterEx.Call(hwnd, 0x4a, 1, 0) // WM_COPYDATA, MSGFLT_ALLOW
	}
	return hwnd
}

func destroyTipReplyWindow(hwnd uintptr) {
	if hwnd != 0 {
		destroyWindow.Call(hwnd)
	}
}

type guiThreadInfo struct {
	Size, Flags                                         uint32
	Active, Focus, Capture, MenuOwner, MoveSize, CaretW uintptr
	Caret                                               windows.Rect
}

func threadInfo(window uintptr) (guiThreadInfo, bool) {
	thread, _, _ := getThreadProcess.Call(window, 0)
	info := guiThreadInfo{}
	info.Size = uint32(unsafe.Sizeof(info))
	r, _, _ := getGUIThreadInfo.Call(thread, uintptr(unsafe.Pointer(&info)))
	return info, r != 0
}

func findTipByClass(thread uintptr, class *uint16) uintptr {
	var hwnd uintptr
	for {
		hwnd, _, _ = findWindowEx.Call(^uintptr(2), hwnd, uintptr(unsafe.Pointer(class)), 0) // HWND_MESSAGE
		if hwnd == 0 {
			return 0
		}
		if t, _, _ := getThreadProcess.Call(hwnd, 0); t == thread {
			return hwnd
		}
	}
}

// findTip returns the text service window on the thread that owns the
// keyboard focus of window, preferring this build's versioned window class.
func findTip(window uintptr) uintptr {
	owner := window
	if info, ok := threadInfo(window); ok && info.Focus != 0 {
		owner = info.Focus // Another thread may have attached its input.
	}
	thread, _, _ := getThreadProcess.Call(owner, 0)
	return findTipByClass(thread, tipClass)
}

// tipSend delivers a command and returns its answer; ok is false when the
// application did not answer in time.
func tipSend(tipWnd, command uintptr, text string) (answer uintptr, ok bool) {
	return tipSendWithReply(tipWnd, 0, command, text, 0x1|0x2) // SMTO_BLOCK | SMTO_ABORTIFHUNG
}

func tipSendWithReply(tipWnd, replyWnd, command uintptr, text string, flags uintptr) (answer uintptr, ok bool) {
	chars := utf16.Encode([]rune(text))
	data := copyDataStruct{Command: tip.CmdMagic | command, Size: uint32(len(chars) * 2)}
	if len(chars) > 0 {
		data.Data = unsafe.Pointer(&chars[0])
	}
	r, _, _ := sendMessageTimeout.Call(tipWnd, 0x4a, replyWnd, uintptr(unsafe.Pointer(&data)), flags, 500, uintptr(unsafe.Pointer(&answer)))
	return answer, r != 0
}

// tipCaretRect asks the text service for the focused selection's screen rect
// (exact=true) or the text view's screen rect (exact=false) in a single RPC.
func tipCaretRect(service uintptr) (rect image.Rectangle, exact bool, ok bool) {
	if tipReplyWnd == 0 {
		return image.Rectangle{}, false, false
	}
	caretReplyTip = service
	caretReplyGot = false
	defer func() { caretReplyTip = 0 }()
	// Omit SMTO_BLOCK so Windows can dispatch the TIP's synchronous WM_COPYDATA
	// reply back into tipReplyWnd on this worker thread without deadlocking.
	kind, sent := tipSendWithReply(service, tipReplyWnd, tipCaret, "", 0x2) // SMTO_ABORTIFHUNG
	if !sent || kind == 0 || !caretReplyGot {
		return image.Rectangle{}, false, false
	}
	left, top := int(caretReplyRect.Left), int(caretReplyRect.Top)
	right, bottom := int(caretReplyRect.Right), int(caretReplyRect.Bottom)
	return image.Rect(left, top, max(right, left+1), max(bottom, top+1)), kind == 1, true
}
