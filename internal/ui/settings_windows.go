package ui

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/KotoType/KotoType/internal/audio"
	"github.com/KotoType/KotoType/internal/config"
	"github.com/KotoType/KotoType/internal/desktop"
	"github.com/KotoType/KotoType/internal/provider"
	"github.com/KotoType/KotoType/internal/tip"
)

// The settings window, rendered with Direct2D in Windows 11 Fluent style:
// grouped cards over a Mica backdrop on the left, text service status and
// live recognition test on the right. Layout and painting live in
// settings_paint_windows.go.

const (
	settingsStyle   = wsCaption | wsSysMenu | wsMinimizeBox | wsClipChildren
	settingsW       = 760 // Client width in 96-DPI DIPs.
	settingsFixedH  = 536 // Compact fixed client height in 96-DPI DIPs (navigable pages).
	maxFieldEditLen = 8192

	tabRecognition = 0
	tabInput       = 1
	tabReplace     = 2
	tabGeneral     = 3
	tabCount       = 4

	idTestEdit      = 200
	idReplaceFrom   = 201
	idReplaceTo     = 202
	idFieldEditBase = 300

	ctrlNone             = -1
	ctrlTipInstall       = 100
	ctrlTipUninstall     = 101
	ctrlTest             = 102
	ctrlAbout            = 103
	ctrlCfgLoc           = 104
	ctrlCfgDir           = 105
	ctrlRefreshProviders = 106
	ctrlTabBase          = 200
	ctrlReplaceAdd       = 210
	ctrlReplacePinyin    = 211
	ctrlReplaceDelBase   = 1000
	ctrlReplacePyBase    = 2000
)

type settingsRow struct {
	tab         int
	shown       []config.Choice
	selected    int
	box         rectF // Control hit rectangle in DIPs.
	rowRect     rectF // Full row inside its card.
	enabled     bool
	editWnd     uintptr
	editFocused bool
	editDirty   bool
}

type cardGroup struct {
	tab    int
	title  string
	titleY float32
	rect   rectF
	first  int
	count  int
}

type settingsState struct {
	hwnd      uintptr
	dpi       int
	mica      bool
	canvas    *canvas
	height    float32
	activeTab int

	providers []provider.Info
	form      []field
	rows      []settingsRow
	cards     []cardGroup

	navRects        [tabCount]rectF
	provRefreshRect rectF
	cfgRowRect      rectF
	cfgLocRect      rectF
	cfgDirRect      rectF
	tipCardRect     rectF
	tipTitleY       float32
	tipInstRect     rectF
	tipUninRect     rectF
	testTitleY      float32
	testCardR       rectF
	testBtnRect     rectF
	testStatR       rectF
	testLvlRect     rectF
	testBoxRect     rectF
	footerY         float32
	aboutRect       rectF

	replaceAddCardR  rectF
	replaceFromRect  rectF
	replaceToRect    rectF
	replacePyBtnR    rectF
	replaceAddBtnR   rectF
	replaceListR     rectF
	replaceScroll    int
	replaceAddPinyin bool
	replaceFromWnd   uintptr
	replaceToWnd     uintptr
	replaceFromFoc   bool
	replaceToFoc     bool
	replaceDelRects  []rectF
	replacePyRects   []rectF

	hover          int
	pressed        int
	recording      int // Index of the hotkey field waiting for a key combination, or -1.
	draggingSlider int // Index of the slider currently being dragged, or -1.
	sliderPrevCfg  config.Config

	tipState      tip.Status
	tipBusy       bool
	tipHeadline   string
	tipDetail     string
	tipError      string
	tipInstallLbl string
	tipInstallPri bool // Primary accent style when install or update is needed.
	tipCanInstall bool
	tipCanUninst  bool

	testCancel      context.CancelFunc
	testText        string
	testLevel       float64
	testStatus      string
	testRunning     bool
	testEditWnd     uintptr
	testEditFont    uintptr
	testEditBrush   uintptr
	testEditFocused bool

	editSyncing bool
	saveError   string
}

var (
	settings = settingsState{
		hover:          ctrlNone,
		pressed:        ctrlNone,
		recording:      -1,
		draggingSlider: -1,
		testStatus:     testHint,
	}

	// Written by background goroutines, read on the UI thread after a post.
	shared struct {
		sync.Mutex
		choices          map[string][]config.Choice
		providers        []provider.Info
		providersLoading bool
		text             string
		hotkey           string
		level            float64
		status           string
		running          bool
		tipFail          string
	}
)

const testHint = "点击下方输入框可直接按快捷键听写，或点左侧按钮测试识别。"

func testEditColors() (bg rgba, bgRef, fgRef uintptr) {
	if th.dark {
		return hex(0x252525), 0x00252525, 0x00ffffff
	}
	return hex(0xfafafa), 0x00fafafa, 0x001a1a1a
}

func updateTestEditTheme() {
	if settings.testEditBrush != 0 {
		deleteObject.Call(settings.testEditBrush)
	}
	_, bgRef, _ := testEditColors()
	settings.testEditBrush, _, _ = createSolidBrush.Call(bgRef)
}

