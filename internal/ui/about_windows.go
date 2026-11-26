package ui

import (
	"bytes"
	"fmt"
	"image/png"
	"math"
	"runtime"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/KotoType/KotoType/assets"
	"github.com/KotoType/KotoType/internal/winapi"
)

// Standalone Windows 11 Fluent "About KotoType" window with Mica backdrop,
// embedded PNG logo, clickable version/commit/author info card and GitHub link.

const (
	aboutStyle = wsCaption | wsSysMenu
	aboutW     = 420
	aboutH     = 358

	aboutHitNone = iota
	aboutHitCommit
	aboutHitAuthor
	aboutHitGitHub
	aboutHitCopy

	aboutCopyTimer = 1

	authorName = "dark495"
	authorURL  = "https://github.com/xlch88"
)

type aboutState struct {
	hwnd    uintptr
	dpi     int
	mica    bool
	canvas  *canvas
	logoBmp *winapi.Object
	logoW   int
	logoH   int
	logoRaw []byte // Premultiplied BGRA decoded on demand from assets.IconPNG.
	hover   int
	pressed int
	copied  bool
}

var (
	openClipboard  = user32.NewProc("OpenClipboard")
	closeClipboard = user32.NewProc("CloseClipboard")
	emptyClipboard = user32.NewProc("EmptyClipboard")
	setClipboard   = user32.NewProc("SetClipboardData")
	globalAlloc    = kernel32.NewProc("GlobalAlloc")
	globalFree     = kernel32.NewProc("GlobalFree")
	globalLock     = kernel32.NewProc("GlobalLock")
	globalUnlock   = kernel32.NewProc("GlobalUnlock")
	rtlMoveMemory  = kernel32.NewProc("RtlMoveMemory")

	about aboutState

	aboutCardRect   = rectF{24, 178, aboutW - 24, 286}
	aboutCommitRect = rectF{140, 214, aboutW - 32, 250}
	aboutAuthorRect = rectF{140, 250, aboutW - 32, 286}
	aboutGitHubRect = rectF{24, 302, 204, 336}
	aboutCopyRect   = rectF{216, 302, 396, 336}
)

func loadAboutLogoPixels() {
	if len(about.logoRaw) > 0 {
		return
	}
	img, err := png.Decode(bytes.NewReader(assets.IconPNG))
	if err != nil {
		return
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	buf := make([]byte, w*h*4)
	i := 0
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			// RGBA() already returns alpha-premultiplied 16-bit channels.
			r, g, bl, a := img.At(x, y).RGBA()
			buf[i] = byte(bl >> 8)
			buf[i+1] = byte(g >> 8)
			buf[i+2] = byte(r >> 8)
			buf[i+3] = byte(a >> 8)
			i += 4
		}
	}
	about.logoW, about.logoH, about.logoRaw = w, h, buf
}

// parseVersion splits a git-describe string like "v0.1.1-24-g9f86668" into
// display version ("v0.1.1") and short commit hash ("9f86668").
func parseVersion(v string) (ver, commit string) {
	v = strings.TrimSpace(v)
	if idx := strings.LastIndex(v, "-g"); idx > 0 {
		commit = strings.TrimSuffix(v[idx+2:], "-dirty")
		prefix := v[:idx]
		if dash := strings.LastIndex(prefix, "-"); dash > 0 {
			prefix = prefix[:dash]
		}
		return prefix, commit
	}
	return v, ""
}

func openURL(u string) {
	shellExecute.Call(0, uintptr(unsafe.Pointer(str("open"))), uintptr(unsafe.Pointer(str(u))), 0, 0, 1) // SW_SHOWNORMAL
}

func releaseAboutSurface() {
	about.canvas.release()
	about.logoBmp.Release()
	about.logoBmp = nil
	about.logoRaw = nil
	about.logoW, about.logoH = 0, 0
}

func createAbout() {
	about.hwnd, _, _ = createWindow.Call(0, uintptr(unsafe.Pointer(str("KotoTypeAbout"))), uintptr(unsafe.Pointer(str("关于 KotoType"))), aboutStyle,
		0x80000000, 0x80000000, 0, 0, 0, 0, app.instance, 0)
	dpi, _, _ := getDpiForWindow.Call(about.hwnd)
	about.dpi = max(int(dpi), 96)
	about.canvas = newCanvas(about.hwnd, about.dpi)
	about.canvas.onRelease = func() {
		about.logoBmp.Release()
		about.logoBmp = nil
	}
	about.mica = styleFrame(about.hwnd, true)
	sizeAboutWindow()
}

func sizeAboutWindow() {
	frame := windows.Rect{
		Right:  int32(math.Round(float64(aboutW) * float64(about.dpi) / 96)),
		Bottom: int32(math.Round(float64(aboutH) * float64(about.dpi) / 96)),
	}
	adjustWindowRect.Call(uintptr(unsafe.Pointer(&frame)), aboutStyle, 0, 0, uintptr(about.dpi))
	setWindowPos.Call(about.hwnd, 0, 0, 0, uintptr(frame.Right-frame.Left), uintptr(frame.Bottom-frame.Top), 0x2|0x4|0x10) // NOMOVE | NOZORDER | NOACTIVATE
}

