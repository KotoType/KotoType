package ui

import (
	"image"
	"math"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/KotoType/KotoType/internal/audio"
	"github.com/KotoType/KotoType/internal/config"
	"github.com/KotoType/KotoType/internal/desktop"
	"github.com/KotoType/KotoType/internal/session"
)

// The floating bar never takes focus (WS_EX_NOACTIVATE + MA_NOACTIVATE), so
// clicking or resizing it leaves the caret in the destination app, like Win+H.

const (
	barDefaultW, barDefaultH = 380, 50 // Default compact size at 96 DPI.
	barMiniSize              = 26      // 24 DIP circle + 1 DIP margin on each side for smooth antialiasing.
	barMinW, barMaxW         = 190, 900
	barMinH, barMaxH         = 48, 360
	barResizeGrip            = 6 // Edge hit margin in DIPs.
	hideTimer                = 1
	pulseTimer               = 2
	pulseInterval            = 50 // 20 fps breathing animation to keep software D2D CPU usage low.
)

const (
	hitNone = iota
	hitMic
	hitSettings
	hitClose
)

const (
	edgeLeft = 1 << iota
	edgeRight
	edgeTop
	edgeBottom
)

type barState struct {
	hwnd            uintptr
	winEventHook    uintptr
	dpi             int // Scale of the monitor the bar is on.
	curW, curH      int // Current logical size in 96-DPI DIPs.
	state           session.State
	text            string    // Last transcript; survives the dictation ending.
	pulseStart      time.Time // Start time of the listening breathing animation.
	smoothLevel     float32   // Smoothed microphone level (0..1) sampled by the pulse timer.
	hover           int
	pressed         int
	resizeEdge      int // Non-zero bitmask of edge* while dragging an edge.
	resizeStartPt   point
	resizeStartRect windows.Rect
	miniPressed     bool
	miniDragging    bool
	miniDragStartPt point
	miniWinStartPt  point
	closed          bool    // The user closed the bar mid-dictation; stay hidden until it has ended.
	userMoved       bool    // The user manually dragged the bar during this dictation.
	owner           uintptr // Window the bar is about; 0 when shown from the tray.
	canvas          *canvas
	tailSrc         string
	tailW, tailH    float32
	tailFitted      string
}

var (
	bar             barState
	barForegroundCB = syscall.NewCallback(barForeground)
)

func px(v int) int32 { return int32(v * bar.dpi / 96) }

func clampBarSize(w, h int) (int, int) {
	if w <= 0 {
		w = barDefaultW
	}
	if h <= 0 {
		h = barDefaultH
	}
	return max(barMinW, min(w, barMaxW)), max(barMinH, min(h, barMaxH))
}

func barMini() bool { return app.cfg.MiniBar() }

func barSize() (int, int) {
	if barMini() {
		return barMiniSize, barMiniSize
	}
	return bar.curW, bar.curH
}

func barMicCenter() image.Point {
	if barMini() {
		return image.Pt(barMiniSize/2, barMiniSize/2)
	}
	return image.Pt(25, bar.curH/2)
}

func barButtonBoxes() (closeR, settingsR image.Rectangle) {
	top := (bar.curH - 24) / 2
	if bar.curH > 72 {
		top = 10
	}
	closeRight := bar.curW - 8
	closeLeft := closeRight - 24
	setRight := closeLeft - 2
	setLeft := setRight - 24
	return image.Rect(closeLeft, top, closeRight, top+24), image.Rect(setLeft, top, setRight, top+24)
}

func createBar() {
	bar.curW, bar.curH = clampBarSize(app.cfg.BarWidth, app.cfg.BarHeight)
	bar.hwnd, _, _ = createWindow.Call(wsExTopmost|wsExToolWin|wsExNoActive, uintptr(unsafe.Pointer(str("KotoTypeBar"))), uintptr(unsafe.Pointer(str("KotoType"))), wsPopup,
		0, 0, 0, 0, 0, 0, app.instance, 0)
	round := int32(2) // DWMWCP_ROUND: Windows 11 rounded corners, border and shadow.
	dwmSetAttribute.Call(bar.hwnd, 33, uintptr(unsafe.Pointer(&round)), 4)
	styleFrame(bar.hwnd, false)
	bar.canvas = newCanvas(bar.hwnd, 96)
	setBarDPI(96)
}

