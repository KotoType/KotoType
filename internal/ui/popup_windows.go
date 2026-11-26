package ui

import (
	"math"
	"unsafe"

	"golang.org/x/sys/windows"
)

// A shared Direct2D Fluent popup used for settings drop-down lists and the
// system-tray context menu.

const (
	popupPad    = 4
	popupRowH   = 32
	popupSepH   = 9
	popupMaxH   = 320 // Up to 10 rows visible before scrolling.
	popupScroll = 64  // Wheel step in DIPs.
)

type popupItem struct {
	label     string
	icon      string // Optional Segoe Fluent Icons glyph.
	separator bool
}

type popupState struct {
	hwnd     uintptr
	owner    uintptr // Non-zero for owned drop-downs so the owner keeps focus.
	canvas   *canvas
	dpi      int
	items    []popupItem
	selected int
	hover    int
	pressed  int
	scrollY  float32
	contentH float32
	viewH    float32
	w, h     float32
	onSelect func(int)
	tag      int
}

var popup = popupState{
	selected: -1,
	hover:    -1,
	pressed:  -1,
	tag:      -1,
}

func createPopup() {
	popup.hwnd, _, _ = createWindow.Call(wsExTopmost|wsExToolWin, uintptr(unsafe.Pointer(str("KotoTypePopup"))), 0, wsPopup,
		0, 0, 0, 0, 0, 0, app.instance, 0)
	round := int32(2) // DWMWCP_ROUND: Windows 11 rounded corners, border and shadow.
	dwmSetAttribute.Call(popup.hwnd, 33, uintptr(unsafe.Pointer(&round)), 4)
	styleFrame(popup.hwnd, false)
	popup.dpi = 96
	popup.canvas = newCanvas(popup.hwnd, popup.dpi)
}

func popupRowTop(index int) (top, height float32) {
	y := float32(0)
	for i, it := range popup.items {
		h := float32(popupRowH)
		if it.separator {
			h = popupSepH
		}
		if i == index {
			return y, h
		}
		y += h
	}
	return y, 0
}

func popupMaxScroll() float32 {
	if popup.contentH <= popup.viewH {
		return 0
	}
	return popup.contentH - popup.viewH
}

func popupEnsureVisible(index int) {
	if index < 0 || index >= len(popup.items) {
		return
	}
	top, h := popupRowTop(index)
	if top < popup.scrollY {
		popup.scrollY = top
	} else if top+h > popup.scrollY+popup.viewH {
		popup.scrollY = top + h - popup.viewH
	}
	popup.scrollY = max(0, min(popup.scrollY, popupMaxScroll()))
}

// showPopup opens the Fluent flyout anchored to screen rect anchor. When owner
// is non-zero the popup never steals activation, so the owner keeps its active
// title bar and Mica backdrop.
func showPopup(owner uintptr, anchor windows.Rect, minW float32, dpi int, items []popupItem, selected int, tag int, onSelect func(int)) {
	if len(items) == 0 {
		return
	}
	popup.owner = owner
	popup.items = items
	popup.selected = selected
	popup.hover = -1
	popup.pressed = -1
	popup.onSelect = onSelect
	popup.tag = tag
	popup.dpi = max(dpi, 96)
	popup.canvas.setDPI(popup.dpi)

	hasIcon := false
	for _, it := range items {
		if it.icon != "" {
			hasIcon = true
			break
		}
	}
	labelFont := textFont{size: 13.5, middle: true}
	extraW := float32(32)
	if hasIcon {
		extraW = 54
	}
	w := minW
	var totalH float32
	for _, it := range items {
		if it.separator {
			totalH += popupSepH
			continue
		}
		totalH += popupRowH
		tw, _ := measureText(it.label, labelFont, 600)
		if tw+extraW > w {
			w = tw + extraW
		}
	}
	w = float32(math.Ceil(float64(w)))
	popup.contentH = totalH
	popup.viewH = min(totalH, popupMaxH)
	if popup.contentH > popup.viewH {
		w += 10 // Room for the slim scrollbar.
	}
	popup.w = w
	popup.h = popup.viewH + popupPad*2
	popup.scrollY = 0
	if selected >= 0 && selected < len(items) {
		top, h := popupRowTop(selected)
		popup.scrollY = max(0, min(top-(popup.viewH-h)/2, popupMaxScroll()))
	}

	cx := (anchor.Left + anchor.Right) / 2
	cy := (anchor.Top + anchor.Bottom) / 2
	monitor, _, _ := monitorFromPoint.Call(uintptr(uint32(cx))|uintptr(uint32(cy))<<32, 2) // MONITOR_DEFAULTTONEAREST
	work := workArea(monitor)
	scale := func(v float32) int32 { return int32(math.Round(float64(v) * float64(popup.dpi) / 96)) }
	wPx, hPx := scale(popup.w), scale(popup.h)
	if maxW := work.Right - work.Left - 16; wPx > maxW && maxW > 120 {
		wPx = maxW
		popup.w = float32(wPx) * 96 / float32(popup.dpi)
	}
	gap := scale(4)
	x := anchor.Left
	y := anchor.Bottom + gap
	if y+hPx > work.Bottom-gap && anchor.Top-gap-hPx >= work.Top+gap {
		y = anchor.Top - gap - hPx
	}
	x = max(work.Left+gap, min(x, work.Right-wPx-gap))
	y = max(work.Top+gap, min(y, work.Bottom-hPx-gap))

	styleFrame(popup.hwnd, false)
	flags := uintptr(0x40) // SWP_SHOWWINDOW
	if owner != 0 {
		flags |= 0x10 // SWP_NOACTIVATE
	}
	setWindowPos.Call(popup.hwnd, ^uintptr(0), uintptr(x), uintptr(y), uintptr(wPx), uintptr(hPx), flags) // HWND_TOPMOST
	if owner == 0 {
		setForeground.Call(popup.hwnd)
	}
	invalidateRect.Call(popup.hwnd, 0, 0)
}

