package ui

import (
	"fmt"

	"github.com/KotoType/KotoType/internal/config"
	"github.com/KotoType/KotoType/internal/desktop"
)

var settingsNavItems = [tabCount]struct {
	icon  string
	label string
}{
	{icon: "\ue720", label: "语音识别"},
	{icon: "\ue767", label: "输入与音频"},
	{icon: "\ue8ab", label: "关键字替换"},
	{icon: "\ue713", label: "常规与服务"},
}

func sectionTab(section string) int {
	switch section {
	case "识别":
		return tabRecognition
	case "输入":
		return tabInput
	case "常规":
		return tabGeneral
	default:
		return tabGeneral
	}
}

const replaceRowH = float32(38)

func replaceVisibleCount() int {
	h := settings.replaceListR.height()
	if h <= 0 {
		return 0
	}
	return max(1, int(h/replaceRowH))
}

// computeSettingsLayout lays out the left navigation rail and the active page's
// cards and controls in 96-DPI DIPs inside a fixed, compact window.
func computeSettingsLayout() {
	const (
		navL          = float32(12)
		navW          = float32(146)
		navItemH      = float32(38)
		navGap        = float32(4)
		contentL      = float32(174)
		contentR      = float32(settingsW - 20)
		contentW      = contentR - contentL
		contentTop    = float32(16)
		contentBottom = float32(settingsFixedH - 44)
		rowH          = float32(38)
		titleH        = float32(20)
		titleGap      = float32(4)
		cardGap       = float32(12)
	)

	settings.height = settingsFixedH

	// Left navigation rail items.
	for i := range tabCount {
		y := contentTop + float32(i)*(navItemH+navGap)
		settings.navRects[i] = rectF{navL, y, navL + navW, y + navItemH}
	}
	settings.aboutRect = rectF{navL, settingsFixedH - 44, navL + navW, settingsFixedH - 12}
	settings.footerY = settingsFixedH - 38

	// Group dynamic form rows by section and assign each to its navigation tab.
	settings.cards = settings.cards[:0]
	tabY := [tabCount]float32{contentTop, contentTop, contentTop, contentTop}
	for i := 0; i < len(settings.form); {
		title := settings.form[i].section
		tab := sectionTab(title)
		start := i
		i++
		for i < len(settings.form) && settings.form[i].section == "" {
			i++
		}
		count := i - start
		y := tabY[tab]
		cardTop := y + titleH + titleGap
		cardBottom := cardTop + float32(count)*rowH
		settings.cards = append(settings.cards, cardGroup{
			tab:    tab,
			title:  title,
			titleY: y,
			rect:   rectF{contentL, cardTop, contentR, cardBottom},
			first:  start,
			count:  count,
		})
		for j := 0; j < count; j++ {
			idx := start + j
			ry := cardTop + float32(j)*rowH
			settings.rows[idx].tab = tab
			settings.rows[idx].rowRect = rectF{contentL, ry, contentR, ry + rowH}
			switch {
			case idx == 0:
				const refreshW, gap = 30, 6
				settings.provRefreshRect = rectF{contentR - 14 - refreshW, ry + 5, contentR - 14, ry + rowH - 5}
				settings.rows[idx].box = rectF{contentL + 132, ry + 5, settings.provRefreshRect.L - gap, ry + rowH - 5}
			case settings.form[idx].kind == fieldToggle:
				settings.rows[idx].box = rectF{contentR - 96, ry + 5, contentR - 14, ry + rowH - 5}
			case settings.form[idx].kind == fieldNumber:
				settings.rows[idx].box = rectF{contentL + 132, ry + 5, contentL + 132 + 76, ry + rowH - 5}
			default:
				settings.rows[idx].box = rectF{contentL + 132, ry + 5, contentR - 14, ry + rowH - 5}
			}
		}
		tabY[tab] = cardBottom + cardGap
	}

	// Append the config-location row to the "常规" card on tabGeneral.
	for i := range settings.cards {
		if settings.cards[i].tab != tabGeneral {
			continue
		}
		ry := settings.cards[i].rect.B
		settings.cards[i].rect.B += rowH
		settings.cfgRowRect = rectF{contentL, ry, contentR, ry + rowH}
		const dirBtnW, gap = 88, 6
		settings.cfgDirRect = rectF{contentR - 14 - dirBtnW, ry + 5, contentR - 14, ry + rowH - 5}
		settings.cfgLocRect = rectF{contentL + 132, ry + 5, settings.cfgDirRect.L - gap, ry + rowH - 5}
		tabY[tabGeneral] = settings.cards[i].rect.B + cardGap
		break
	}

	// Tab 0 (语音识别): live recognition test card fills the space below the provider card.
	settings.testTitleY = tabY[tabRecognition]
	testTop := settings.testTitleY + titleH + titleGap
	testBottom := max(testTop+150, contentBottom)
	settings.testCardR = rectF{contentL, testTop, contentR, testBottom}
	settings.testBtnRect = rectF{contentL + 14, testTop + 14, contentL + 124, testTop + 46}
	settings.testStatR = rectF{contentL + 134, testTop + 11, contentR - 14, testTop + 49}
	settings.testLvlRect = rectF{contentL + 14, testTop + 56, contentR - 14, testTop + 62}
	settings.testBoxRect = rectF{contentL + 14, testTop + 72, contentR - 14, testBottom - 14}

	// Tab 2 (关键字替换): add-rule bar on top, scrollable rule list below.
	addCardTop := contentTop + titleH + titleGap
	settings.replaceAddCardR = rectF{contentL, addCardTop, contentR, addCardTop + 54}
	const addBtnW, pyBtnW, arrowW, pad, gap = float32(60), float32(68), float32(22), float32(12), float32(6)
	inputW := (contentW - pad*2 - addBtnW - pyBtnW - gap*2 - arrowW) / 2
	inY1, inY2 := addCardTop+12, addCardTop+42
	settings.replaceFromRect = rectF{contentL + pad, inY1, contentL + pad + inputW, inY2}
	settings.replaceToRect = rectF{settings.replaceFromRect.R + arrowW, inY1, settings.replaceFromRect.R + arrowW + inputW, inY2}
	settings.replacePyBtnR = rectF{contentR - pad - addBtnW - gap - pyBtnW, inY1, contentR - pad - addBtnW - gap, inY2}
	settings.replaceAddBtnR = rectF{contentR - pad - addBtnW, inY1, contentR - pad, inY2}

	listTop := settings.replaceAddCardR.B + cardGap + titleH + titleGap
	settings.replaceListR = rectF{contentL, listTop, contentR, contentBottom}
	vis := replaceVisibleCount()
	maxScroll := max(0, len(app.cfg.Replacements)-vis)
	settings.replaceScroll = max(0, min(settings.replaceScroll, maxScroll))
	settings.replaceDelRects = settings.replaceDelRects[:0]
	settings.replacePyRects = settings.replacePyRects[:0]
	for i := 0; i < vis && settings.replaceScroll+i < len(app.cfg.Replacements); i++ {
		ry := settings.replaceListR.T + float32(i)*replaceRowH
		settings.replaceDelRects = append(settings.replaceDelRects, rectF{contentR - 42, ry + 5, contentR - 14, ry + replaceRowH - 5})
		settings.replacePyRects = append(settings.replacePyRects, rectF{contentR - 94, ry + 7, contentR - 48, ry + replaceRowH - 7})
	}

	// Tab 3 (常规与服务): TSF text service card below the general card.
	settings.tipTitleY = tabY[tabGeneral]
	tipTop := settings.tipTitleY + titleH + titleGap
	tipBottom := min(contentBottom, tipTop+148)
	if tipBottom < tipTop+116 {
		tipBottom = tipTop + 116
	}
	settings.tipCardRect = rectF{contentL, tipTop, contentR, tipBottom}
	settings.tipInstRect = rectF{contentL + 14, tipBottom - 44, contentL + 122, tipBottom - 12}
	settings.tipUninRect = rectF{contentL + 130, tipBottom - 44, contentL + 226, tipBottom - 12}
}

