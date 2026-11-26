package ui

import (
	"errors"
	"runtime"
	"strings"
	"testing"
	"unsafe"

	"github.com/KotoType/KotoType/internal/config"
)

func TestDirect2DAndWrite(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	loadTheme()
	if !initDirect2D() {
		t.Fatal("initDirect2D failed")
	}
	defer releaseDirect2D()

	f := textFont{size: 13.5, middle: true}
	w, h := measureText("关于 KotoType v0.1.1-10-g8d79915", f, 400)
	if w < 80 || h < 10 || h > 40 {
		t.Fatalf("unexpected measureText size: w=%.2f h=%.2f", w, h)
	}

	wrap := textFont{size: 13.5, wrap: true, clipped: true}
	box := rectF{0, 0, 120, 40}
	long := strings.Repeat("这是一段用于测试语音条自动尾部截断的中文内容", 4)
	tail := tailFitting(long, box, wrap)
	if !strings.HasPrefix(tail, "…") || len([]rune(tail)) >= len([]rune(long)) {
		t.Fatalf("tailFitting did not truncate as expected: %q", tail)
	}

	// Render one full frame on a hidden window to verify every COM vtable slot.
	app.instance, _, _ = getModuleHandle.Call(0)
	register("KotoTypeD2DTest", defProc)
	hwnd, _, _ := createWindow.Call(0, uintptr(unsafe.Pointer(str("KotoTypeD2DTest"))), 0, wsPopup, 0, 0, 230, 84, 0, 0, app.instance, 0)
	if hwnd == 0 {
		t.Fatal("CreateWindowExW failed")
	}
	defer destroyWindow.Call(hwnd)

	c := newCanvas(hwnd, 96)
	released := false
	c.onRelease = func() {
		if c.target == nil {
			t.Error("onRelease called after target was cleared")
		}
		released = true
	}
	if !c.begin() {
		t.Fatal("canvas.begin failed")
	}
	c.clear(th.flyout)
	c.fill(rectF{8, 8, 222, 76}, 8, th.card)
	c.stroke(rectF{8.5, 8.5, 221.5, 75.5}, 7.5, 1, th.border)
	c.circle(36, 42, 20, th.accent)
	c.line(68, 30, 190, 30, 1, th.divider)
	c.clip(rectF{68, 32, 190, 74})
	c.text(tail, rectF{68, 32, 190, 74}, wrap, th.text)
	c.text("\ue720", rectF{16, 22, 56, 62}, textFont{size: 16, icon: true, align: 2, middle: true}, th.onAccent)
	c.unclip()
	loadAboutLogoPixels()
	bmp := c.createBitmap(about.logoW, about.logoH, about.logoRaw)
	if bmp == nil {
		t.Fatal("createBitmap failed")
	}
	c.drawBitmap(bmp, rectF{0, 0, 32, 32})
	bmp.Release()
	if hr := c.target.Call(targetEndDraw, 0, 0); int32(hr) < 0 {
		t.Fatalf("EndDraw failed: 0x%08x", uint32(hr))
	}
	c.release()
	if !released {
		t.Fatal("canvas.onRelease was not called")
	}
	releaseAboutSurface()
	if about.logoRaw != nil || about.logoW != 0 || about.logoH != 0 {
		t.Fatalf("releaseAboutSurface did not clear logo pixels: len=%d w=%d h=%d", len(about.logoRaw), about.logoW, about.logoH)
	}
}

