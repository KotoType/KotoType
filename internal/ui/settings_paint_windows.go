package ui

import (
	"math"

	"github.com/KotoType/KotoType/internal/config"
	"github.com/KotoType/KotoType/internal/desktop"
)

// computeSettingsLayout lays out every card and control in 96-DPI DIPs.
func computeSettingsLayout() {
	const (
		marginX  = 20
		leftW    = 404
		colGap   = 16
		rightX   = marginX + leftW + colGap
		rightW   = settingsW - marginX - rightX
		rowH     = 38
		titleH   = 20
		titleGap = 4
		cardGap  = 10
	)

	settings.cards = settings.cards[:0]
	y := float32(16)
	for i := 0; i < len(settings.form); {
		title := settings.form[i].section
		start := i
		i++
		for i < len(settings.form) && settings.form[i].section == "" {
			i++
		}
		count := i - start
		cardTop := y + titleH + titleGap
		cardBottom := cardTop + float32(count)*rowH
		settings.cards = append(settings.cards, cardGroup{
			title:  title,
			titleY: y,
			rect:   rectF{marginX, cardTop, marginX + leftW, cardBottom},
			first:  start,
			count:  count,
		})
		for j := 0; j < count; j++ {
			idx := start + j
			ry := cardTop + float32(j)*rowH
			settings.rows[idx].rowRect = rectF{marginX, ry, marginX + leftW, ry + rowH}
			switch {
			case idx == 0:
				const refreshW, gap = 30, 6
				settings.provRefreshRect = rectF{marginX + leftW - 14 - refreshW, ry + 5, marginX + leftW - 14, ry + rowH - 5}
				settings.rows[idx].box = rectF{marginX + 132, ry + 5, settings.provRefreshRect.L - gap, ry + rowH - 5}
			case settings.form[idx].kind == fieldToggle:
				settings.rows[idx].box = rectF{marginX + leftW - 96, ry + 5, marginX + leftW - 14, ry + rowH - 5}
			case settings.form[idx].kind == fieldNumber:
				settings.rows[idx].box = rectF{marginX + 132, ry + 5, marginX + 132 + 76, ry + rowH - 5}
			default:
				settings.rows[idx].box = rectF{marginX + 132, ry + 5, marginX + leftW - 14, ry + rowH - 5}
			}
		}
		y = cardBottom + cardGap
	}
	leftBottom := y - cardGap

	// Append the config-location row to the last ("常规") card.
	if n := len(settings.cards); n > 0 {
		ry := settings.cards[n-1].rect.B
		settings.cards[n-1].rect.B += rowH
		settings.cfgRowRect = rectF{marginX, ry, marginX + leftW, ry + rowH}
		const dirBtnW, gap = 88, 6
		settings.cfgDirRect = rectF{marginX + leftW - 14 - dirBtnW, ry + 5, marginX + leftW - 14, ry + rowH - 5}
		settings.cfgLocRect = rectF{marginX + 132, ry + 5, settings.cfgDirRect.L - gap, ry + rowH - 5}
		leftBottom = settings.cards[n-1].rect.B
	}

	// Right column: compact text service card on top, live test card filling
	// the remaining height down to leftBottom.
	settings.tipTitleY = 16
	const tipCardBottom = float32(172)
	settings.tipCardRect = rectF{rightX, settings.tipTitleY + titleH + titleGap, rightX + rightW, tipCardBottom}
	settings.tipInstRect = rectF{rightX + 14, tipCardBottom - 44, rightX + 122, tipCardBottom - 12}
	settings.tipUninRect = rectF{rightX + 130, tipCardBottom - 44, rightX + 226, tipCardBottom - 12}

	settings.testTitleY = tipCardBottom + cardGap
	testTop := settings.testTitleY + titleH + titleGap
	settings.testCardR = rectF{rightX, testTop, rightX + rightW, leftBottom}
	settings.testBtnRect = rectF{rightX + 14, testTop + 14, rightX + 124, testTop + 46}
	settings.testStatR = rectF{rightX + 134, testTop + 11, rightX + rightW - 14, testTop + 49}
	settings.testLvlRect = rectF{rightX + 14, testTop + 58, rightX + rightW - 14, testTop + 64}
	settings.testBoxRect = rectF{rightX + 14, testTop + 76, rightX + rightW - 14, leftBottom - 14}

	settings.footerY = leftBottom + 12
	aboutLabel := "关于 KotoType " + app.opts.Version
	aboutW, _ := measureText(aboutLabel, textFont{size: 12.5, middle: true}, 400)
	aboutBtnW := float32(math.Ceil(float64(aboutW))) + 34
	settings.aboutRect = rectF{settingsW - marginX - aboutBtnW, settings.footerY, settingsW - marginX, settings.footerY + 32}

	settings.height = settings.footerY + 32 + 14
}