func layoutTestEdit() {
	if settings.testEditWnd == 0 {
		return
	}
	oldFont := settings.testEditFont
	// Negative height sets character height in pixels at current DPI.
	h := -int32(math.Round(13.5 * float64(settings.dpi) / 96))
	if newFont, _, _ := createFont.Call(uintptr(h), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(str("Microsoft YaHei UI")))); newFont != 0 {
		settings.testEditFont = newFont
		sendMessage.Call(settings.testEditWnd, wmSetFont, settings.testEditFont, 1)
	}
	inner := settings.testBoxRect.inset(8)
	scale := func(v float32) uintptr { return uintptr(int32(math.Round(float64(v) * float64(settings.dpi) / 96))) }
	moveWindow.Call(settings.testEditWnd, scale(inner.L), scale(inner.T), scale(inner.width()), scale(inner.height()), 1)
	const lineH = 18
	placeSingleLine := func(wnd uintptr, b rectF) {
		if wnd == 0 {
			return
		}
		if settings.testEditFont != 0 {
			sendMessage.Call(wnd, wmSetFont, settings.testEditFont, 1)
		}
		top := b.T + (b.height()-lineH)/2
		moveWindow.Call(wnd, scale(b.L+6), scale(top), scale(b.width()-12), scale(lineH), 1)
	}
	placeSingleLine(settings.replaceFromWnd, settings.replaceFromRect)
	placeSingleLine(settings.replaceToWnd, settings.replaceToRect)
	for i := range settings.rows {
		placeSingleLine(settings.rows[i].editWnd, settings.rows[i].box)
	}
	syncPageControls()
	if oldFont != 0 && oldFont != settings.testEditFont {
		deleteObject.Call(oldFont)
	}
}

func showChild(wnd uintptr, show bool) {
	if wnd == 0 {
		return
	}
	cmd := uintptr(swHide)
	if show {
		cmd = 5 // SW_SHOW
	}
	showWindow.Call(wnd, cmd)
}

func syncPageControls() {
	showChild(settings.testEditWnd, settings.activeTab == tabRecognition)
	showChild(settings.replaceFromWnd, settings.activeTab == tabReplace)
	showChild(settings.replaceToWnd, settings.activeTab == tabReplace)
	for i := range settings.rows {
		if settings.rows[i].editWnd != 0 {
			showChild(settings.rows[i].editWnd, settings.rows[i].tab == settings.activeTab)
		}
	}
}

func sliderTrackRect(b rectF) rectF {
	const valueW, pad = float32(54), float32(9)
	return rectF{b.L + pad, b.T, b.R - valueW - pad, b.B}
}

func sliderValue(f field) float64 {
	s := strings.TrimSpace(f.get(&app.cfg))
	if s == "" {
		s = f.fallback
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		v, _ = strconv.ParseFloat(f.fallback, 64)
	}
	return max(f.minVal, min(v, f.maxVal))
}

func formatSliderValue(f field, v float64) string {
	if f.step >= 1 {
		return strconv.Itoa(int(math.Round(v)))
	}
	return strconv.FormatFloat(v, 'f', 1, 64)
}

func updateSliderFromX(i int, xPx int32) {
	if i < 0 || i >= len(settings.form) || settings.form[i].kind != fieldSlider {
		return
	}
	f := settings.form[i]
	track := sliderTrackRect(settings.rows[i].box)
	if track.width() <= 0 {
		return
	}
	x := settings.canvas.pixels(xPx)
	ratio := float64((x - track.L) / track.width())
	ratio = max(0, min(ratio, 1))
	v := f.minVal + ratio*(f.maxVal-f.minVal)
	if f.step > 0 {
		v = math.Round(v/f.step) * f.step
	}
	v = max(f.minVal, min(v, f.maxVal))
	next := formatSliderValue(f, v)
	if next != f.get(&app.cfg) {
		f.set(&app.cfg, next)
		invalidateRect.Call(settings.hwnd, 0, 0)
	}
}

func finishSliderDrag(release bool) {
	if settings.draggingSlider < 0 {
		return
	}
	settings.draggingSlider = -1
	if release {
		releaseCapture.Call()
	}
	commitConfig(settings.sliderPrevCfg)
}

func switchSettingsTab(tab int) {
	if tab < 0 || tab >= tabCount || tab == settings.activeTab {
		return
	}
	flushAllFieldEdits()
	closePopup()
	cancelRecording()
	settings.activeTab = tab
	settings.hover = ctrlNone
	settings.pressed = ctrlNone
	computeSettingsLayout()
	layoutTestEdit()
	invalidateRect.Call(settings.hwnd, 0, 0)
	redrawVisibleEdits()
}

func redrawVisibleEdits() {
	if !visible(settings.hwnd) {
		return
	}
	if settings.activeTab == tabRecognition && settings.testEditWnd != 0 {
		redrawWindow.Call(settings.testEditWnd, 0, 0, 0x1|0x4|0x100|0x400)
	}
	if settings.activeTab == tabReplace {
		if settings.replaceFromWnd != 0 {
			redrawWindow.Call(settings.replaceFromWnd, 0, 0, 0x1|0x4|0x100)
		}
		if settings.replaceToWnd != 0 {
			redrawWindow.Call(settings.replaceToWnd, 0, 0, 0x1|0x4|0x100)
		}
	}
	for i := range settings.rows {
		if settings.rows[i].editWnd != 0 && settings.rows[i].tab == settings.activeTab {
			redrawWindow.Call(settings.rows[i].editWnd, 0, 0, 0x1|0x4|0x100)
		}
	}
}

func addReplaceRule() {
	from := readEditText(settings.replaceFromWnd)
	if from == "" {
		return
	}
	to := readEditText(settings.replaceToWnd)
	prev := app.cfg
	next := make([]config.ReplaceRule, len(app.cfg.Replacements))
	copy(next, app.cfg.Replacements)
	updated := false
	for i := range next {
		if next[i].From == from && next[i].Pinyin == settings.replaceAddPinyin {
			next[i].To = to
			updated = true
			break
		}
	}
	if !updated {
		next = append(next, config.ReplaceRule{From: from, To: to, Pinyin: settings.replaceAddPinyin})
	}
	app.cfg.Replacements = next
	setWindowText.Call(settings.replaceFromWnd, uintptr(unsafe.Pointer(str(""))))
	setWindowText.Call(settings.replaceToWnd, uintptr(unsafe.Pointer(str(""))))
	commitConfig(prev)
	computeSettingsLayout()
	invalidateRect.Call(settings.hwnd, 0, 0)
}

