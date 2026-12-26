package render

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"strings"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"

	"epd-todo/internal/holiday"
	"epd-todo/internal/vikunja"
)

// RenderInput supplies all state needed to draw the 400x300 calendar-header + Todo canvas.
type RenderInput struct {
	Day            holiday.DayInfo
	DeviceName     string
	BatteryMv      int
	BatteryPct     int
	Tasks          []vikunja.Task
	TotalOpenCount int
	MaxTasks       int
	UpdatedAt      time.Time
}

// RenderTodoCanvas renders the 400x300 (or custom WxH) e-ink Todo board preserving
// the stock calendar's top header and red/black status strip with crisp 1-bit text.
func RenderTodoCanvas(fonts *FontSet, in RenderInput, width, height int) *image.RGBA {
	if width <= 0 {
		width = 400
	}
	if height <= 0 {
		height = 300
	}
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	fillRect(img, 0, 0, width, height, paletteWhite)

	drawHeader(img, fonts, in, width)
	drawStatusStrip(img, fonts, in, width)
	drawTodoBody(img, fonts, in, width, height)
	return img
}

func drawHeader(img *image.RGBA, fonts *FontSet, in RenderInput, width int) {
	// Left block: large MM月DD日 (red) + YYYY年 星期X (black)
	dateTitle := fmt.Sprintf("%d月%d日", in.Day.Month, in.Day.Day)
	subDate := fmt.Sprintf("%d年 %s", in.Day.Year, in.Day.WeekdayCN)
	if styleHero, err := fonts.Style(RoleHero); err == nil {
		drawStyledText(img, styleHero, 8, 26, dateTitle, paletteRed)
	}
	styleMeta, metaErr := fonts.Style(RoleMeta)
	if metaErr == nil {
		drawStyledText(img, styleMeta, 10, 46, subDate, paletteBlack)
	}

	// Middle block: GanZhi + Zodiac + SolarTerm, Lunar month/day + ISO week
	lunarTop := fmt.Sprintf("%s [%s]", in.Day.GanZhiYear, in.Day.Zodiac)
	if in.Day.SolarTerm != "" {
		lunarTop += " " + in.Day.SolarTerm
	}
	lunarBot := fmt.Sprintf("%s [%d周]", in.Day.LunarMonthDay, in.Day.ISOWeek)
	midX := width/2 - 64
	if styleBody, err := fonts.Style(RoleBody); err == nil {
		drawStyledText(img, styleBody, midX, 22, lunarTop, paletteBlack)
		drawStyledText(img, styleBody, midX, 45, lunarBot, paletteBlack)
	}

	// Right block: optional battery voltage + icon, and device name
	devName := strings.TrimSpace(in.DeviceName)
	if devName == "" {
		devName = "EPD_TODO"
	}
	if metaErr == nil {
		if in.BatteryMv > 0 {
			voltText := fmt.Sprintf("%.2fV", float64(in.BatteryMv)/1000.0)
			battW := 24
			voltW := measureStyledText(styleMeta, voltText)
			battX := width - 8 - battW
			drawStyledText(img, styleMeta, battX-voltW-4, 22, voltText, paletteBlack)
			drawBatteryIcon(img, battX, 12, battW, 10, in.BatteryPct)
			devW := measureStyledText(styleMeta, devName)
			drawStyledText(img, styleMeta, width-8-devW, 45, devName, paletteBlack)
		} else {
			devW := measureStyledText(styleMeta, devName)
			drawStyledText(img, styleMeta, width-8-devW, 34, devName, paletteBlack)
		}
	}
}

func drawBatteryIcon(img *image.RGBA, x, y, w, h, pct int) {
	bodyW := w - 2
	// Outline
	fillRect(img, x, y, x+bodyW, y+1, paletteBlack)
	fillRect(img, x, y+h-1, x+bodyW, y+h, paletteBlack)
	fillRect(img, x, y, x+1, y+h, paletteBlack)
	fillRect(img, x+bodyW-1, y, x+bodyW, y+h, paletteBlack)
	// Positive terminal nub
	fillRect(img, x+bodyW, y+3, x+w, y+h-3, paletteBlack)

	if pct < 0 {
		pct = 0
	}
	if pct > 100 {
		pct = 100
	}
	innerMaxW := bodyW - 4
	fillW := (innerMaxW * pct) / 100
	if pct > 0 && fillW == 0 {
		fillW = 1
	}
	fillColor := paletteBlack
	if pct <= 15 {
		fillColor = paletteRed
	}
	if fillW > 0 {
		fillRect(img, x+2, y+2, x+2+fillW, y+h-2, fillColor)
	}
}