func settingsHit(xPx, yPx int32) int {
	x, y := settings.canvas.pixels(xPx), settings.canvas.pixels(yPx)
	for i := range settings.rows {
		if !settings.form[i].kind.isEdit() && settings.rows[i].enabled && settings.rows[i].box.contains(x, y) {
			return i
		}
	}
	switch {
	case app.opts.Providers != nil && settings.provRefreshRect.contains(x, y):
		return ctrlRefreshProviders
	case settings.cfgLocRect.contains(x, y):
		return ctrlCfgLoc
	case settings.cfgDirRect.contains(x, y):
		return ctrlCfgDir
	case settings.tipCanInstall && settings.tipInstRect.contains(x, y):
		return ctrlTipInstall
	case settings.tipCanUninst && settings.tipUninRect.contains(x, y):
		return ctrlTipUninstall
	case settings.testBtnRect.contains(x, y):
		return ctrlTest
	case settings.aboutRect.contains(x, y):
		return ctrlAbout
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

	// Left column: grouped setting cards.
	for gi, g := range settings.cards {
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

		// Config location selector + open-folder button at the bottom of the last card.
		if gi == len(settings.cards)-1 {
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

	// Right top card: TSF text service status and actions.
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

	// Right bottom card: live recognition test.
	c.text("实时测试", rectF{settings.testCardR.L + 2, settings.testTitleY, settings.testCardR.R, settings.testTitleY + 20}, sectionFont, th.text)
	c.fill(settings.testCardR, 8, th.card)
	c.stroke(settings.testCardR.inset(0.5), 7.5, 1, th.border)

	testLbl, testIcon := "开始测试", "\ue720"
	if settings.testRunning {
		testLbl, testIcon = "停止测试", "\ue71a"
	}
	drawButton(c, settings.testBtnRect, testLbl, testIcon, true, true, settings.hover == ctrlTest, settings.pressed == ctrlTest)
	c.text(settings.testStatus, settings.testStatR, textFont{size: 12, wrap: true, clipped: true}, th.subtle)

	// Smooth rounded audio level bar.
	c.fill(settings.testLvlRect, 3, th.divider)
	if lvl := float32(max(0, min(settings.testLevel, 1))); lvl > 0.01 {
		fillW := max(6, settings.testLvlRect.width()*lvl)
		c.fill(rectF{settings.testLvlRect.L, settings.testLvlRect.T, settings.testLvlRect.L + fillW, settings.testLvlRect.B}, 3, th.accent)
	}

	// Rounded frame around the native editable test EDIT control.
	editBg, _, _ := testEditColors()
	c.fill(settings.testBoxRect, 6, editBg)
	if settings.testEditFocused {
		c.stroke(settings.testBoxRect.inset(0.75), 5.5, 1.5, th.accent)
	} else {
		c.stroke(settings.testBoxRect.inset(0.5), 5.5, 1, th.controlBorder)
	}

	// Footer: save/load error or normal note on the left, dynamically sized About link on the right.
	footerText, footerCol := "更改立即保存，从下一次听写开始生效。", th.subtle
	if settings.saveError != "" {
		footerText, footerCol = settings.saveError, th.danger
	}
	c.text(footerText, rectF{20, settings.footerY, settings.aboutRect.L - 12, settings.footerY + 32}, textFont{size: 12.5, middle: true}, footerCol)
	if settings.hover == ctrlAbout {
		bg := th.itemHover
		if settings.pressed == ctrlAbout {
			bg = th.itemPressed
		}
		c.fill(settings.aboutRect, 4, bg)
	}
	c.text("\ue946", rectF{settings.aboutRect.L + 8, settings.aboutRect.T, settings.aboutRect.L + 24, settings.aboutRect.B}, textFont{size: 13, icon: true, align: 2, middle: true}, th.accent)
	c.text("关于 KotoType "+app.opts.Version, rectF{settings.aboutRect.L + 26, settings.aboutRect.T, settings.aboutRect.R - 8, settings.aboutRect.B}, textFont{size: 12.5, middle: true}, th.accent)

	c.end()
}