func settingsHit(xPx, yPx int32) int {
	x, y := settings.canvas.pixels(xPx), settings.canvas.pixels(yPx)
	for i := range tabCount {
		if settings.navRects[i].contains(x, y) {
			return ctrlTabBase + i
		}
	}
	if settings.aboutRect.contains(x, y) {
		return ctrlAbout
	}
	for i := range settings.rows {
		if settings.rows[i].tab != settings.activeTab {
			continue
		}
		if !settings.form[i].kind.isEdit() && settings.rows[i].enabled && settings.rows[i].box.contains(x, y) {
			return i
		}
	}
	switch settings.activeTab {
	case tabRecognition:
		if app.opts.Providers != nil && settings.provRefreshRect.contains(x, y) {
			return ctrlRefreshProviders
		}
		if settings.testBtnRect.contains(x, y) {
			return ctrlTest
		}
	case tabReplace:
		if settings.replaceAddBtnR.contains(x, y) {
			return ctrlReplaceAdd
		}
		if settings.replacePyBtnR.contains(x, y) {
			return ctrlReplacePinyin
		}
		for i, r := range settings.replacePyRects {
			if r.contains(x, y) {
				return ctrlReplacePyBase + settings.replaceScroll + i
			}
		}
		for i, r := range settings.replaceDelRects {
			if r.contains(x, y) {
				return ctrlReplaceDelBase + settings.replaceScroll + i
			}
		}
	case tabGeneral:
		switch {
		case settings.cfgLocRect.contains(x, y):
			return ctrlCfgLoc
		case settings.cfgDirRect.contains(x, y):
			return ctrlCfgDir
		case settings.tipCanInstall && settings.tipInstRect.contains(x, y):
			return ctrlTipInstall
		case settings.tipCanUninst && settings.tipUninRect.contains(x, y):
			return ctrlTipUninstall
		}
	}
	return ctrlNone
}