func closePopup() {
	if !visible(popup.hwnd) {
		return
	}
	owner := popup.owner
	popup.owner = 0
	popup.tag = -1
	popup.onSelect = nil
	showWindow.Call(popup.hwnd, swHide)
	popup.canvas.release()
	if owner != 0 {
		invalidateRect.Call(owner, 0, 0)
	}
}

func popupHit(xPx, yPx int32) int {
	x, y := popup.canvas.pixels(xPx), popup.canvas.pixels(yPx)
	if x < popupPad || x >= popup.w-popupPad || y < popupPad || y >= popup.h-popupPad {
		return -1
	}
	contentY := y - popupPad + popup.scrollY
	cur := float32(0)
	for i, it := range popup.items {
		h := float32(popupRowH)
		if it.separator {
			h = popupSepH
		}
		if contentY >= cur && contentY < cur+h {
			if it.separator {
				return -1
			}
			return i
		}
		cur += h
	}
	return -1
}

func popupMoveSelection(delta int) {
	if len(popup.items) == 0 {
		return
	}
	i := popup.hover
	if i < 0 {
		if popup.selected >= 0 {
			i = popup.selected
		} else if delta > 0 {
			i = -1
		} else {
			i = len(popup.items)
		}
	}
	for step := 0; step < len(popup.items); step++ {
		i = (i + delta + len(popup.items)) % len(popup.items)
		if !popup.items[i].separator {
			popup.hover = i
			popupEnsureVisible(i)
			invalidateRect.Call(popup.hwnd, 0, 0)
			return
		}
	}
}

func popupChoose(index int) {
	if index < 0 || index >= len(popup.items) || popup.items[index].separator {
		return
	}
	cb := popup.onSelect
	closePopup()
	if cb != nil {
		cb(index)
	}
}