func openReplaceModePopup() {
	items := []popupItem{{label: "精确"}, {label: "拼音"}}
	selected := 0
	if settings.replaceAddPinyin {
		selected = 1
	}
	b := settings.replacePyBtnR
	scale := func(v float32) int32 { return int32(math.Round(float64(v) * float64(settings.dpi) / 96)) }
	tl := point{X: scale(b.L), Y: scale(b.T)}
	br := point{X: scale(b.R), Y: scale(b.B)}
	clientToScreen.Call(settings.hwnd, uintptr(unsafe.Pointer(&tl)))
	clientToScreen.Call(settings.hwnd, uintptr(unsafe.Pointer(&br)))
	anchor := windows.Rect{Left: tl.X, Top: tl.Y, Right: br.X, Bottom: br.Y}
	showPopup(settings.hwnd, anchor, b.width(), settings.dpi, items, selected, ctrlReplacePinyin, func(sel int) {
		if sel == 0 || sel == 1 {
			settings.replaceAddPinyin = sel == 1
			invalidateRect.Call(settings.hwnd, 0, 0)
		}
	})
	invalidateRect.Call(settings.hwnd, 0, 0)
}

func toggleReplaceRulePinyin(idx int) {
	if idx < 0 || idx >= len(app.cfg.Replacements) {
		return
	}
	prev := app.cfg
	next := make([]config.ReplaceRule, len(app.cfg.Replacements))
	copy(next, app.cfg.Replacements)
	next[idx].Pinyin = !next[idx].Pinyin
	app.cfg.Replacements = next
	commitConfig(prev)
	invalidateRect.Call(settings.hwnd, 0, 0)
}

func deleteReplaceRule(idx int) {
	if idx < 0 || idx >= len(app.cfg.Replacements) {
		return
	}
	prev := app.cfg
	next := make([]config.ReplaceRule, 0, len(app.cfg.Replacements)-1)
	next = append(next, app.cfg.Replacements[:idx]...)
	next = append(next, app.cfg.Replacements[idx+1:]...)
	app.cfg.Replacements = next
	commitConfig(prev)
	computeSettingsLayout()
	invalidateRect.Call(settings.hwnd, 0, 0)
}

func syncFieldEditText(i int, force bool) {
	if i < 0 || i >= len(settings.rows) || settings.rows[i].editWnd == 0 {
		return
	}
	if !force && (settings.rows[i].editFocused || settings.rows[i].editDirty) {
		return
	}
	f := settings.form[i]
	v := strings.TrimSpace(f.get(&app.cfg))
	if v == "" && f.fallback != "" {
		v = f.fallback
	}
	settings.editSyncing = true
	setWindowText.Call(settings.rows[i].editWnd, uintptr(unsafe.Pointer(str(v))))
	settings.editSyncing = false
	settings.rows[i].editDirty = false
}

func readEditText(hwnd uintptr) string {
	n, _, _ := getWindowTextLength.Call(hwnd)
	if n == 0 {
		return ""
	}
	if n > maxFieldEditLen {
		n = maxFieldEditLen
	}
	buf := make([]uint16, n+1)
	got, _, _ := getWindowText.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if got > n {
		got = n
	}
	return strings.TrimSpace(windows.UTF16ToString(buf[:got]))
}

func applyFieldEdit(rowIdx int) bool {
	if rowIdx < 0 || rowIdx >= len(settings.rows) || !settings.rows[rowIdx].editDirty {
		return false
	}
	settings.rows[rowIdx].editDirty = false
	wnd := settings.rows[rowIdx].editWnd
	if wnd == 0 || rowIdx >= len(settings.form) || !settings.form[rowIdx].kind.isEdit() {
		return false
	}
	f := settings.form[rowIdx]
	raw := readEditText(wnd)
	if f.kind == fieldNumber && raw != "" {
		sec, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(sec) || math.IsInf(sec, 0) || sec < 0 || sec > 3600 {
			return false
		}
	}
	if raw == strings.TrimSpace(f.get(&app.cfg)) {
		return false
	}
	f.set(&app.cfg, raw)
	return true
}

func flushFieldEdit(rowIdx int) {
	prev := app.cfg
	if applyFieldEdit(rowIdx) {
		commitConfig(prev)
	}
}

func flushAllFieldEdits() {
	prev := app.cfg
	dirty := false
	for i := range settings.rows {
		if applyFieldEdit(i) {
			dirty = true
		}
	}
	if dirty {
		commitConfig(prev)
	}
}

func syncFormSelections() {
	for i, f := range settings.form {
		if f.kind == fieldSelect {
			fill(i, settings.rows[i].shown)
		} else if f.kind.isEdit() {
			syncFieldEditText(i, false)
		}
	}
}