func drawButton(c *canvas, r rectF, label, icon string, primary, enabled, hovered, pressed bool) {
	var fill, border, fg rgba
	switch {
	case !enabled:
		fill, border, fg = th.control.alpha(th.control.A*0.5), th.border, th.disabled
	case primary:
		fill, fg = th.accent, th.onAccent
		if pressed && hovered {
			fill = th.accentPressed
		} else if hovered {
			fill = th.accentHover
		}
	default:
		fill, border, fg = th.control, th.controlBorder, th.text
		if pressed && hovered {
			fill, border = th.pressed, th.controlHoverBorder
		} else if hovered {
			fill, border = th.hover, th.controlHoverBorder
		}
	}
	c.fill(r, 4, fill)
	if !primary || !enabled {
		c.stroke(r.inset(0.5), 3.5, 1, border)
	}
	f := textFont{size: 13.5, align: 2, middle: true}
	if icon == "" {
		c.text(label, r, f, fg)
		return
	}
	if label == "" {
		c.text(icon, r, textFont{size: 12.5, icon: true, align: 2, middle: true}, fg)
		return
	}
	tw, _ := measureText(label, f, r.width())
	const iconW, gap = 14, 6
	startX := r.L + (r.width()-(iconW+gap+tw))/2
	c.text(icon, rectF{startX, r.T, startX + iconW, r.B}, textFont{size: 12.5, icon: true, align: 2, middle: true}, fg)
	c.text(label, rectF{startX + iconW + gap, r.T, r.R, r.B}, textFont{size: 13.5, middle: true}, fg)
}