func paintPopup() {
	c := popup.canvas
	if !c.begin() {
		return
	}
	c.clear(th.flyout)
	view := rectF{popupPad, popupPad, popup.w - popupPad, popup.h - popupPad}
	hasScroll := popup.contentH > popup.viewH
	rightPad := float32(popupPad)
	if hasScroll {
		rightPad += 8
	}
	hasIcon := false
	for _, it := range popup.items {
		if it.icon != "" {
			hasIcon = true
			break
		}
	}

	c.clip(view)
	y := float32(popupPad) - popup.scrollY
	for i, it := range popup.items {
		if it.separator {
			mid := y + popupSepH/2
			if mid >= view.T-2 && mid <= view.B+2 {
				c.line(popupPad+8, mid, popup.w-rightPad-8, mid, 1, th.divider)
			}
			y += popupSepH
			continue
		}
		rowRect := rectF{popupPad, y, popup.w - rightPad, y + popupRowH}
		if rowRect.B >= view.T && rowRect.T <= view.B {
			switch {
			case i == popup.pressed && i == popup.hover:
				c.fill(rowRect, 4, th.itemPressed)
			case i == popup.hover:
				c.fill(rowRect, 4, th.itemHover)
			case i == popup.selected:
				c.fill(rowRect, 4, th.itemHover.alpha(th.itemHover.A*0.75))
			}
			if i == popup.selected {
				// Windows 11 accent selection pill on the leading edge.
				pill := rectF{rowRect.L + 1, rowRect.T + 8, rowRect.L + 4, rowRect.B - 8}
				c.fill(pill, 1.5, th.accent)
			}
			textL := rowRect.L + 12
			if hasIcon {
				if it.icon != "" {
					iconBox := rectF{rowRect.L + 8, rowRect.T, rowRect.L + 28, rowRect.B}
					c.text(it.icon, iconBox, textFont{size: 14, icon: true, align: 2, middle: true}, th.subtle)
				}
				textL = rowRect.L + 36
			}
			c.text(it.label, rectF{textL, rowRect.T, rowRect.R - 10, rowRect.B}, textFont{size: 13.5, middle: true}, th.text)
		}
		y += popupRowH
	}
	c.unclip()

	if hasScroll {
		trackT, trackB := float32(popupPad+4), popup.h-popupPad-4
		trackH := trackB - trackT
		thumbH := max(24, trackH*(popup.viewH/popup.contentH))
		ratio := popup.scrollY / popupMaxScroll()
		thumbT := trackT + (trackH-thumbH)*ratio
		thumb := rectF{popup.w - 7, thumbT, popup.w - 4, thumbT + thumbH}
		c.fill(thumb, 1.5, th.subtle.alpha(0.45))
	}
	c.end()
}

func popupHandleKey(vk uintptr) bool {
	switch vk {
	case 0x1b: // VK_ESCAPE
		closePopup()
		return true
	case 0x26: // VK_UP
		popupMoveSelection(-1)
		return true
	case 0x28: // VK_DOWN
		popupMoveSelection(1)
		return true
	case 0x0d: // VK_RETURN
		if popup.hover >= 0 {
			popupChoose(popup.hover)
		} else if popup.selected >= 0 {
			popupChoose(popup.selected)
		}
		return true
	}
	return false
}

func popupScrollWheel(wParam uintptr) {
	if maxS := popupMaxScroll(); maxS > 0 {
		delta := float32(hiword(wParam)) / 120
		popup.scrollY = max(0, min(popup.scrollY-delta*popupScroll, maxS))
		invalidateRect.Call(popup.hwnd, 0, 0)
	}
}

func popupProc(hwnd, message, wParam, lParam uintptr) uintptr {
	switch message {
	case wmMouseActivate:
		if popup.owner != 0 {
			return 3 // MA_NOACTIVATE: keep the settings window focused.
		}
		return 1 // MA_ACTIVATE
	case wmActivate:
		if popup.owner == 0 && wParam&0xffff == 0 {
			closePopup()
		}
		return 0
	case wmMouseMove:
		if hit := popupHit(loword(lParam), hiword(lParam)); hit != popup.hover {
			popup.hover = hit
			invalidateRect.Call(hwnd, 0, 0)
			trackMouseLeave(hwnd)
		}
		return 0
	case wmMouseLeave:
		if popup.hover != -1 {
			popup.hover = -1
			invalidateRect.Call(hwnd, 0, 0)
		}
		return 0
	case wmLButtonDown:
		popup.pressed = popupHit(loword(lParam), hiword(lParam))
		invalidateRect.Call(hwnd, 0, 0)
		return 0
	case wmLButtonUp:
		hit := popupHit(loword(lParam), hiword(lParam))
		pressed := popup.pressed
		popup.pressed = -1
		if hit >= 0 && hit == pressed {
			popupChoose(hit)
		} else {
			invalidateRect.Call(hwnd, 0, 0)
		}
		return 0
	case wmMouseWheel:
		popupScrollWheel(wParam)
		return 0
	case wmKeyDown:
		popupHandleKey(wParam)
		return 0
	case wmEraseBkgnd:
		return 1
	case wmPaint:
		var ps paintStruct
		beginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		paintPopup()
		endPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	}
	return defProc(hwnd, message, wParam, lParam)
}