func drawStatusStrip(img *image.RGBA, fonts *FontSet, in RenderInput, width int) {
	stripY := 54
	stripH := 24
	leftX := 6
	leftW := 96
	rightX := leftX + leftW + 2
	rightEnd := width - 6

	leftBg := paletteBlack
	if in.Day.IsHolidayBadgeRed {
		leftBg = paletteRed
	}
	fillRect(img, leftX, stripY, leftX+leftW, stripY+stripH, leftBg)
	fillRect(img, rightX, stripY, rightEnd, stripY+stripH, paletteBlack)

	badge := in.Day.BadgeText
	if badge == "" {
		badge = "工作日"
	}
	if styleBadge, err := fonts.Style(RoleBadge); err == nil {
		bw := measureStyledText(styleBadge, badge)
		tx := leftX + max(2, (leftW-bw)/2)
		by := centerBaseline(stripY, stripH, styleBadge.Face)
		drawStyledText(img, styleBadge, tx, by, badge, paletteWhite)
	}

	stripRole := RoleMeta
	if !fonts.IsPixel() {
		// Use bold weight on black background in vector mode so white strokes stay solid.
		stripRole = RoleMetaBold
	}
	if styleStrip, err := fonts.Style(stripRole); err == nil {
		by := centerBaseline(stripY, stripH, styleStrip.Face)
		summary := fmt.Sprintf("待办 %d 项", in.TotalOpenCount)
		if in.Day.NextHolidayName != "" && in.Day.NextHolidayDays > 0 {
			summary += fmt.Sprintf(" · 距%s %d天", in.Day.NextHolidayName, in.Day.NextHolidayDays)
		}

		maxSummaryW := rightEnd - (rightX + 8) - 6
		if !in.UpdatedAt.IsZero() {
			ts := in.UpdatedAt.Format("15:04")
			tsW := measureStyledText(styleStrip, ts)
			drawStyledText(img, styleStrip, rightEnd-6-tsW, by, ts, paletteWhite)
			maxSummaryW -= tsW + 8
		}
		if maxSummaryW > 12 {
			summary = truncateStyledText(styleStrip, summary, maxSummaryW)
			drawStyledText(img, styleStrip, rightX+8, by, summary, paletteWhite)
		}
	}
}

func drawTodoBody(img *image.RGBA, fonts *FontSet, in RenderInput, width, height int) {
	bodyTop := 82
	bodyBottom := height - 4
	availH := bodyBottom - bodyTop
	if availH <= 0 {
		return
	}

	maxRows := in.MaxTasks
	if maxRows <= 0 {
		maxRows = 8
	}
	for maxRows > 1 && availH/maxRows < 25 {
		maxRows--
	}

	styleBody, err := fonts.Style(RoleBody)
	if err != nil {
		return
	}
	styleMeta, err := fonts.Style(RoleMeta)
	if err != nil {
		styleMeta = styleBody
	}
	styleMetaBold, err := fonts.Style(RoleMetaBold)
	if err != nil {
		styleMetaBold = styleMeta
	}

	if len(in.Tasks) == 0 {
		msg := "暂无待办事项"
		mw := measureStyledText(styleBody, msg)
		by := centerBaseline(bodyTop, availH, styleBody.Face)
		drawStyledText(img, styleBody, (width-mw)/2, by, msg, paletteBlack)
		return
	}

	count := min(len(in.Tasks), maxRows)
	rowH := availH / maxRows
	if rowH > 32 {
		rowH = 32
	}

	baseBody := centerBaseline(0, rowH, styleBody.Face)
	baseMeta := centerBaseline(0, rowH, styleMeta.Face)
	baseMetaBold := centerBaseline(0, rowH, styleMetaBold.Face)

	for i := 0; i < count; i++ {
		task := in.Tasks[i]
		rowTop := bodyTop + i*rowH

		dueLabel, dueUrgent := vikunja.FormatDueLabel(task.DueDate, task.HasDueDate, in.Day.Date)
		prioLabel, prioHighlight := vikunja.FormatPriority(task.Priority)
		rowUrgent := dueUrgent || task.Priority >= 3

		mainColor := paletteBlack
		if rowUrgent {
			mainColor = paletteRed
		}

		// Draw crisp 12x12 checkbox
		cbY := rowTop + (rowH-12)/2
		drawCheckbox(img, 8, cbY, 12, mainColor)

		x := 25
		if task.ProjectName != "" {
			projTag := "[" + task.ProjectName + "]"
			drawStyledText(img, styleMeta, x, rowTop+baseMeta, projTag, mainColor)
			x += measureStyledText(styleMeta, projTag) + 4
		}

		if prioLabel != "" {
			prioCol := mainColor
			if prioHighlight {
				prioCol = paletteRed
			}
			drawStyledText(img, styleMetaBold, x, rowTop+baseMetaBold, prioLabel, prioCol)
			x += measureStyledText(styleMetaBold, prioLabel) + 4
		}

		rightEdge := width - 8
		titleMaxX := rightEdge
		if dueLabel != "" {
			dueW := measureStyledText(styleMeta, dueLabel)
			dueX := rightEdge - dueW
			dueCol := paletteBlack
			if dueUrgent {
				dueCol = paletteRed
			}
			drawStyledText(img, styleMeta, dueX, rowTop+baseMeta, dueLabel, dueCol)
			titleMaxX = dueX - 6
		}

		availTitleW := titleMaxX - x
		if availTitleW > 12 {
			title := truncateStyledText(styleBody, task.Title, availTitleW)
			drawStyledText(img, styleBody, x, rowTop+baseBody, title, mainColor)
		}

		// Dotted separator below row (skip on very last edge)
		if i < maxRows-1 {
			sepY := rowTop + rowH - 1
			for dx := 8; dx < width-8; dx += 3 {
				img.SetRGBA(dx, sepY, paletteBlack)
			}
		}
	}
}