func drawToggle(c *canvas, r rectF, on, hovered, pressed bool) {
	track := rectF{r.L, r.T + (r.height()-20)/2, r.L + 40, r.T + (r.height()+20)/2}
	cy := (track.T + track.B) / 2
	if on {
		fill := th.accent
		if pressed && hovered {
			fill = th.accentPressed
		} else if hovered {
			fill = th.accentHover
		}
		c.fill(track, 10, fill)
		c.circle(track.R-10, cy, 6, th.onAccent)
		c.text("开启", rectF{track.R + 8, r.T, r.R, r.B}, textFont{size: 13, align: 1, middle: true}, th.text)
	} else {
		fill := th.control.alpha(th.control.A * 0.4)
		if pressed && hovered {
			fill = th.itemPressed
		} else if hovered {
			fill = th.itemHover
		}
		c.fill(track, 10, fill)
		c.stroke(track.inset(0.5), 9.5, 1, th.subtle)
		c.circle(track.L+10, cy, 6, th.subtle)
		c.text("关闭", rectF{track.R + 8, r.T, r.R, r.B}, textFont{size: 13, align: 1, middle: true}, th.subtle)
	}
}

func drawSlider(c *canvas, r rectF, ratio float32, label string, hovered, dragging bool) {
	track := sliderTrackRect(r)
	cy := (track.T + track.B) / 2
	bar := rectF{track.L, cy - 2, track.R, cy + 2}
	c.fill(bar, 2, th.controlBorder)
	thumbX := track.L + track.width()*max(0, min(ratio, 1))
	if thumbX > track.L {
		c.fill(rectF{track.L, cy - 2, thumbX, cy + 2}, 2, th.accent)
	}
	// Fluent thumb: outer ring + accent core that expands on hover and shrinks on press.
	const outerR = float32(9)
	thumbBox := rectF{thumbX - outerR, cy - outerR, thumbX + outerR, cy + outerR}
	c.fill(thumbBox, outerR, th.flyout)
	c.stroke(thumbBox.inset(0.5), outerR-0.5, 1, th.controlBorder)
	innerR := float32(5)
	if dragging {
		innerR = 4.2
	} else if hovered {
		innerR = 6
	}
	c.circle(thumbX, cy, innerR, th.accent)
	c.text(label, rectF{track.R + 12, r.T, r.R, r.B}, textFont{size: 13, align: 1, middle: true}, th.subtle)
}