func createFieldEdit(rowIdx int, f field) uintptr {
	style := uintptr(wsChild | wsVisible | 0x80) // ES_AUTOHSCROLL
	switch f.kind {
	case fieldNumber:
		style |= 0x1 // ES_CENTER
	case fieldPassword:
		style |= 0x20 // ES_PASSWORD
	}
	wnd, _, _ := createWindow.Call(wsExLayered, uintptr(unsafe.Pointer(str("EDIT"))), 0, style,
		0, 0, 0, 0, settings.hwnd, uintptr(idFieldEditBase+rowIdx), app.instance, 0)
	if wnd != 0 {
		setLayeredAttr.Call(wnd, 0, 255, 2) // LWA_ALPHA = 255 (fully opaque over Mica)
		if f.placeholder != "" {
			sendMessage.Call(wnd, 0x1501, 1, uintptr(unsafe.Pointer(str(f.placeholder)))) // EM_SETCUEBANNER
		}
	}
	return wnd
}

func destroyFieldEdits() {
	for i := range settings.rows {
		if settings.rows[i].editWnd != 0 {
			destroyWindow.Call(settings.rows[i].editWnd)
			settings.rows[i].editWnd = 0
		}
	}
}

func isFieldEditWnd(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	if hwnd == settings.replaceFromWnd || hwnd == settings.replaceToWnd {
		return true
	}
	for i := range settings.rows {
		if settings.rows[i].editWnd == hwnd {
			return true
		}
	}
	return false
}

func buildFormRows() {
	destroyFieldEdits()
	settings.form = settingsFields(app.opts.Devices, settings.providers, &app.cfg)
	settings.rows = make([]settingsRow, len(settings.form))
	for i, f := range settings.form {
		switch {
		case f.kind.isEdit():
			settings.rows[i].editWnd = createFieldEdit(i, f)
			syncFieldEditText(i, true)
		case f.kind == fieldSelect:
			choices := f.choices
			if f.load != nil && f.key != "" {
				shared.Lock()
				if cached := shared.choices[f.key]; len(cached) > 0 {
					choices = cached
				}
				shared.Unlock()
			}
			fill(i, choices)
		}
	}
	refreshEnabled()
}

func rebuildSettingsForm() {
	flushAllFieldEdits()
	closePopup()
	cancelRecording()
	buildFormRows()
	computeSettingsLayout()
	layoutTestEdit()
	sizeSettingsWindow()
	invalidateRect.Call(settings.hwnd, 0, 0)
	redrawVisibleEdits()
}

func providersEqual(a, b []provider.Info) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	return reflect.DeepEqual(a, b)
}

func reloadProvidersAsync() {
	if app.opts.Providers == nil {
		return
	}
	shared.Lock()
	if shared.providersLoading {
		shared.Unlock()
		return
	}
	shared.providersLoading = true
	shared.Unlock()
	go func() {
		list := app.opts.Providers()
		shared.Lock()
		shared.providers = list
		shared.providersLoading = false
		shared.Unlock()
		if app.mainWnd != 0 {
			postMessage.Call(app.mainWnd, wmProviders, 0, 0)
		}
	}()
}

func providersLoaded() {
	shared.Lock()
	latest := shared.providers
	shared.Unlock()
	if !providersEqual(latest, settings.providers) {
		settings.providers = latest
		rebuildSettingsForm()
		return
	}
	if visible(settings.hwnd) {
		invalidateRect.Call(settings.hwnd, 0, 0)
	}
}

func createSettings() {
	shared.choices = map[string][]config.Choice{}
	settings.saveError = app.opts.LoadError
	settings.hwnd, _, _ = createWindow.Call(0, uintptr(unsafe.Pointer(str("KotoTypeSettings"))), uintptr(unsafe.Pointer(str("KotoType 设置"))), settingsStyle,
		0x80000000, 0x80000000, 0, 0, 0, 0, app.instance, 0) // CW_USEDEFAULT
	// WS_EX_LAYERED gives the child EDIT its own opaque DWM surface so GDI's
	// zero alpha bytes do not turn text, caret and selection transparent over Mica.
	settings.testEditWnd, _, _ = createWindow.Call(wsExLayered, uintptr(unsafe.Pointer(str("EDIT"))), 0, wsChild|wsVisible|wsVScroll|0x4|0x40|0x1000, // ES_MULTILINE | ES_AUTOVSCROLL | ES_WANTRETURN
		0, 0, 0, 0, settings.hwnd, idTestEdit, app.instance, 0)
	setLayeredAttr.Call(settings.testEditWnd, 0, 255, 2) // LWA_ALPHA = 255 (fully opaque)
	createReplaceEdit := func(id uintptr, placeholder string) uintptr {
		wnd, _, _ := createWindow.Call(wsExLayered, uintptr(unsafe.Pointer(str("EDIT"))), 0, wsChild|0x80, // ES_AUTOHSCROLL
			0, 0, 0, 0, settings.hwnd, id, app.instance, 0)
		if wnd != 0 {
			setLayeredAttr.Call(wnd, 0, 255, 2)
			sendMessage.Call(wnd, 0x1501, 1, uintptr(unsafe.Pointer(str(placeholder)))) // EM_SETCUEBANNER
		}
		return wnd
	}
	settings.replaceFromWnd = createReplaceEdit(idReplaceFrom, "原词或拼音（如 斯蒂姆 / sidimu）")
	settings.replaceToWnd = createReplaceEdit(idReplaceTo, "替换为（如 Steam，留空即删除）")
	updateTestEditTheme()
	buildFormRows()
	refreshTip()
	dpi, _, _ := getDpiForWindow.Call(settings.hwnd)
	settings.dpi = max(int(dpi), 96)
	settings.canvas = newCanvas(settings.hwnd, settings.dpi)
	settings.mica = styleFrame(settings.hwnd, true)
	computeSettingsLayout()
	layoutTestEdit()
	sizeSettingsWindow()
	reloadProvidersAsync()
}