func unhookBarForeground() {
	if bar.winEventHook != 0 {
		unhookWinEvent.Call(bar.winEventHook)
		bar.winEventHook = 0
	}
}

func syncBarForegroundHook() {
	if visible(bar.hwnd) && bar.owner != 0 {
		if bar.winEventHook == 0 {
			// EVENT_SYSTEM_FOREGROUND, delivered to this thread's message loop
			// (WINEVENT_OUTOFCONTEXT | WINEVENT_SKIPOWNPROCESS).
			bar.winEventHook, _, _ = setWinEventHook.Call(3, 3, 0, barForegroundCB, 0, 0, 0x2)
		}
		return
	}
	unhookBarForeground()
}

// barForeground puts the bar away as soon as the user switches away from the
// window it is about. The event's own window is not trusted (apps report
// helper windows, see desktop's foreground hook); the real foreground is
// checked instead. The taskbar does not count, so the tray icon still works.
func barForeground(_, _, _, _, _, _, _ uintptr) uintptr {
	foreground, _, _ := getForeground.Call()
	if bar.owner == 0 || foreground == 0 || foreground == bar.owner || !visible(bar.hwnd) {
		return 0
	}
	var class [64]uint16
	getClassName.Call(foreground, uintptr(unsafe.Pointer(&class[0])), uintptr(len(class)))
	switch windows.UTF16ToString(class[:]) {
	case "Shell_TrayWnd", "Shell_SecondaryTrayWnd", "NotifyIconOverflowWindow", "TopLevelWindowForOverflowXamlIsland":
		return 0
	}
	closeBar()
	return 0
}

func hideBar() {
	unhookBarForeground()
	killTimer.Call(bar.hwnd, hideTimer)
	killTimer.Call(bar.hwnd, pulseTimer)
	bar.pulseStart = time.Time{}
	bar.smoothLevel = 0
	stopListeningSound()
	bar.owner = 0
	showWindow.Call(bar.hwnd, swHide)
	bar.canvas.release()
	trimIdleMemory()
}

// closeBar ends the dictation and hides the bar until the next one starts.
func closeBar() {
	bar.closed = bar.state.Phase != session.Idle
	go app.opts.Stop()
	hideBar()
}

// applyBarShape switches between per-pixel alpha glass composition (for the
// antialiased circular mini indicator) and the Windows 11 rounded DWM frame.
func applyBarShape() {
	if bar.hwnd == 0 {
		return
	}
	if barMini() {
		noRound := int32(1)            // DWMWCP_DONOTROUND
		noBorder := uint32(0xfffffffe) // DWMWA_COLOR_NONE
		dwmSetAttribute.Call(bar.hwnd, 33, uintptr(unsafe.Pointer(&noRound)), 4)
		dwmSetAttribute.Call(bar.hwnd, 34, uintptr(unsafe.Pointer(&noBorder)), 4)
		margins := [4]int32{-1, -1, -1, -1}
		dwmExtendFrame.Call(bar.hwnd, uintptr(unsafe.Pointer(&margins)))
		return
	}
	margins := [4]int32{0, 0, 0, 0}
	dwmExtendFrame.Call(bar.hwnd, uintptr(unsafe.Pointer(&margins)))
	defaultBorder := uint32(0xffffffff) // DWMWA_COLOR_DEFAULT
	round := int32(2)                   // DWMWCP_ROUND: Windows 11 rounded corners, border and shadow.
	dwmSetAttribute.Call(bar.hwnd, 34, uintptr(unsafe.Pointer(&defaultBorder)), 4)
	dwmSetAttribute.Call(bar.hwnd, 33, uintptr(unsafe.Pointer(&round)), 4)
}