func drawCheckbox(img *image.RGBA, x, y, size int, c color.RGBA) {
	fillRect(img, x, y, x+size, y+1, c)
	fillRect(img, x, y+size-1, x+size, y+size, c)
	fillRect(img, x, y, x+1, y+size, c)
	fillRect(img, x+size-1, y, x+size, y+size, c)
}

func centerBaseline(top, height int, face font.Face) int {
	m := face.Metrics()
	ascent := m.Ascent.Round()
	descent := m.Descent.Round()
	return top + (height+ascent-descent)/2
}

func truncateStyledText(style FontStyle, s string, maxW int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if measureStyledText(style, s) <= maxW {
		return s
	}
	runes := []rune(s)
	const ell = "..."
	ellW := measureStyledText(style, ell)
	if maxW <= ellW {
		return ""
	}
	for len(runes) > 0 {
		cand := string(runes) + ell
		if measureStyledText(style, cand) <= maxW {
			return cand
		}
		runes = runes[:len(runes)-1]
	}
	return ell
}

func measureStyledText(style FontStyle, s string) int {
	if s == "" || style.Face == nil {
		return 0
	}
	w := font.MeasureString(style.Face, s).Ceil()
	if style.FauxBold {
		w++
	}
	return w
}

// drawStyledText rasterizes s onto an alpha mask and stamps exact 1-bit pixels
// at threshold >= style.Threshold so text never loses strokes or gains blurry fringes.
func drawStyledText(img *image.RGBA, style FontStyle, x, y int, s string, c color.RGBA) {
	if s == "" || style.Face == nil {
		return
	}
	bounds, _ := font.BoundString(style.Face, s)
	minX := bounds.Min.X.Floor() - 1
	minY := bounds.Min.Y.Floor() - 1
	maxX := bounds.Max.X.Ceil() + 2
	maxY := bounds.Max.Y.Ceil() + 1
	if maxX <= minX || maxY <= minY {
		return
	}

	mask := image.NewAlpha(image.Rect(minX, minY, maxX, maxY))
	d := &font.Drawer{
		Dst:  mask,
		Src:  image.Opaque,
		Face: style.Face,
		Dot:  fixed.P(0, 0),
	}
	d.DrawString(s)
	if style.FauxBold {
		d.Dot = fixed.P(1, 0)
		d.DrawString(s)
	}

	imgBounds := img.Bounds()
	for my := minY; my < maxY; my++ {
		py := y + my
		if py < imgBounds.Min.Y || py >= imgBounds.Max.Y {
			continue
		}
		for mx := minX; mx < maxX; mx++ {
			if mask.AlphaAt(mx, my).A < style.Threshold {
				continue
			}
			px := x + mx
			if px >= imgBounds.Min.X && px < imgBounds.Max.X {
				img.SetRGBA(px, py, c)
			}
		}
	}
}

func fillRect(img *image.RGBA, x0, y0, x1, y1 int, c color.RGBA) {
	r := image.Rect(x0, y0, x1, y1).Intersect(img.Bounds())
	if r.Empty() {
		return
	}
	draw.Draw(img, r, image.NewUniform(c), image.Point{}, draw.Src)
}
