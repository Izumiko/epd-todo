package render

import (
	"image/color"
	"testing"
	"time"

	"epd-todo/internal/holiday"
	"epd-todo/internal/vikunja"
)

func TestRenderTodoCanvas_LayoutAndBatteryVariants(t *testing.T) {
	fonts, err := LoadFonts("")
	if err != nil {
		t.Fatalf("LoadFonts err: %v", err)
	}

	loc := time.FixedZone("CST", 8*3600)
	day := holiday.DayInfo{
		Date:              time.Date(2026, 12, 26, 0, 0, 0, 0, loc),
		Year:              2026,
		Month:             12,
		Day:               26,
		WeekdayCN:         "星期六",
		ISOWeek:           52,
		GanZhiYear:        "丙午年",
		Zodiac:            "马",
		LunarMonthDay:     "冬月十八",
		BadgeText:         "周六·休",
		IsOffDay:          true,
		IsHolidayBadgeRed: true,
		NextHolidayName:   "元旦",
		NextHolidayDays:   6,
	}

	tasks := []vikunja.Task{
		{ID: 1, Title: "review新增的两类测试方法以及非常长的任务名称需要自动截断防止重叠", Priority: 2, DueDate: day.Date.AddDate(0, 0, -16), HasDueDate: true, ProjectName: "工作"},
		{ID: 2, Title: "硬件模拟器搭建", Priority: 3, DueDate: day.Date, HasDueDate: true, ProjectName: "工作"},
		{ID: 3, Title: "V11重构", Priority: 1, DueDate: day.Date.AddDate(0, 0, 19), HasDueDate: true, ProjectName: "工作"},
		{ID: 4, Title: "保障居住房", Priority: 2, HasDueDate: false, ProjectName: "任务"},
		{ID: 5, Title: "任务5", Priority: 0, HasDueDate: false, ProjectName: "兼职"},
		{ID: 6, Title: "任务6", Priority: 0, HasDueDate: false, ProjectName: "兼职"},
		{ID: 7, Title: "任务7", Priority: 0, HasDueDate: false, ProjectName: "兼职"},
		{ID: 8, Title: "任务8", Priority: 0, HasDueDate: false, ProjectName: "兼职"},
		{ID: 9, Title: "超出上限不应崩溃", Priority: 0, HasDueDate: false, ProjectName: "兼职"},
	}

	withBatt := RenderTodoCanvas(fonts, RenderInput{
		Day:            day,
		DeviceName:     "NRF_EPD_9D05",
		BatteryMv:      3200,
		BatteryPct:     100,
		Tasks:          tasks,
		TotalOpenCount: len(tasks),
		MaxTasks:       8,
		UpdatedAt:      time.Date(2026, 12, 26, 20, 30, 0, 0, loc),
	}, 400, 300)

	for y := 0; y < 300; y++ {
		for x := 0; x < 400; x++ {
			px := withBatt.RGBAAt(x, y)
			if px != paletteWhite && px != paletteBlack && px != paletteRed {
				t.Fatalf("RenderTodoCanvas emitted non-palette pixel %+v at (%d,%d)", px, x, y)
			}
		}
	}

	quant := ProcessImage(withBatt, TuneOptions{
		Width:     400,
		Height:    300,
		ColorMode: ColorModeBWR,
		Dither:    "none",
		Strength:  1.0,
		Brightness: 1.0,
		Contrast:  1.0,
	})

	if quant.Bounds().Dx() != 400 || quant.Bounds().Dy() != 300 {
		t.Fatalf("unexpected bounds: %v", quant.Bounds())
	}

	var sawWhite, sawBlack, sawRed bool
	for y := 0; y < 300; y++ {
		for x := 0; x < 400; x++ {
			switch quant.RGBAAt(x, y) {
			case color.RGBA{R: 255, G: 255, B: 255, A: 255}:
				sawWhite = true
			case color.RGBA{R: 0, G: 0, B: 0, A: 255}:
				sawBlack = true
			case color.RGBA{R: 255, G: 0, B: 0, A: 255}:
				sawRed = true
			}
		}
	}
	if !sawWhite || !sawBlack || !sawRed {
		t.Fatalf("missing color ink in rendered canvas: white=%v black=%v red=%v", sawWhite, sawBlack, sawRed)
	}

	// Render without battery voltage and confirm top-right pixels differ cleanly
	noBatt := RenderTodoCanvas(fonts, RenderInput{
		Day:            day,
		DeviceName:     "NRF_EPD_9D05",
		BatteryMv:      0,
		Tasks:          nil,
		TotalOpenCount: 0,
		MaxTasks:       8,
		UpdatedAt:      time.Date(2026, 12, 26, 20, 30, 0, 0, loc),
	}, 400, 300)

	topRightDiff := false
	for y := 10; y < 30; y++ {
		for x := 320; x < 395; x++ {
			if withBatt.RGBAAt(x, y) != noBatt.RGBAAt(x, y) {
				topRightDiff = true
				break
			}
		}
	}
	if !topRightDiff {
		t.Fatalf("expected top-right header to differ when BatteryMv=3200 vs 0")
	}
}