// setBarDPI sizes the bar for the monitor it is on.
func setBarDPI(dpi int) {
	if dpi == bar.dpi {
		return
	}
	bar.dpi = dpi
	bar.canvas.setDPI(dpi)
	w, h := barSize()
	setWindowPos.Call(bar.hwnd, 0, 0, 0, uintptr(px(w)), uintptr(px(h)), 0x2|0x4|0x10) // NOMOVE | NOZORDER | NOACTIVATE
	applyBarShape()
}

func syncBarStyle() {
	if bar.hwnd == 0 {
		return
	}
	if barMini() && bar.resizeEdge != 0 {
		finishBarResize(true)
	}
	w, h := barSize()
	setWindowPos.Call(bar.hwnd, 0, 0, 0, uintptr(px(w)), uintptr(px(h)), 0x2|0x4|0x10) // NOMOVE | NOZORDER | NOACTIVATE
	applyBarShape()
}

func barEdge(xPx, yPx int32) int {
	if barMini() {
		return 0
	}
	x, y := int(xPx)*96/bar.dpi, int(yPx)*96/bar.dpi
	edge := 0
	if x < barResizeGrip {
		edge |= edgeLeft
	} else if x >= bar.curW-barResizeGrip {
		edge |= edgeRight
	}
	if y < barResizeGrip {
		edge |= edgeTop
	} else if y >= bar.curH-barResizeGrip {
		edge |= edgeBottom
	}
	return edge
}

func barCursorID(edge int) uintptr {
	switch edge {
	case edgeLeft | edgeTop, edgeRight | edgeBottom:
		return 32642 // IDC_SIZENWSE
	case edgeRight | edgeTop, edgeLeft | edgeBottom:
		return 32643 // IDC_SIZENESW
	case edgeLeft, edgeRight:
		return 32644 // IDC_SIZEWE
	case edgeTop, edgeBottom:
		return 32645 // IDC_SIZENS
	default:
		return 32512 // IDC_ARROW
	}
}

func barHit(x, y int32) int {
	if barMini() {
		return hitMic
	}
	p := image.Pt(int(x)*96/bar.dpi, int(y)*96/bar.dpi)
	d := p.Sub(barMicCenter())
	if d.X*d.X+d.Y*d.Y <= 19*19 {
		return hitMic
	}
	closeBox, settingsBox := barButtonBoxes()
	switch {
	case p.In(settingsBox):
		return hitSettings
	case p.In(closeBox):
		return hitClose
	}
	return hitNone
}

// placeBar puts the bar just below the caret (or above it near the bottom of
// the screen), falling back to the bottom centre of the active monitor.
func placeBar(s session.State) {
	var monitor uintptr
	if s.Placed {
		monitor, _, _ = monitorFromPoint.Call(uintptr(uint32(s.Anchor.Min.X))|uintptr(uint32(s.Anchor.Min.Y))<<32, 2)
	} else {
		fg, _, _ := getForeground.Call()
		monitor, _, _ = monitorFromWindow.Call(fg, 2) // MONITOR_DEFAULTTONEAREST
	}
	var dpi, dpiY uint32
	getDpiForMonitor.Call(monitor, 0, uintptr(unsafe.Pointer(&dpi)), uintptr(unsafe.Pointer(&dpiY))) // MDT_EFFECTIVE_DPI
	setBarDPI(int(max(dpi, 96)))
	bw, bh := barSize()
	gapDIP := 12
	if barMini() {
		gapDIP = 4
	}
	w, h, gap := px(bw), px(bh), px(gapDIP)
	work := workArea(monitor)
	x, y := (work.Left+work.Right-w)/2, work.Bottom-h-px(48)
	if s.Placed {
		x = int32(s.Anchor.Min.X)
		switch {
		case int32(s.Anchor.Max.Y)+gap+h <= work.Bottom:
			y = int32(s.Anchor.Max.Y) + gap
		case int32(s.Anchor.Min.Y)-gap-h >= work.Top:
			y = int32(s.Anchor.Min.Y) - gap - h
		default:
			x = (work.Left + work.Right - w) / 2
		}
	}
	x = max(work.Left, min(x, work.Right-w))
	y = max(work.Top, min(y, work.Bottom-h))
	setWindowPos.Call(bar.hwnd, ^uintptr(0), uintptr(x), uintptr(y), 0, 0, 0x1|0x10) // HWND_TOPMOST, NOSIZE | NOACTIVATE
}