func sizeSettingsWindow() {
	frame := windows.Rect{
		Right:  int32(math.Round(float64(settingsW) * float64(settings.dpi) / 96)),
		Bottom: int32(math.Round(float64(settings.height) * float64(settings.dpi) / 96)),
	}
	adjustWindowRect.Call(uintptr(unsafe.Pointer(&frame)), settingsStyle, 0, 0, uintptr(settings.dpi))
	setWindowPos.Call(settings.hwnd, 0, 0, 0, uintptr(frame.Right-frame.Left), uintptr(frame.Bottom-frame.Top), 0x2|0x4|0x10) // NOMOVE | NOZORDER | NOACTIVATE
}

func showSettings() {
	settings.mica = styleFrame(settings.hwnd, true)
	if !visible(settings.hwnd) {
		fg, _, _ := getForeground.Call()
		monitor, _, _ := monitorFromWindow.Call(fg, 2) // MONITOR_DEFAULTTONEAREST
		var dpi, dpiY uint32
		getDpiForMonitor.Call(monitor, 0, uintptr(unsafe.Pointer(&dpi)), uintptr(unsafe.Pointer(&dpiY)))
		if newDPI := max(int(dpi), 96); newDPI != settings.dpi {
			settings.dpi = newDPI
			settings.canvas.setDPI(settings.dpi)
			layoutTestEdit()
			sizeSettingsWindow()
		}
		work := workArea(monitor)
		var r windows.Rect
		getWindowRect.Call(settings.hwnd, uintptr(unsafe.Pointer(&r)))
		w, h := r.Right-r.Left, r.Bottom-r.Top
		x := max(work.Left, (work.Left+work.Right-w)/2)
		y := max(work.Top, (work.Top+work.Bottom-h)/2)
		setWindowPos.Call(settings.hwnd, 0, uintptr(x), uintptr(y), 0, 0, 0x1|0x4) // NOSIZE | NOZORDER
	}
	showWindow.Call(settings.hwnd, 1) // SW_SHOWNORMAL
	setForeground.Call(settings.hwnd)
	syncPageControls()
	invalidateRect.Call(settings.hwnd, 0, 0)
	redrawVisibleEdits()
}

// fill updates field i's choice list and active selection.
func fill(i int, choices []config.Choice) {
	settings.rows[i].shown, settings.rows[i].selected = settings.form[i].options(choices, settings.form[i].get(&app.cfg))
	if visible(settings.hwnd) {
		invalidateRect.Call(settings.hwnd, 0, 0)
	}
}

// reloadChoices refetches lists that can change while the app runs.
func reloadChoices() {
	for _, f := range settings.form {
		if f.load == nil || f.key == "" {
			continue
		}
		key, label, load := f.key, f.label, f.load
		go func() {
			choices, err := load()
			shared.Lock()
			shared.choices[key] = choices
			if err != nil && !shared.running {
				shared.status = "读取" + label + "列表失败：" + err.Error()
			}
			shared.Unlock()
			if app.mainWnd != 0 {
				postMessage.Call(app.mainWnd, wmChoices, 0, 0)
				if err != nil {
					postMessage.Call(app.mainWnd, wmTestRefresh, 0, 0)
				}
			}
		}()
	}
}

func recordHotkey(i int) {
	if settings.recording >= 0 {
		cancelRecording()
		return
	}
	settings.recording = i
	invalidateRect.Call(settings.hwnd, 0, 0)
	desktop.CaptureHotkey(func(value string) {
		shared.Lock()
		shared.hotkey = value
		shared.Unlock()
		if app.mainWnd != 0 {
			postMessage.Call(app.mainWnd, wmHotkey, 0, 0)
		}
	})
}

func cancelRecording() {
	if settings.recording >= 0 {
		desktop.CaptureHotkey(nil)
		shared.Lock()
		shared.hotkey = ""
		shared.Unlock()
		hotkeyRecorded()
	}
}

func hotkeyRecorded() {
	if settings.recording < 0 {
		return
	}
	i := settings.recording
	settings.recording = -1
	shared.Lock()
	value := shared.hotkey
	shared.Unlock()
	if value != "" && i < len(settings.form) {
		prev := app.cfg
		settings.form[i].set(&app.cfg, value)
		commitConfig(prev)
	}
	invalidateRect.Call(settings.hwnd, 0, 0)
}

func saveConfig() {
	if app.opts.OnChange == nil {
		return
	}
	if err := app.opts.OnChange(app.cfg); err != nil {
		settings.saveError = "保存失败：" + err.Error()
	} else {
		settings.saveError = ""
	}
}

func commitConfig(prev config.Config) {
	refreshEnabled()
	syncFormSelections()
	if app.cfg.BarStyle != prev.BarStyle {
		syncBarStyle()
		if visible(bar.hwnd) {
			invalidateRect.Call(bar.hwnd, 0, 0)
		}
	}
	if app.cfg.ListeningSound != prev.ListeningSound ||
		app.cfg.ListeningVolume != prev.ListeningVolume ||
		app.cfg.ListeningInterval != prev.ListeningInterval {
		previewListeningSound(app.cfg)
	}
	saveConfig()
	if app.cfg.Hotkey != prev.Hotkey {
		tray(1) // NIM_MODIFY
		if visible(bar.hwnd) {
			invalidateRect.Call(bar.hwnd, 0, 0)
		}
	}
	if visible(settings.hwnd) {
		invalidateRect.Call(settings.hwnd, 0, 0)
	}
}

