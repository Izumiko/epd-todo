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
// the stock calendar's top header and red/black status strip.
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
	if faceBig, err := fonts.Face(22, true); err == nil {
		drawText(img, faceBig, 8, 26, dateTitle, paletteRed)
	}
	if faceSmall, err := fonts.Face(11, false); err == nil {
		drawText(img, faceSmall, 10, 44, subDate, paletteBlack)
	}

	// Middle block: GanZhi + Zodiac + SolarTerm, Lunar month/day + ISO week
	lunarTop := fmt.Sprintf("%s [%s]", in.Day.GanZhiYear, in.Day.Zodiac)
	if in.Day.SolarTerm != "" {
		lunarTop += " " + in.Day.SolarTerm
	}
	lunarBot := fmt.Sprintf("%s [%d周]", in.Day.LunarMonthDay, in.Day.ISOWeek)
	midX := width/2 - 60
	if faceMid, err := fonts.Face(12, false); err == nil {
		drawText(img, faceMid, midX, 22, lunarTop, paletteBlack)
		drawText(img, faceMid, midX, 43, lunarBot, paletteBlack)
	}

	// Right block: optional battery voltage + icon, and device name
	devName := strings.TrimSpace(in.DeviceName)
	if devName == "" {
		devName = "EPD_TODO"
	}
	if faceRight, err := fonts.Face(11, false); err == nil {
		if in.BatteryMv > 0 {
			voltText := fmt.Sprintf("%.2fV", float64(in.BatteryMv)/1000.0)
			battW := 24
			voltW := measureText(faceRight, voltText)
			battX := width - 8 - battW
			drawText(img, faceRight, battX-voltW-4, 22, voltText, paletteBlack)
			drawBatteryIcon(img, battX, 13, battW, 10, in.BatteryPct)
			devW := measureText(faceRight, devName)
			drawText(img, faceRight, width-8-devW, 43, devName, paletteBlack)
		} else {
			devW := measureText(faceRight, devName)
			drawText(img, faceRight, width-8-devW, 33, devName, paletteBlack)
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
	stripY := 52
	stripH := 22
	leftX := 6
	leftW := 92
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
	if faceBold, err := fonts.Face(12, true); err == nil {
		bw := measureText(faceBold, badge)
		tx := leftX + max(2, (leftW-bw)/2)
		drawText(img, faceBold, tx, stripY+15, badge, paletteWhite)
	}

	if faceStrip, err := fonts.Face(11, false); err == nil {
		summary := fmt.Sprintf("待办 %d 项", in.TotalOpenCount)
		if in.Day.NextHolidayName != "" && in.Day.NextHolidayDays > 0 {
			summary += fmt.Sprintf(" · 距%s %d天", in.Day.NextHolidayName, in.Day.NextHolidayDays)
		}
		drawText(img, faceStrip, rightX+8, stripY+15, summary, paletteWhite)

		if !in.UpdatedAt.IsZero() {
			ts := in.UpdatedAt.Format("15:04")
			tsW := measureText(faceStrip, ts)
			drawText(img, faceStrip, rightEnd-6-tsW, stripY+15, ts, paletteWhite)
		}
	}
}

func drawTodoBody(img *image.RGBA, fonts *FontSet, in RenderInput, width, height int) {
	bodyTop := 78
	bodyBottom := height - 4
	availH := bodyBottom - bodyTop
	if availH <= 0 {
		return
	}

	maxRows := in.MaxTasks
	if maxRows <= 0 {
		maxRows = 8
	}
	for maxRows > 1 && availH/maxRows < 24 {
		maxRows--
	}

	faceRow, err := fonts.Face(12, false)
	if err != nil {
		return
	}
	faceBold, _ := fonts.Face(12, true)
	if faceBold == nil {
		faceBold = faceRow
	}
	faceMeta, _ := fonts.Face(11, false)
	if faceMeta == nil {
		faceMeta = faceRow
	}

	if len(in.Tasks) == 0 {
		if faceEmpty, err := fonts.Face(14, false); err == nil {
			msg := "暂无待办事项"
			mw := measureText(faceEmpty, msg)
			drawText(img, faceEmpty, (width-mw)/2, bodyTop+availH/2+4, msg, paletteBlack)
		}
		return
	}

	count := min(len(in.Tasks), maxRows)
	rowH := availH / maxRows
	if rowH > 30 {
		rowH = 30
	}

	for i := 0; i < count; i++ {
		task := in.Tasks[i]
		rowTop := bodyTop + i*rowH
		baseline := rowTop + rowH/2 + 4

		dueLabel, dueUrgent := vikunja.FormatDueLabel(task.DueDate, task.HasDueDate, in.Day.Date)
		prioLabel, prioHighlight := vikunja.FormatPriority(task.Priority)
		rowUrgent := dueUrgent || task.Priority >= 3

		mainColor := paletteBlack
		if rowUrgent {
			mainColor = paletteRed
		}

		// Draw crisp 10x10 checkbox
		cbY := rowTop + (rowH-10)/2
		drawCheckbox(img, 8, cbY, 10, mainColor)

		x := 23
		if task.ProjectName != "" {
			projTag := "[" + task.ProjectName + "]"
			drawText(img, faceMeta, x, baseline, projTag, mainColor)
			x += measureText(faceMeta, projTag) + 4
		}

		if prioLabel != "" {
			prioCol := mainColor
			if prioHighlight {
				prioCol = paletteRed
			}
			drawText(img, faceBold, x, baseline, prioLabel, prioCol)
			x += measureText(faceBold, prioLabel) + 4
		}

		rightEdge := width - 8
		titleMaxX := rightEdge
		if dueLabel != "" {
			dueW := measureText(faceMeta, dueLabel)
			dueX := rightEdge - dueW
			dueCol := paletteBlack
			if dueUrgent {
				dueCol = paletteRed
			}
			drawText(img, faceMeta, dueX, baseline, dueLabel, dueCol)
			titleMaxX = dueX - 6
		}

		availTitleW := titleMaxX - x
		if availTitleW > 12 {
			title := truncateText(faceRow, task.Title, availTitleW)
			drawText(img, faceRow, x, baseline, title, mainColor)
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

func truncateText(face font.Face, s string, maxW int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if measureText(face, s) <= maxW {
		return s
	}
	runes := []rune(s)
	const ell = "..."
	ellW := measureText(face, ell)
	if maxW <= ellW {
		return ""
	}
	for len(runes) > 0 {
		cand := string(runes) + ell
		if measureText(face, cand) <= maxW {
			return cand
		}
		runes = runes[:len(runes)-1]
	}
	return ell
}

func measureText(face font.Face, s string) int {
	return font.MeasureString(face, s).Ceil()
}

func drawText(img *image.RGBA, face font.Face, x, y int, s string, c color.RGBA) {
	d := &font.Drawer{
		Dst:  img,
		Src:  image.NewUniform(c),
		Face: face,
		Dot:  fixed.P(x, y),
	}
	d.DrawString(s)
}

func fillRect(img *image.RGBA, x0, y0, x1, y1 int, c color.RGBA) {
	r := image.Rect(x0, y0, x1, y1).Intersect(img.Bounds())
	if r.Empty() {
		return
	}
	draw.Draw(img, r, image.NewUniform(c), image.Point{}, draw.Src)
}