func showBarIdle() {
	if !visible(bar.hwnd) {
		placeBar(session.State{})
		bar.owner = 0
	}
	styleFrame(bar.hwnd, false)
	showWindow.Call(bar.hwnd, swShowNoActive)
	syncBarForegroundHook()
	invalidateRect.Call(bar.hwnd, 0, 0)
}

func applyState(s session.State) {
	was := bar.state.Phase
	prevText, prevMsg, prevAnchor := bar.text, bar.state.Message, bar.state.Anchor
	if was == session.Idle && s.Phase != session.Idle {
		if app.cfg.SoundEnabled() {
			play(startSound)
		}
		bar.text = ""
		bar.userMoved = false
		placeBar(s)
		bar.owner, _, _ = getForeground.Call()
	} else if s.Phase != session.Idle && s.Placed && !bar.userMoved &&
		(s.Anchor.Min.Y != prevAnchor.Min.Y || s.Anchor.Max.Y != prevAnchor.Max.Y) {
		// Caret wrapped onto a new line: follow it vertically so the bar never covers typed text.
		placeBar(s)
	}
	if was != session.Idle && s.Phase == session.Idle {
		stopListeningSound()
		if app.cfg.SoundEnabled() {
			play(stopSound)
		}
	}
	if s.Text != "" {
		bar.text = session.Format(s.Text, app.cfg.Punctuation, app.cfg.Replacements...)
	}
	bar.state = s
	if bar.closed {
		// The dictation being aborted still reports its last states.
		bar.closed = s.Phase != session.Idle
		return
	}
	if s.Phase == session.Listening && was != session.Listening {
		bar.pulseStart = time.Now()
		bar.smoothLevel = 0
		setTimer.Call(bar.hwnd, pulseTimer, pulseInterval, 0)
		startListeningSound(app.cfg.ListeningSound, app.cfg.SoundEnabled())
	} else if s.Phase != session.Listening && was == session.Listening {
		killTimer.Call(bar.hwnd, pulseTimer)
		bar.pulseStart = time.Time{}
		bar.smoothLevel = 0
		stopListeningSound()
	}
	if s.Phase == session.Idle {
		delay := app.cfg.HideDelayMs()
		// When delay is 0 and an active dictation just finished, hide immediately.
		if delay == 0 && was != session.Idle {
			hideBar()
			return
		}
		if delay == 0 {
			delay = config.DefaultHideDelayMs // Keep standalone error notices readable.
		}
		// Also surfaces "focus is not a text field" when nothing started.
		if !visible(bar.hwnd) {
			placeBar(s)
			bar.owner, _, _ = getForeground.Call()
		}
		setTimer.Call(bar.hwnd, hideTimer, delay, 0)
	} else {
		killTimer.Call(bar.hwnd, hideTimer)
	}
	// Skip level-only updates while listening so the bar only repaints on text
	// changes or the blink timer.
	if s.Phase == was && bar.text == prevText && s.Message == prevMsg && visible(bar.hwnd) {
		syncBarForegroundHook()
		return
	}
	styleFrame(bar.hwnd, false)
	showWindow.Call(bar.hwnd, swShowNoActive)
	syncBarForegroundHook()
	invalidateRect.Call(bar.hwnd, 0, 0)
}