func choicesLoaded() {
	shared.Lock()
	snapshot := make(map[string][]config.Choice, len(shared.choices))
	for k, v := range shared.choices {
		snapshot[k] = v
	}
	shared.Unlock()
	for i, f := range settings.form {
		if f.key == "" || f.load == nil {
			continue
		}
		choices, ok := snapshot[f.key]
		if !ok || len(choices) == 0 {
			continue
		}
		// Avoid closing a drop-down the user is currently browsing.
		if visible(popup.hwnd) && popup.tag == i {
			continue
		}
		fill(i, choices)
	}
}

func refreshEnabled() {
	for i, f := range settings.form {
		settings.rows[i].enabled = f.enabled == nil || f.enabled(&app.cfg)
	}
}

// refreshTip updates the text-service status card.
func refreshTip() {
	s := tip.Check()
	settings.tipState = s
	shared.Lock()
	failure := shared.tipFail
	shared.Unlock()

	settings.tipError = ""
	if failure != "" && !settings.tipBusy {
		settings.tipError = "操作未完成：" + failure
	}
	switch {
	case settings.tipBusy:
		settings.tipHeadline = "正在处理…"
		settings.tipDetail = "请在 Windows 弹出的授权窗口中确认。"
	case !s.Supported:
		settings.tipHeadline = "不可用"
		settings.tipDetail = "这个版本没有附带输入法服务。"
	case !s.Installed:
		settings.tipHeadline = "未安装"
		settings.tipDetail = "安装后即可直接向任意输入框写入文字，无需切换输入法。"
	case !s.Current:
		settings.tipHeadline = "需要更新"
		settings.tipDetail = fmt.Sprintf("检测到旧版服务，正在 %d 个线程中运行。", s.Active)
	default:
		settings.tipHeadline = "已安装"
		settings.tipDetail = fmt.Sprintf("正在 %d 个线程中运行，可直接语音输入。", s.Active)
	}

	settings.tipInstallLbl = "安装"
	settings.tipInstallPri = true
	if s.Current {
		settings.tipInstallLbl = "重新安装"
		settings.tipInstallPri = false
	} else if s.Installed {
		settings.tipInstallLbl = "更新"
		settings.tipInstallPri = true
	}
	settings.tipCanInstall = s.Supported && !settings.tipBusy
	settings.tipCanUninst = s.Installed && !settings.tipBusy
	if visible(settings.hwnd) {
		invalidateRect.Call(settings.hwnd, 0, 0)
	}
}

func runTip(arg string) {
	settings.tipBusy = true
	shared.Lock()
	shared.tipFail = ""
	shared.Unlock()
	refreshTip()
	go func() {
		err := tip.Elevate(arg)
		shared.Lock()
		if err != nil {
			shared.tipFail = err.Error()
		}
		shared.Unlock()
		if app.mainWnd != 0 {
			postMessage.Call(app.mainWnd, wmTipDone, 0, 0)
		}
	}()
}

func startTest() {
	flushAllFieldEdits()
	ctx, cancel := context.WithCancel(context.Background())
	settings.testCancel = cancel
	shared.Lock()
	shared.text, shared.level, shared.status, shared.running = "", 0, "正在连接…", true
	shared.Unlock()
	refreshTest()
	post := func(change func()) {
		shared.Lock()
		change()
		shared.Unlock()
		if app.mainWnd != 0 {
			postMessage.Call(app.mainWnd, wmTestRefresh, 0, 0)
		}
	}
	snapCfg := app.cfg
	go func() {
		err := app.opts.Test(ctx, snapCfg, func(text string) {
			post(func() { shared.text = text })
		}, func(level float64) {
			status := "正在聆听，请说话…"
			if snapCfg.EchoCancelEnabled() && audio.AECFallback() {
				status = "正在聆听，请说话…（回声消除不可用，已回退普通采集）"
			}
			post(func() { shared.level, shared.status = level, status })
		})
		post(func() {
			shared.running, shared.level, shared.status = false, 0, "测试结束。"+testHint
			if err != nil {
				shared.status = "测试失败：" + err.Error()
			}
		})
	}()
}

func stopTest() {
	if settings.testCancel != nil {
		settings.testCancel()
		settings.testCancel = nil
	}
}

func refreshTest() {
	shared.Lock()
	text, level, status, running := shared.text, shared.level, shared.status, shared.running
	shared.Unlock()
	if !running {
		stopTest()
	}
	textChanged := text != settings.testText
	settings.testText, settings.testLevel, settings.testStatus, settings.testRunning = text, level, status, running
	if textChanged && settings.testEditWnd != 0 {
		setWindowText.Call(settings.testEditWnd, uintptr(unsafe.Pointer(str(settings.testText))))
		sendMessage.Call(settings.testEditWnd, 0xb1, ^uintptr(0), ^uintptr(0)) // EM_SETSEL to the end
		sendMessage.Call(settings.testEditWnd, 0xb7, 0, 0)                     // EM_SCROLLCARET
	}
	if visible(settings.hwnd) {
		invalidateRect.Call(settings.hwnd, 0, 0)
	}
}