func showAbout() {
	about.mica = styleFrame(about.hwnd, true)
	if !visible(about.hwnd) {
		anchorWnd := settings.hwnd
		if !visible(anchorWnd) {
			anchorWnd, _, _ = getForeground.Call()
		}
		monitor, _, _ := monitorFromWindow.Call(anchorWnd, 2) // MONITOR_DEFAULTTONEAREST
		var dpi, dpiY uint32
		getDpiForMonitor.Call(monitor, 0, uintptr(unsafe.Pointer(&dpi)), uintptr(unsafe.Pointer(&dpiY)))
		if newDPI := max(int(dpi), 96); newDPI != about.dpi {
			about.dpi = newDPI
			about.canvas.setDPI(about.dpi)
			sizeAboutWindow()
		}
		var ar windows.Rect
		getWindowRect.Call(about.hwnd, uintptr(unsafe.Pointer(&ar)))
		w, h := ar.Right-ar.Left, ar.Bottom-ar.Top
		work := workArea(monitor)
		cx, cy := (work.Left+work.Right)/2, (work.Top+work.Bottom)/2
		if visible(settings.hwnd) {
			var sr windows.Rect
			getWindowRect.Call(settings.hwnd, uintptr(unsafe.Pointer(&sr)))
			cx, cy = (sr.Left+sr.Right)/2, (sr.Top+sr.Bottom)/2
		}
		x := max(work.Left, min(cx-w/2, work.Right-w))
		y := max(work.Top, min(cy-h/2, work.Bottom-h))
		setWindowPos.Call(about.hwnd, 0, uintptr(x), uintptr(y), 0, 0, 0x1|0x4) // NOSIZE | NOZORDER
	}
	showWindow.Call(about.hwnd, 1) // SW_SHOWNORMAL
	setForeground.Call(about.hwnd)
	invalidateRect.Call(about.hwnd, 0, 0)
}

func copyTextToClipboard(text string) {
	if r, _, _ := openClipboard.Call(about.hwnd); r == 0 {
		return
	}
	defer closeClipboard.Call()
	emptyClipboard.Call()
	chars := utf16.Encode([]rune(text))
	chars = append(chars, 0)
	size := uintptr(len(chars) * 2)
	mem, _, _ := globalAlloc.Call(0x0002, size) // GMEM_MOVEABLE
	if mem == 0 {
		return
	}
	ptr, _, _ := globalLock.Call(mem)
	if ptr == 0 {
		globalFree.Call(mem)
		return
	}
	rtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&chars[0])), size)
	globalUnlock.Call(mem)
	if r, _, _ := setClipboard.Call(13, mem); r == 0 { // CF_UNICODETEXT
		globalFree.Call(mem)
	}
}

func aboutHit(xPx, yPx int32) int {
	x, y := about.canvas.pixels(xPx), about.canvas.pixels(yPx)
	_, commit := parseVersion(app.opts.Version)
	switch {
	case commit != "" && aboutCommitRect.contains(x, y):
		return aboutHitCommit
	case aboutAuthorRect.contains(x, y):
		return aboutHitAuthor
	case aboutGitHubRect.contains(x, y):
		return aboutHitGitHub
	case aboutCopyRect.contains(x, y):
		return aboutHitCopy
	}
	return aboutHitNone
}