func finishBarResize(release bool) {
	if bar.resizeEdge == 0 {
		return
	}
	bar.resizeEdge = 0
	if release {
		releaseCapture.Call()
	}
	if app.cfg.BarWidth != bar.curW || app.cfg.BarHeight != bar.curH {
		app.cfg.BarWidth, app.cfg.BarHeight = bar.curW, bar.curH
		saveConfig()
		if visible(settings.hwnd) {
			invalidateRect.Call(settings.hwnd, 0, 0)
		}
	}
}

func sampleBarLevel() float32 {
	raw := float32(math.Float64frombits(app.barLevelBits.Load()))
	if raw < 0 || math.IsNaN(float64(raw)) {
		raw = 0
	} else if raw > 1 {
		raw = 1
	}
	if raw > bar.smoothLevel {
		bar.smoothLevel += (raw - bar.smoothLevel) * 0.45
	} else {
		bar.smoothLevel *= 0.84
	}
	return bar.smoothLevel
}

func barMiniMenu() {
	var p point
	getCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	items := []popupItem{
		{label: "切换到默认样式", icon: "\ue737"},
		{label: "设置…", icon: "\ue713"},
		{separator: true},
		{label: "隐藏", icon: "\ue711"},
	}
	anchor := windows.Rect{Left: p.X, Top: p.Y, Right: p.X, Bottom: p.Y}
	showPopup(0, anchor, 168, max(bar.dpi, 96), items, -1, -3, func(choice int) {
		switch choice {
		case 0:
			prev := app.cfg
			app.cfg.BarStyle = ""
			commitConfig(prev)
			if visible(bar.hwnd) {
				placeBar(bar.state)
				invalidateRect.Call(bar.hwnd, 0, 0)
			}
		case 1:
			closeBar()
			showSettings()
		case 3:
			closeBar()
		}
	})
}