func openConfigLocationPopup() {
	flushAllFieldEdits()
	locs := []struct {
		value string
		label string
	}{
		{config.LocationAppData, "系统目录 (%AppData%)"},
		{config.LocationPortable, "程序同目录"},
	}
	cur := config.CurrentLocation()
	selected := 0
	items := make([]popupItem, len(locs))
	for i, l := range locs {
		items[i] = popupItem{label: l.label}
		if l.value == cur {
			selected = i
		}
	}
	scale := func(v float32) int32 { return int32(math.Round(float64(v) * float64(settings.dpi) / 96)) }
	tl := point{X: scale(settings.cfgLocRect.L), Y: scale(settings.cfgLocRect.T)}
	br := point{X: scale(settings.cfgLocRect.R), Y: scale(settings.cfgLocRect.B)}
	clientToScreen.Call(settings.hwnd, uintptr(unsafe.Pointer(&tl)))
	clientToScreen.Call(settings.hwnd, uintptr(unsafe.Pointer(&br)))
	anchor := windows.Rect{Left: tl.X, Top: tl.Y, Right: br.X, Bottom: br.Y}
	showPopup(settings.hwnd, anchor, settings.cfgLocRect.width(), settings.dpi, items, selected, ctrlCfgLoc, func(sel int) {
		if sel < 0 || sel >= len(locs) {
			return
		}
		target := locs[sel].value
		if target == config.CurrentLocation() {
			return
		}
		err := config.Move(target, app.cfg, false)
		if errors.Is(err, config.ErrExists) {
			dst, _ := config.PathFor(target)
			msg := "目标位置已存在配置文件：\n\n" + dst + "\n\n是否用当前配置覆盖它？"
			ans, _, _ := messageBox.Call(settings.hwnd, uintptr(unsafe.Pointer(str(msg))), uintptr(unsafe.Pointer(str("移动配置文件"))), 0x4|0x20) // MB_YESNO | MB_ICONQUESTION
			if ans != 6 {                                                                                                                    // IDYES
				return
			}
			err = config.Move(target, app.cfg, true)
		}
		if err != nil {
			messageBox.Call(settings.hwnd, uintptr(unsafe.Pointer(str("移动配置文件失败："+err.Error()))), uintptr(unsafe.Pointer(str("KotoType"))), 0x10) // MB_ICONERROR
			return
		}
		invalidateRect.Call(settings.hwnd, 0, 0)
	})
	invalidateRect.Call(settings.hwnd, 0, 0)
}

func openConfigDir() {
	p, err := config.FilePath()
	if err != nil {
		return
	}
	if _, err := os.Stat(p); err == nil {
		arg := `/select,"` + p + `"`
		shellExecute.Call(0, uintptr(unsafe.Pointer(str("open"))), uintptr(unsafe.Pointer(str("explorer.exe"))), uintptr(unsafe.Pointer(str(arg))), 0, 1)
		return
	}
	dir := filepath.Dir(p)
	_ = os.MkdirAll(dir, 0o755)
	shellExecute.Call(0, uintptr(unsafe.Pointer(str("open"))), uintptr(unsafe.Pointer(str(dir))), 0, 0, 1)
}

func openFieldPopup(i int) {
	items := make([]popupItem, len(settings.rows[i].shown))
	for idx, c := range settings.rows[i].shown {
		items[idx] = popupItem{label: c.Name}
	}
	b := settings.rows[i].box
	scale := func(v float32) int32 { return int32(math.Round(float64(v) * float64(settings.dpi) / 96)) }
	tl := point{X: scale(b.L), Y: scale(b.T)}
	br := point{X: scale(b.R), Y: scale(b.B)}
	clientToScreen.Call(settings.hwnd, uintptr(unsafe.Pointer(&tl)))
	clientToScreen.Call(settings.hwnd, uintptr(unsafe.Pointer(&br)))
	anchor := windows.Rect{Left: tl.X, Top: tl.Y, Right: br.X, Bottom: br.Y}
	showPopup(settings.hwnd, anchor, b.width(), settings.dpi, items, settings.rows[i].selected, i, func(sel int) {
		if sel >= 0 && sel < len(settings.rows[i].shown) {
			prev := app.cfg
			settings.rows[i].selected = sel
			settings.form[i].set(&app.cfg, settings.rows[i].shown[sel].Value)
			rebuilds := settings.form[i].rebuilds
			commitConfig(prev)
			if rebuilds {
				rebuildSettingsForm()
			}
		}
	})
	invalidateRect.Call(settings.hwnd, 0, 0)
}

func activateControl(id int) {
	switch {
	case id >= 0 && id < len(settings.form):
		f := settings.form[id]
		switch f.kind {
		case fieldHotkey:
			recordHotkey(id)
		case fieldToggle:
			prev := app.cfg
			next := f.onValue
			if f.get(&app.cfg) == f.onValue {
				next = f.offValue
			}
			f.set(&app.cfg, next)
			commitConfig(prev)
		default:
			openFieldPopup(id)
		}
	case id >= ctrlTabBase && id < ctrlTabBase+tabCount:
		switchSettingsTab(id - ctrlTabBase)
	case id == ctrlReplaceAdd:
		addReplaceRule()
	case id == ctrlReplacePinyin:
		openReplaceModePopup()
	case id >= ctrlReplacePyBase:
		toggleReplaceRulePinyin(id - ctrlReplacePyBase)
	case id >= ctrlReplaceDelBase:
		deleteReplaceRule(id - ctrlReplaceDelBase)
	case id == ctrlRefreshProviders:
		reloadProvidersAsync()
	case id == ctrlCfgLoc:
		openConfigLocationPopup()
	case id == ctrlCfgDir:
		openConfigDir()
	case id == ctrlTipInstall:
		runTip(tip.InstallArg)
	case id == ctrlTipUninstall:
		runTip(tip.UninstallArg)
	case id == ctrlTest:
		if settings.testCancel != nil {
			stopTest()
		} else {
			startTest()
		}
	case id == ctrlAbout:
		showAbout()
	}
}