func paintSettings() {
	c := settings.canvas
	if !c.begin() {
		return
	}
	if settings.mica {
		c.clear(rgba{})
	} else {
		c.clear(th.window)
	}

	sectionFont := textFont{size: 13.5, bold: true, middle: true}
	labelFont := textFont{size: 13.5, middle: true}

	// Left navigation rail (Windows 11 NavigationView style).
	for i, item := range settingsNavItems {
		r := settings.navRects[i]
		active := settings.activeTab == i
		hovered := settings.hover == ctrlTabBase+i
		pressed := settings.pressed == ctrlTabBase+i
		switch {
		case active && pressed && hovered:
			c.fill(r, 6, th.itemPressed)
		case active:
			c.fill(r, 6, th.card)
		case pressed && hovered:
			c.fill(r, 6, th.itemPressed)
		case hovered:
			c.fill(r, 6, th.itemHover)
		}
		if active {
			pill := rectF{r.L + 2, r.T + 10, r.L + 5, r.B - 10}
			c.fill(pill, 1.5, th.accent)
		}
		fg := th.subtle
		if active || hovered {
			fg = th.text
		}
		iconCol := fg
		if active {
			iconCol = th.accent
		}
		c.text(item.icon, rectF{r.L + 12, r.T, r.L + 30, r.B}, textFont{size: 13.5, icon: true, align: 2, middle: true}, iconCol)
		c.text(item.label, rectF{r.L + 38, r.T, r.R - 8, r.B}, textFont{size: 13.5, bold: active, middle: true}, fg)
	}

	// Subtle vertical divider between navigation rail and page content.
	c.line(164.5, 14, 164.5, settingsFixedH-14, 1, th.divider)

	// About button pinned at the bottom of the navigation rail.
	if settings.hover == ctrlAbout {
		bg := th.itemHover
		if settings.pressed == ctrlAbout {
			bg = th.itemPressed
		}
		c.fill(settings.aboutRect, 6, bg)
	}
	c.text("\ue946", rectF{settings.aboutRect.L + 10, settings.aboutRect.T, settings.aboutRect.L + 28, settings.aboutRect.B}, textFont{size: 13, icon: true, align: 2, middle: true}, th.accent)
	c.text("关于 "+app.opts.Version, rectF{settings.aboutRect.L + 34, settings.aboutRect.T, settings.aboutRect.R - 6, settings.aboutRect.B}, textFont{size: 12.5, middle: true}, th.accent)

	// Active page's form cards.
	for _, g := range settings.cards {
		if g.tab != settings.activeTab {
			continue
		}
		c.text(g.title, rectF{g.rect.L + 2, g.titleY, g.rect.R, g.titleY + 20}, sectionFont, th.text)
		c.fill(g.rect, 8, th.card)
		c.stroke(g.rect.inset(0.5), 7.5, 1, th.border)

		for j := 0; j < g.count; j++ {
			i := g.first + j
			f := settings.form[i]
			r := settings.rows[i]
			if j > 0 {
				c.line(g.rect.L+14, r.rowRect.T+0.5, g.rect.R-14, r.rowRect.T+0.5, 1, th.divider)
			}
			lblCol := th.text
			if !r.enabled {
				lblCol = th.disabled
			}
			c.text(f.label, rectF{r.rowRect.L + 14, r.rowRect.T, r.rowRect.L + 126, r.rowRect.B}, labelFont, lblCol)

			hovered := settings.hover == i
			pressed := settings.pressed == i
			switch f.kind {
			case fieldNumber, fieldText, fieldPassword:
				editBg, _, _ := testEditColors()
				c.fill(r.box, 4, editBg)
				if r.editFocused {
					c.stroke(r.box.inset(0.75), 3.5, 1.5, th.accent)
				} else {
					c.stroke(r.box.inset(0.5), 3.5, 1, th.controlBorder)
				}
				if f.unit != "" {
					c.text(f.unit, rectF{r.box.R + 10, r.rowRect.T, g.rect.R - 14, r.rowRect.B}, textFont{size: 12.5, middle: true}, th.subtle)
				}
			case fieldToggle:
				drawToggle(c, r.box, f.get(&app.cfg) == f.onValue, hovered, pressed)
			case fieldSlider:
				v := sliderValue(f)
				ratio := float32(0)
				if f.maxVal > f.minVal {
					ratio = float32((v - f.minVal) / (f.maxVal - f.minVal))
				}
				lbl := formatSliderValue(f, v) + f.unit
				drawSlider(c, r.box, ratio, lbl, hovered, settings.draggingSlider == i)
			case fieldHotkey:
				if settings.recording == i {
					c.fill(r.box, 4, th.accent.alpha(0.10))
					c.stroke(r.box.inset(0.75), 3.5, 1.5, th.accent)
					c.text("请按下新的快捷键（Esc 取消）", r.box.inset(4), textFont{size: 12.5, align: 2, middle: true}, th.accent)
				} else {
					drawButton(c, r.box, desktop.HotkeyName(f.get(&app.cfg)), "", false, r.enabled, hovered, pressed)
				}
			default:
				open := visible(popup.hwnd) && popup.tag == i
				fill, border, fg, chev := th.control, th.controlBorder, th.text, th.subtle
				switch {
				case !r.enabled:
					fill, border, fg, chev = th.control.alpha(th.control.A*0.5), th.border, th.disabled, th.disabled
				case open:
					fill, border = th.hover, th.accent
				case pressed && hovered:
					fill, border = th.pressed, th.controlHoverBorder
				case hovered:
					fill, border = th.hover, th.controlHoverBorder
				}
				c.fill(r.box, 4, fill)
				c.stroke(r.box.inset(0.5), 3.5, 1, border)
				val := ""
				if r.selected >= 0 && r.selected < len(r.shown) {
					val = r.shown[r.selected].Name
				}
				c.text(val, rectF{r.box.L + 10, r.box.T, r.box.R - 26, r.box.B}, textFont{size: 13.5, middle: true}, fg)
				c.text("\ue70d", rectF{r.box.R - 24, r.box.T, r.box.R - 6, r.box.B}, textFont{size: 10, icon: true, align: 2, middle: true}, chev)
				if i == 0 {
					drawButton(c, settings.provRefreshRect, "", "\ue72c", false, app.opts.Providers != nil, settings.hover == ctrlRefreshProviders, settings.pressed == ctrlRefreshProviders)
				}
			}
		}

		// Config location selector + open-folder button at the bottom of the general card.
		if g.tab == tabGeneral {
			c.line(g.rect.L+14, settings.cfgRowRect.T+0.5, g.rect.R-14, settings.cfgRowRect.T+0.5, 1, th.divider)
			c.text("配置位置", rectF{settings.cfgRowRect.L + 14, settings.cfgRowRect.T, settings.cfgRowRect.L + 126, settings.cfgRowRect.B}, labelFont, th.text)

			open := visible(popup.hwnd) && popup.tag == ctrlCfgLoc
			fill, border := th.control, th.controlBorder
			switch {
			case open:
				fill, border = th.hover, th.accent
			case settings.pressed == ctrlCfgLoc && settings.hover == ctrlCfgLoc:
				fill, border = th.pressed, th.controlHoverBorder
			case settings.hover == ctrlCfgLoc:
				fill, border = th.hover, th.controlHoverBorder
			}
			c.fill(settings.cfgLocRect, 4, fill)
			c.stroke(settings.cfgLocRect.inset(0.5), 3.5, 1, border)
			locName := "系统目录 (%AppData%)"
			if config.CurrentLocation() == config.LocationPortable {
				locName = "程序同目录"
			}
			c.text(locName, rectF{settings.cfgLocRect.L + 10, settings.cfgLocRect.T, settings.cfgLocRect.R - 24, settings.cfgLocRect.B}, textFont{size: 13, middle: true}, th.text)
			c.text("\ue70d", rectF{settings.cfgLocRect.R - 22, settings.cfgLocRect.T, settings.cfgLocRect.R - 4, settings.cfgLocRect.B}, textFont{size: 10, icon: true, align: 2, middle: true}, th.subtle)

			drawButton(c, settings.cfgDirRect, "打开目录", "\ue838", false, true, settings.hover == ctrlCfgDir, settings.pressed == ctrlCfgDir)
		}
	}

	// Page-specific cards.
	switch settings.activeTab {
	case tabRecognition:
		c.text("实时测试", rectF{settings.testCardR.L + 2, settings.testTitleY, settings.testCardR.R, settings.testTitleY + 20}, sectionFont, th.text)
		c.fill(settings.testCardR, 8, th.card)
		c.stroke(settings.testCardR.inset(0.5), 7.5, 1, th.border)

		testLbl, testIcon := "开始测试", "\ue720"
		if settings.testRunning {
			testLbl, testIcon = "停止测试", "\ue71a"
		}
		drawButton(c, settings.testBtnRect, testLbl, testIcon, true, true, settings.hover == ctrlTest, settings.pressed == ctrlTest)
		c.text(settings.testStatus, settings.testStatR, textFont{size: 12, wrap: true, clipped: true}, th.subtle)

		c.fill(settings.testLvlRect, 3, th.divider)
		if lvl := float32(max(0, min(settings.testLevel, 1))); lvl > 0.01 {
			fillW := max(6, settings.testLvlRect.width()*lvl)
			c.fill(rectF{settings.testLvlRect.L, settings.testLvlRect.T, settings.testLvlRect.L + fillW, settings.testLvlRect.B}, 3, th.accent)
		}

		editBg, _, _ := testEditColors()
		c.fill(settings.testBoxRect, 6, editBg)
		if settings.testEditFocused {
			c.stroke(settings.testBoxRect.inset(0.75), 5.5, 1.5, th.accent)
		} else {
			c.stroke(settings.testBoxRect.inset(0.5), 5.5, 1, th.controlBorder)
		}

	case tabReplace:
		c.text("添加替换规则", rectF{settings.replaceAddCardR.L + 2, 16, settings.replaceAddCardR.R, 36}, sectionFont, th.text)
		c.fill(settings.replaceAddCardR, 8, th.card)
		c.stroke(settings.replaceAddCardR.inset(0.5), 7.5, 1, th.border)

		editBg, _, _ := testEditColors()
		drawEditFrame := func(r rectF, focused bool) {
			c.fill(r, 4, editBg)
			if focused {
				c.stroke(r.inset(0.75), 3.5, 1.5, th.accent)
			} else {
				c.stroke(r.inset(0.5), 3.5, 1, th.controlBorder)
			}
		}
		drawEditFrame(settings.replaceFromRect, settings.replaceFromFoc)
		c.text("→", rectF{settings.replaceFromRect.R, settings.replaceFromRect.T, settings.replaceToRect.L, settings.replaceFromRect.B}, textFont{size: 14, align: 2, middle: true}, th.subtle)
		drawEditFrame(settings.replaceToRect, settings.replaceToFoc)
		{
			pr := settings.replacePyBtnR
			open := visible(popup.hwnd) && popup.tag == ctrlReplacePinyin
			fill, border := th.control, th.controlBorder
			switch {
			case open:
				fill, border = th.hover, th.accent
			case settings.pressed == ctrlReplacePinyin && settings.hover == ctrlReplacePinyin:
				fill, border = th.pressed, th.controlHoverBorder
			case settings.hover == ctrlReplacePinyin:
				fill, border = th.hover, th.controlHoverBorder
			}
			c.fill(pr, 4, fill)
			c.stroke(pr.inset(0.5), 3.5, 1, border)
			modeLbl := "精确"
			if settings.replaceAddPinyin {
				modeLbl = "拼音"
			}
			c.text(modeLbl, rectF{pr.L + 10, pr.T, pr.R - 22, pr.B}, textFont{size: 13, middle: true}, th.text)
			c.text("\ue70d", rectF{pr.R - 22, pr.T, pr.R - 4, pr.B}, textFont{size: 10, icon: true, align: 2, middle: true}, th.subtle)
		}
		drawButton(c, settings.replaceAddBtnR, "添加", "", true, true, settings.hover == ctrlReplaceAdd, settings.pressed == ctrlReplaceAdd)

		listTitle := fmt.Sprintf("已添加规则（%d 条，点击右侧标签可切换精确/拼音匹配）", len(app.cfg.Replacements))
		c.text(listTitle, rectF{settings.replaceListR.L + 2, settings.replaceListR.T - 24, settings.replaceListR.R, settings.replaceListR.T - 4}, sectionFont, th.text)
		c.fill(settings.replaceListR, 8, th.card)
		c.stroke(settings.replaceListR.inset(0.5), 7.5, 1, th.border)

		if len(app.cfg.Replacements) == 0 {
			c.text("暂无替换规则。输入汉字或拼音（开启「拼音」可匹配同音字），点击「添加」即可生效。", settings.replaceListR.inset(16), textFont{size: 13, align: 2, middle: true}, th.subtle)
		} else {
			vis := replaceVisibleCount()
			colMid := settings.replaceListR.L + (settings.replaceListR.width()-104)/2
			for i := 0; i < vis && settings.replaceScroll+i < len(app.cfg.Replacements); i++ {
				idx := settings.replaceScroll + i
				rule := app.cfg.Replacements[idx]
				ry := settings.replaceListR.T + float32(i)*replaceRowH
				if i > 0 {
					c.line(settings.replaceListR.L+14, ry+0.5, settings.replaceListR.R-14, ry+0.5, 1, th.divider)
				}
				c.text(rule.From, rectF{settings.replaceListR.L + 14, ry, colMid - 14, ry + replaceRowH}, textFont{size: 13.5, middle: true}, th.text)
				c.text("→", rectF{colMid - 14, ry, colMid + 14, ry + replaceRowH}, textFont{size: 13, align: 2, middle: true}, th.subtle)
				toText, toCol := rule.To, th.text
				if toText == "" {
					toText, toCol = "（删除）", th.subtle
				}
				c.text(toText, rectF{colMid + 14, ry, settings.replaceListR.R - 100, ry + replaceRowH}, textFont{size: 13.5, middle: true}, toCol)
				if i < len(settings.replacePyRects) {
					pyCtrl := ctrlReplacePyBase + idx
					pr := settings.replacePyRects[i]
					pyLbl, bg, fg, border := "精确", th.control.alpha(th.control.A*0.5), th.subtle, th.border
					if rule.Pinyin {
						pyLbl, bg, fg, border = "拼音", th.accent.alpha(0.14), th.accent, th.accent.alpha(0.45)
					}
					if settings.hover == pyCtrl {
						if settings.pressed == pyCtrl {
							bg = th.itemPressed
						} else if rule.Pinyin {
							bg = th.accent.alpha(0.22)
						} else {
							bg = th.itemHover
						}
					}
					c.fill(pr, 4, bg)
					c.stroke(pr.inset(0.5), 3.5, 1, border)
					c.text(pyLbl, pr, textFont{size: 11.5, align: 2, middle: true}, fg)
				}
				if i < len(settings.replaceDelRects) {
					delCtrl := ctrlReplaceDelBase + idx
					drawButton(c, settings.replaceDelRects[i], "", "\ue74d", false, true, settings.hover == delCtrl, settings.pressed == delCtrl)
				}
			}
			// Subtle scrollbar indicator when rules overflow.
			if len(app.cfg.Replacements) > vis {
				track := rectF{settings.replaceListR.R - 5, settings.replaceListR.T + 6, settings.replaceListR.R - 2, settings.replaceListR.B - 6}
				thumbH := max(24, track.height()*float32(vis)/float32(len(app.cfg.Replacements)))
				ratio := float32(settings.replaceScroll) / float32(len(app.cfg.Replacements)-vis)
				thumbY := track.T + (track.height()-thumbH)*ratio
				c.fill(rectF{track.L, thumbY, track.R, thumbY + thumbH}, 1.5, th.subtle.alpha(0.35))
			}
		}

	case tabGeneral:
		c.text("输入法服务", rectF{settings.tipCardRect.L + 2, settings.tipTitleY, settings.tipCardRect.R, settings.tipTitleY + 20}, sectionFont, th.text)
		c.fill(settings.tipCardRect, 8, th.card)
		c.stroke(settings.tipCardRect.inset(0.5), 7.5, 1, th.border)

		dotCol := th.disabled
		switch {
		case settings.tipBusy || (settings.tipState.Installed && !settings.tipState.Current):
			dotCol = th.warn
		case settings.tipState.Current:
			dotCol = th.ok
		}
		c.circle(settings.tipCardRect.L+19, settings.tipCardRect.T+22, 4, dotCol)
		c.text(settings.tipHeadline, rectF{settings.tipCardRect.L + 29, settings.tipCardRect.T + 12, settings.tipCardRect.R - 14, settings.tipCardRect.T + 32}, textFont{size: 13.5, bold: true, middle: true}, th.text)

		detailRect := rectF{settings.tipCardRect.L + 14, settings.tipCardRect.T + 36, settings.tipCardRect.R - 14, settings.tipInstRect.T - 8}
		if settings.tipError != "" {
			c.text(settings.tipError, detailRect, textFont{size: 12, wrap: true, clipped: true}, th.danger)
		} else {
			c.text(settings.tipDetail, detailRect, textFont{size: 12.5, wrap: true, clipped: true}, th.subtle)
		}
		drawButton(c, settings.tipInstRect, settings.tipInstallLbl, "", settings.tipInstallPri, settings.tipCanInstall, settings.hover == ctrlTipInstall, settings.pressed == ctrlTipInstall)
		drawButton(c, settings.tipUninRect, "卸载", "", false, settings.tipCanUninst, settings.hover == ctrlTipUninstall, settings.pressed == ctrlTipUninstall)
	}

	// Footer status notice on the right pane.
	footerText, footerCol := "更改立即保存，从下一次听写开始生效。", th.subtle
	if settings.saveError != "" {
		footerText, footerCol = settings.saveError, th.danger
	}
	c.text(footerText, rectF{174, settings.footerY, settingsW - 20, settings.footerY + 28}, textFont{size: 12.5, middle: true}, footerCol)

	c.end()
}