// paintBar draws the bar: the microphone button (accent while listening,
// with a level-driven halo), the status line, the transcript tail and the
// close/settings icon buttons.
func paintBar() {
	c := bar.canvas
	if !c.begin() {
		return
	}
	listening := bar.state.Phase == session.Listening
	var lvl float32
	if listening {
		lvl = sampleBarLevel()
	}
	if barMini() {
		c.clear(rgba{})
		box := rectF{1, 1, float32(barMiniSize - 1), float32(barMiniSize - 1)}
		r := box.width() / 2
		bg, fg := th.flyout, th.text
		switch {
		case listening:
			phase := float64(0)
			if !bar.pulseStart.IsZero() {
				phase = float64(time.Since(bar.pulseStart)) / float64(1400*time.Millisecond)
			}
			breath := float32(0.5 - 0.5*math.Cos(phase*2*math.Pi))
			energy := min(float32(1), breath*0.35+lvl*0.65)
			bg, fg = th.accent.mix(th.accentHover, energy*0.55), th.onAccent
			if bar.pressed == hitMic && bar.hover == hitMic {
				bg = th.accentPressed
			} else if bar.hover == hitMic {
				bg = th.accentHover
			}
		case bar.pressed == hitMic && bar.hover == hitMic:
			bg = th.flyout.mix(th.pressed, 0.5)
		case bar.hover == hitMic:
			bg = th.flyout.mix(th.hover, 0.5)
		}
		c.fill(box, r, bg)
		if listening && lvl > 0.04 {
			c.stroke(box.inset(0.5), r-0.5, 1.5, th.onAccent.alpha(0.25+lvl*0.55))
		} else if !listening {
			border := th.controlBorder
			if bar.state.Phase == session.Connecting || bar.state.Phase == session.Finishing {
				border = th.accent
			} else if bar.hover == hitMic {
				border = th.controlHoverBorder
			}
			c.stroke(box.inset(0.5), r-0.5, 1, border)
		}
		c.text("\ue720", box, textFont{size: 11.5, icon: true, align: 2, middle: true}, fg)
		c.end()
		return
	}
	c.clear(th.flyout)
	hotkey := desktop.HotkeyName(app.cfg.Hotkey)
	mic, glyph, status := th.control, th.text, bar.state.Message
	mc := barMicCenter()
	switch bar.state.Phase {
	case session.Connecting:
		status = "正在连接…"
	case session.Listening:
		phase := float64(0)
		if !bar.pulseStart.IsZero() {
			phase = float64(time.Since(bar.pulseStart)) / float64(1400*time.Millisecond)
		}
		breath := float32(0.5 - 0.5*math.Cos(phase*2*math.Pi))
		wave := float32(phase - math.Floor(phase))
		// Expanding ripple + voice-level-responsive halo (stays within 50 DIP height).
		c.circle(float32(mc.X), float32(mc.Y), 17+wave*(5.5+lvl*3.0), th.accent.alpha((1-wave)*(0.18+lvl*0.24)))
		c.circle(float32(mc.X), float32(mc.Y), 17+breath*2.5+lvl*5.5, th.accent.alpha(0.10+breath*0.12+lvl*0.24))
		mic, glyph = th.accent.alpha(0.84+min(float32(0.16), breath*0.08+lvl*0.12)), th.onAccent
		status = "聆听中 · " + hotkey + " 完成，其他键停止"
		if app.cfg.EchoCancelEnabled() && audio.AECFallback() {
			status += "（回声消除已回退）"
		}
	case session.Finishing:
		status = "正在完成…"
	default:
		if status == "" {
			status = hotkey + " 开始听写"
		}
	}
	if listening {
		switch {
		case bar.pressed == hitMic && bar.hover == hitMic:
			mic = th.accentPressed
		case bar.hover == hitMic:
			mic = th.accentHover
		}
	} else {
		switch {
		case bar.pressed == hitMic && bar.hover == hitMic:
			mic = th.pressed
		case bar.hover == hitMic:
			mic = th.hover
		}
	}
	micBox := rectF{float32(mc.X - 17), float32(mc.Y - 17), float32(mc.X + 17), float32(mc.Y + 17)}
	c.fill(micBox, 17, mic)
	if !listening {
		border := th.controlBorder
		if bar.state.Phase == session.Connecting || bar.state.Phase == session.Finishing {
			border = th.accent
		} else if bar.hover == hitMic {
			border = th.controlHoverBorder
		}
		c.stroke(micBox.inset(0.5), 16.5, 1, border)
	}
	c.text("\ue720", micBox, textFont{size: 14.5, icon: true, align: 2, middle: true}, glyph) // Microphone

	closeBox, settingsBox := barButtonBoxes()
	for _, b := range []struct {
		hit   int
		box   image.Rectangle
		glyph string
	}{{hitClose, closeBox, "\ue711"}, {hitSettings, settingsBox, "\ue713"}} {
		r := rectF{float32(b.box.Min.X), float32(b.box.Min.Y), float32(b.box.Max.X), float32(b.box.Max.Y)}
		if bar.hover == b.hit {
			bg := th.itemHover
			if bar.pressed == b.hit {
				bg = th.itemPressed
			}
			c.fill(r, 4, bg)
		}
		c.text(b.glyph, r, textFont{size: 11.5, icon: true, align: 2, middle: true}, th.subtle)
	}

	textR := float32(bar.curW - 62)
	c.text(status, rectF{52, 5, textR, 20}, textFont{size: 11, middle: true}, th.subtle)
	text, color := bar.text, th.text
	if text == "" && bar.state.Phase != session.Idle {
		text, color = "请开始说话…", th.disabled
	}
	box, f := rectF{52, 21, textR, float32(bar.curH - 5)}, textFont{size: 13.5, wrap: true, clipped: true}
	if text != bar.tailSrc || box.width() != bar.tailW || box.height() != bar.tailH {
		bar.tailSrc, bar.tailW, bar.tailH = text, box.width(), box.height()
		bar.tailFitted = tailFitting(text, box, f)
	}
	c.text(bar.tailFitted, box, f, color)
	c.end()
}