func settingsProc(hwnd, message, wParam, lParam uintptr) uintptr {
	switch message {
	case wmActivate:
		if wParam&0xffff != 0 {
			reloadProvidersAsync()
			reloadChoices()
			refreshTip()
		} else {
			cancelRecording()
			closePopup()
		}
		return 0
	case wmMove, wmNCLButtonDown, wmRButtonDown:
		closePopup()
	case wmCommand:
		id, code := int(wParam&0xffff), wParam>>16
		if id == idTestEdit {
			switch code {
			case 0x0100: // EN_SETFOCUS
				settings.testEditFocused = true
				invalidateRect.Call(hwnd, 0, 0)
			case 0x0200: // EN_KILLFOCUS
				settings.testEditFocused = false
				invalidateRect.Call(hwnd, 0, 0)
			}
			return 0
		}
		if id == idReplaceFrom || id == idReplaceTo {
			focused := code == 0x0100
			if code == 0x0100 || code == 0x0200 {
				if id == idReplaceFrom {
					settings.replaceFromFoc = focused
				} else {
					settings.replaceToFoc = focused
				}
				invalidateRect.Call(hwnd, 0, 0)
			}
			return 0
		}
		if rowIdx := id - idFieldEditBase; rowIdx >= 0 && rowIdx < len(settings.form) && settings.form[rowIdx].kind.isEdit() {
			switch code {
			case 0x0100: // EN_SETFOCUS
				settings.rows[rowIdx].editFocused = true
				invalidateRect.Call(hwnd, 0, 0)
			case 0x0200: // EN_KILLFOCUS
				settings.rows[rowIdx].editFocused = false
				flushFieldEdit(rowIdx)
				syncFieldEditText(rowIdx, true)
				invalidateRect.Call(hwnd, 0, 0)
			case 0x0300: // EN_CHANGE
				if settings.editSyncing {
					return 0
				}
				settings.rows[rowIdx].editDirty = true
			}
			return 0
		}
	case wmCtlColorEdit:
		if lParam == settings.testEditWnd || isFieldEditWnd(lParam) {
			_, bgRef, fgRef := testEditColors()
			setTextColor.Call(wParam, fgRef)
			setBkColor.Call(wParam, bgRef)
			return settings.testEditBrush
		}
	case wmDPIChanged:
		closePopup()
		settings.dpi = max(int(hiword(wParam)), 96)
		settings.canvas.setDPI(settings.dpi)
		layoutTestEdit()
		sizeSettingsWindow()
		invalidateRect.Call(hwnd, 0, 0)
		return 0
	case wmMouseMove:
		if settings.draggingSlider >= 0 {
			updateSliderFromX(settings.draggingSlider, loword(lParam))
			return 0
		}
		if hit := settingsHit(loword(lParam), hiword(lParam)); hit != settings.hover {
			settings.hover = hit
			invalidateRect.Call(hwnd, 0, 0)
			trackMouseLeave(hwnd)
		}
		return 0
	case wmMouseLeave:
		if settings.draggingSlider >= 0 {
			return 0
		}
		if settings.hover != ctrlNone || settings.pressed != ctrlNone {
			settings.hover = ctrlNone
			settings.pressed = ctrlNone
			invalidateRect.Call(hwnd, 0, 0)
		}
		return 0
	case wmLButtonDown:
		setFocus.Call(hwnd)
		hit := settingsHit(loword(lParam), hiword(lParam))
		if visible(popup.hwnd) {
			same := hit == popup.tag
			closePopup()
			if same {
				return 0
			}
		}
		if settings.recording >= 0 && hit != settings.recording {
			cancelRecording()
		}
		if hit >= 0 && hit < len(settings.form) && settings.form[hit].kind == fieldSlider {
			settings.draggingSlider = hit
			settings.sliderPrevCfg = app.cfg
			settings.pressed = hit
			setCapture.Call(hwnd)
			updateSliderFromX(hit, loword(lParam))
			invalidateRect.Call(hwnd, 0, 0)
			return 0
		}
		settings.pressed = hit
		invalidateRect.Call(hwnd, 0, 0)
		return 0
	case wmLButtonUp:
		if settings.draggingSlider >= 0 {
			settings.pressed = ctrlNone
			finishSliderDrag(true)
			invalidateRect.Call(hwnd, 0, 0)
			return 0
		}
		hit := settingsHit(loword(lParam), hiword(lParam))
		pressed := settings.pressed
		settings.pressed = ctrlNone
		invalidateRect.Call(hwnd, 0, 0)
		if hit != ctrlNone && hit == pressed {
			activateControl(hit)
		}
		return 0
	case wmCaptureChanged:
		finishSliderDrag(false)
		return 0
	case wmMouseWheel:
		if visible(popup.hwnd) {
			popupScrollWheel(wParam)
			return 0
		}
		if settings.activeTab == tabReplace {
			delta := int(int16(wParam >> 16))
			if delta > 0 {
				settings.replaceScroll--
			} else if delta < 0 {
				settings.replaceScroll++
			}
			computeSettingsLayout()
			invalidateRect.Call(hwnd, 0, 0)
		}
		return 0
	case wmKeyDown:
		if visible(popup.hwnd) && popupHandleKey(wParam) {
			return 0
		}
		if wParam == 0x1b { // VK_ESCAPE
			cancelRecording()
			closePopup()
		}
		return 0
	case wmEraseBkgnd:
		return 1
	case wmPaint:
		var ps paintStruct
		beginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		paintSettings()
		endPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
		return 0
	case wmClose:
		flushAllFieldEdits()
		cancelRecording()
		closePopup()
		stopTest()
		stopListeningSound()
		showWindow.Call(hwnd, swHide)
		settings.canvas.release()
		trimIdleMemory()
		return 0
	}
	return defProc(hwnd, message, wParam, lParam)
}