func paintAbout() {
	c := about.canvas
	if !c.begin() {
		return
	}
	if about.mica {
		c.clear(rgba{})
	} else {
		c.clear(th.window)
	}

	// Render the embedded PNG logo directly with Direct2D.
	if about.logoBmp == nil {
		loadAboutLogoPixels()
		about.logoBmp = c.createBitmap(about.logoW, about.logoH, about.logoRaw)
	}
	logoRect := rectF{aboutW/2 - 38, 22, aboutW/2 + 38, 98}
	if about.logoBmp != nil {
		c.drawBitmap(about.logoBmp, logoRect)
	}

	c.text("KotoType", rectF{24, 108, aboutW - 24, 136}, textFont{size: 20, bold: true, align: 2, middle: true}, th.text)
	c.text("轻量级 Windows 语音听写工具", rectF{24, 140, aboutW - 24, 162}, textFont{size: 12.5, align: 2, middle: true}, th.subtle)

	// Three-row info card: Version, Commit (link), Author (link).
	card := aboutCardRect
	c.fill(card, 8, th.card)
	c.stroke(card.inset(0.5), 7.5, 1, th.border)

	_, commit := parseVersion(app.opts.Version)
	verFull := fmt.Sprintf("%s (%s/%s)", app.opts.Version, runtime.GOOS, runtime.GOARCH)
	commitDisp := commit
	if commitDisp == "" {
		commitDisp = "—"
	}
	infoRows := []struct {
		k, v string
		hit  int
		link bool
	}{
		{"版本号", verFull, aboutHitNone, false},
		{"Commit", commitDisp, aboutHitCommit, commit != ""},
		{"作者", authorName, aboutHitAuthor, true},
	}
	for i, row := range infoRows {
		ry := card.T + float32(i)*36
		if i > 0 {
			c.line(card.L+14, ry+0.5, card.R-14, ry+0.5, 1, th.divider)
		}
		c.text(row.k, rectF{card.L + 14, ry, card.L + 78, ry + 36}, textFont{size: 13, middle: true}, th.subtle)
		if !row.link {
			c.text(row.v, rectF{card.L + 82, ry, card.R - 14, ry + 36}, textFont{size: 12.5, bold: true, align: 1, middle: true}, th.text)
			continue
		}
		f := textFont{size: 13, align: 1, middle: true}
		vw, _ := measureText(row.v, f, 200)
		pillW := float32(math.Ceil(float64(vw))) + 28
		pill := rectF{card.R - 10 - pillW, ry + 5, card.R - 10, ry + 31}
		if about.hover == row.hit {
			bg := th.itemHover
			if about.pressed == row.hit {
				bg = th.itemPressed
			}
			c.fill(pill, 4, bg)
		}
		c.text(row.v, rectF{pill.L + 4, ry, pill.R - 20, ry + 36}, f, th.accent)
		c.text("\ue8a7", rectF{pill.R - 18, ry, pill.R - 4, ry + 36}, textFont{size: 11, icon: true, align: 2, middle: true}, th.accent)
	}

	// Bottom action buttons.
	drawButton(c, aboutGitHubRect, "访问 GitHub 项目页", "\ue774", true, true, about.hover == aboutHitGitHub, about.pressed == aboutHitGitHub)
	copyLbl, copyIcon := "复制版本信息", "\ue8c8"
	if about.copied {
		copyLbl, copyIcon = "已复制", "\ue73e"
	}
	drawButton(c, aboutCopyRect, copyLbl, copyIcon, false, true, about.hover == aboutHitCopy, about.pressed == aboutHitCopy)

	c.end()
}

func aboutProc(hwnd, message, wParam, lParam uintptr) uintptr {
	switch message {
	case wmDPIChanged:
		about.dpi = max(int(hiword(wParam)), 96)
		about.canvas.setDPI(about.dpi)
		sizeAboutWindow()
		invalidateRect.Call(hwnd, 0, 0)
		return 0
	case wmMouseMove:
		if hit := aboutHit(loword(lParam), hiword(lParam)); hit != about.hover {
			about.hover = hit
			invalidateRect.Call(hwnd, 0, 0)
			trackMouseLeave(hwnd)
		}
		return 0
	case wmMouseLeave:
		if about.hover != aboutHitNone || about.pressed != aboutHitNone {
			about.hover = aboutHitNone
			about.pressed = aboutHitNone
			invalidateRect.Call(hwnd, 0, 0)
		}
		return 0
	case wmLButtonDown:
		about.pressed = aboutHit(loword(lParam), hiword(lParam))
		invalidateRect.Call(hwnd, 0, 0)
		return 0
	case wmLButtonUp:
		hit := aboutHit(loword(lParam), hiword(lParam))
		pressed := about.pressed
		about.pressed = aboutHitNone
		invalidateRect.Call(hwnd, 0, 0)
		if hit != aboutHitNone && hit == pressed {
			switch hit {
			case aboutHitCommit:
				if _, commit := parseVersion(app.opts.Version); commit != "" {
					openURL(aboutURL + "/commit/" + commit)
				}
			case aboutHitAuthor:
				openURL(authorURL)
			case aboutHitGitHub:
				openURL(aboutURL)
			case aboutHitCopy:
				copyTextToClipboard(fmt.Sprintf("KotoType %s (%s/%s)", app.opts.Version, runtime.GOOS, runtime.GOARCH))
				about.copied = true
				setTimer.Call(hwnd, aboutCopyTimer, 1800, 0)
				invalidateRect.Call(hwnd, 0, 0)
			}
		}
		return 0
	case wmTimer:
		if wParam == aboutCopyTimer {
			killTimer.Call(hwnd, aboutCopyTimer)
			about.copied = false
			invalidateRect.Call(hwnd, 0, 0)
		}
		return 0
	case wmKeyDown:
		if wParam == 0x1b { // VK_ESCAPE
			killTimer.Call(hwnd, aboutCopyTimer)
			about.copied = false
			showWindow.Call(hwnd, swHide)
			releaseAboutSurface()
			trimIdleMemory()
		}
		return 0
	case wmEraseBkgnd:
		return 1
	case wmPaint:
		var ps paintStruct
		beginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		paintAbout()
		endPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case wmClose:
		killTimer.Call(hwnd, aboutCopyTimer)
		about.copied = false
		showWindow.Call(hwnd, swHide)
		releaseAboutSurface()
		trimIdleMemory()
		return 0
	}
	return defProc(hwnd, message, wParam, lParam)
}