func barProc(hwnd, message, wParam, lParam uintptr) uintptr {
	switch message {
	case wmMouseActivate:
		return 3 // MA_NOACTIVATE
	case wmNCHitTest:
		var origin point
		clientToScreen.Call(hwnd, uintptr(unsafe.Pointer(&origin)))
		cx, cy := loword(lParam)-origin.X, hiword(lParam)-origin.Y
		if bar.resizeEdge != 0 || barEdge(cx, cy) != 0 || barHit(cx, cy) != hitNone {
			return 1 // HTCLIENT
		}
		return 2 // HTCAPTION: drag the bar from anywhere else.
	case wmSetCursor:
		if loword(lParam) == 1 { // HTCLIENT
			edge := bar.resizeEdge
			if edge == 0 {
				var p, origin point
				getCursorPos.Call(uintptr(unsafe.Pointer(&p)))
				clientToScreen.Call(hwnd, uintptr(unsafe.Pointer(&origin)))
				edge = barEdge(p.X-origin.X, p.Y-origin.Y)
			}
			cur, _, _ := loadCursor.Call(0, barCursorID(edge))
			setCursor.Call(cur)
			return 1
		}
	case wmDPIChanged:
		// Dragged onto a monitor with another scale.
		setBarDPI(int(hiword(wParam)))
		invalidateRect.Call(hwnd, 0, 0)
		return 0
	case wmMouseMove:
		if bar.miniPressed {
			var cur point
			getCursorPos.Call(uintptr(unsafe.Pointer(&cur)))
			dx, dy := cur.X-bar.miniDragStartPt.X, cur.Y-bar.miniDragStartPt.Y
			thresh := max(int32(4), px(4))
			if !bar.miniDragging && (dx*dx+dy*dy >= thresh*thresh) {
				bar.miniDragging = true
				bar.pressed = hitNone
				bar.userMoved = true
				invalidateRect.Call(hwnd, 0, 0)
			}
			if bar.miniDragging {
				setWindowPos.Call(hwnd, 0, uintptr(bar.miniWinStartPt.X+dx), uintptr(bar.miniWinStartPt.Y+dy), 0, 0, 0x1|0x4|0x10) // NOSIZE | NOZORDER | NOACTIVATE
			}
			return 0
		}
		if bar.resizeEdge != 0 {
			var cur point
			getCursorPos.Call(uintptr(unsafe.Pointer(&cur)))
			dx, dy := cur.X-bar.resizeStartPt.X, cur.Y-bar.resizeStartPt.Y
			r := bar.resizeStartRect
			minW, maxW := px(barMinW), px(barMaxW)
			minH, maxH := px(barMinH), px(barMaxH)
			if bar.resizeEdge&edgeLeft != 0 {
				r.Left = min(r.Right-minW, max(r.Right-maxW, bar.resizeStartRect.Left+dx))
			}
			if bar.resizeEdge&edgeRight != 0 {
				r.Right = max(r.Left+minW, min(r.Left+maxW, bar.resizeStartRect.Right+dx))
			}
			if bar.resizeEdge&edgeTop != 0 {
				r.Top = min(r.Bottom-minH, max(r.Bottom-maxH, bar.resizeStartRect.Top+dy))
			}
			if bar.resizeEdge&edgeBottom != 0 {
				r.Bottom = max(r.Top+minH, min(r.Top+maxH, bar.resizeStartRect.Bottom+dy))
			}
			bar.curW, bar.curH = clampBarSize(
				int(math.Round(float64(r.Right-r.Left)*96/float64(bar.dpi))),
				int(math.Round(float64(r.Bottom-r.Top)*96/float64(bar.dpi))),
			)
			setWindowPos.Call(hwnd, 0, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top), 0x4|0x10) // NOZORDER | NOACTIVATE
			invalidateRect.Call(hwnd, 0, 0)
			return 0
		}
		if hit := barHit(loword(lParam), hiword(lParam)); hit != bar.hover {
			bar.hover = hit
			invalidateRect.Call(hwnd, 0, 0)
			trackMouseLeave(hwnd)
		}
		return 0
	case wmMouseLeave:
		if bar.resizeEdge == 0 && !bar.miniPressed {
			bar.hover = hitNone
			bar.pressed = hitNone
			invalidateRect.Call(hwnd, 0, 0)
		}
		return 0
	case wmLButtonDown:
		x, y := loword(lParam), hiword(lParam)
		if barMini() {
			bar.miniPressed = true
			bar.miniDragging = false
			bar.pressed = hitMic
			getCursorPos.Call(uintptr(unsafe.Pointer(&bar.miniDragStartPt)))
			var wr windows.Rect
			getWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&wr)))
			bar.miniWinStartPt = point{X: wr.Left, Y: wr.Top}
			setCapture.Call(hwnd)
			invalidateRect.Call(hwnd, 0, 0)
			return 0
		}
		if edge := barEdge(x, y); edge != 0 {
			bar.resizeEdge = edge
			bar.hover, bar.pressed = hitNone, hitNone
			getCursorPos.Call(uintptr(unsafe.Pointer(&bar.resizeStartPt)))
			getWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&bar.resizeStartRect)))
			setCapture.Call(hwnd)
			invalidateRect.Call(hwnd, 0, 0)
			return 0
		}
		bar.pressed = barHit(x, y)
		invalidateRect.Call(hwnd, 0, 0)
		return 0
	case wmLButtonUp:
		if bar.miniPressed {
			dragged := bar.miniDragging
			bar.miniPressed = false
			bar.miniDragging = false
			bar.pressed = hitNone
			releaseCapture.Call()
			invalidateRect.Call(hwnd, 0, 0)
			if !dragged {
				go app.opts.Toggle()
			}
			return 0
		}
		if bar.resizeEdge != 0 {
			finishBarResize(true)
			return 0
		}
		hit := barHit(loword(lParam), hiword(lParam))
		pressed := bar.pressed
		bar.pressed = hitNone
		invalidateRect.Call(hwnd, 0, 0)
		if hit != pressed || hit == hitNone {
			return 0
		}
		switch hit {
		case hitMic:
			go app.opts.Toggle()
		case hitSettings, hitClose:
			// Both end the dictation and put the bar away; opening settings
			// would take the focus from the text field anyway.
			closeBar()
			if hit == hitSettings {
				showSettings()
			}
		}
		return 0
	case wmRButtonUp:
		if barMini() {
			barMiniMenu()
			return 0
		}
	case wmCaptureChanged:
		if bar.miniPressed {
			bar.miniPressed = false
			bar.miniDragging = false
			bar.pressed = hitNone
			invalidateRect.Call(hwnd, 0, 0)
		}
		finishBarResize(false)
		return 0
	case wmExitSizeMove:
		bar.userMoved = true
		return 0
	case wmTimer:
		switch wParam {
		case hideTimer:
			killTimer.Call(hwnd, hideTimer)
			if bar.state.Phase == session.Idle && bar.hover == hitNone && bar.resizeEdge == 0 {
				hideBar()
			} else if bar.state.Phase == session.Idle {
				delay := app.cfg.HideDelayMs()
				if delay == 0 {
					delay = 500
				}
				setTimer.Call(hwnd, hideTimer, delay, 0)
			}
		case pulseTimer:
			if bar.state.Phase == session.Listening {
				invalidateRect.Call(hwnd, 0, 0)
			} else {
				killTimer.Call(hwnd, pulseTimer)
				bar.pulseStart = time.Time{}
			}
		}
		return 0
	case wmEraseBkgnd:
		return 1
	case wmPaint:
		var ps paintStruct
		beginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		paintBar()
		endPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case wmDestroy:
		unhookBarForeground()
		return 0
	}
	return defProc(hwnd, message, wParam, lParam)
}