func TestFieldEditFlushAndSaveError(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	prevOpts, prevCfg, prevInstance := app.opts, app.cfg, app.instance
	prevSettings := settings
	defer func() {
		app.opts, app.cfg, app.instance = prevOpts, prevCfg, prevInstance
		settings = prevSettings
	}()

	app.instance, _, _ = getModuleHandle.Call(0)
	parent, _, _ := createWindow.Call(0, uintptr(unsafe.Pointer(str("STATIC"))), 0, wsPopup, 0, 0, 200, 100, 0, 0, app.instance, 0)
	if parent == 0 {
		t.Fatal("CreateWindowExW parent failed")
	}
	defer destroyWindow.Call(parent)

	numEdit, _, _ := createWindow.Call(0, uintptr(unsafe.Pointer(str("EDIT"))), 0, wsChild, 0, 0, 100, 20, parent, 1, app.instance, 0)
	textEdit, _, _ := createWindow.Call(0, uintptr(unsafe.Pointer(str("EDIT"))), 0, wsChild, 0, 24, 100, 20, parent, 2, app.instance, 0)
	if numEdit == 0 || textEdit == 0 {
		t.Fatal("CreateWindowExW EDIT failed")
	}

	var saves int
	var saveErr error
	app.cfg = config.Config{}
	app.opts = Options{
		OnChange: func(c config.Config) error {
			saves++
			return saveErr
		},
	}
	settings = settingsState{
		form: []field{
			{
				kind:     fieldNumber,
				fallback: "3",
				get:      func(c *config.Config) string { return c.HideDelay },
				set:      func(c *config.Config, v string) { c.HideDelay = v },
			},
			{
				kind: fieldText,
				get:  func(c *config.Config) string { return c.ProviderOption("p", "key") },
				set:  func(c *config.Config, v string) { c.SetProviderOption("p", "key", v) },
			},
		},
		rows: []settingsRow{
			{editWnd: numEdit},
			{editWnd: textEdit},
		},
	}

	// Invalid number must not update cfg or invoke OnChange.
	setWindowText.Call(numEdit, uintptr(unsafe.Pointer(str("9999"))))
	settings.rows[0].editDirty = true
	flushFieldEdit(0)
	if saves != 0 || app.cfg.HideDelay != "" {
		t.Fatalf("invalid number committed: saves=%d hideDelay=%q", saves, app.cfg.HideDelay)
	}

	// Valid number + text edit batched by flushAllFieldEdits saves once and surfaces error.
	setWindowText.Call(numEdit, uintptr(unsafe.Pointer(str(" 1.5 "))))
	setWindowText.Call(textEdit, uintptr(unsafe.Pointer(str("  secret-val  "))))
	settings.rows[0].editDirty = true
	settings.rows[1].editDirty = true
	saveErr = errors.New("disk full")
	flushAllFieldEdits()
	if saves != 1 {
		t.Fatalf("expected 1 save from flushAllFieldEdits, got %d", saves)
	}
	if app.cfg.HideDelay != "1.5" || app.cfg.ProviderOption("p", "key") != "secret-val" {
		t.Fatalf("unexpected cfg values: hideDelay=%q key=%q", app.cfg.HideDelay, app.cfg.ProviderOption("p", "key"))
	}
	if settings.saveError != "保存失败：disk full" {
		t.Fatalf("unexpected saveError: %q", settings.saveError)
	}

	// Unchanged value on next flush should not call OnChange.
	settings.rows[1].editDirty = true
	flushFieldEdit(1)
	if saves != 1 {
		t.Fatalf("unchanged value triggered save: saves=%d", saves)
	}

	// Successful save clears saveError.
	saveErr = nil
	setWindowText.Call(textEdit, uintptr(unsafe.Pointer(str("updated"))))
	settings.rows[1].editDirty = true
	flushFieldEdit(1)
	if saves != 2 || settings.saveError != "" {
		t.Fatalf("expected saveError cleared: saves=%d saveError=%q", saves, settings.saveError)
	}

	// Huge paste is clamped to maxFieldEditLen UTF-16 code units.
	huge := strings.Repeat("a", maxFieldEditLen+500)
	setWindowText.Call(textEdit, uintptr(unsafe.Pointer(str(huge))))
	if got := readEditText(textEdit); len(got) != maxFieldEditLen {
		t.Fatalf("readEditText length = %d, want %d", len(got), maxFieldEditLen)
	}
}
