package holiday

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const sample2026JSON = `{
  "year": 2026,
  "days": [
    {"name": "春节", "date": "2026-02-15", "isOffDay": true},
    {"name": "春节", "date": "2026-02-28", "isOffDay": false},
    {"name": "国庆节", "date": "2026-10-01", "isOffDay": true}
  ]
}`

const sample2027JSON = `{
  "year": 2027,
  "days": [
    {"name": "元旦", "date": "2027-01-01", "isOffDay": true},
    {"name": "元旦", "date": "2027-01-02", "isOffDay": true},
    {"name": "春节", "date": "2027-02-06", "isOffDay": true}
  ]
}`

func TestService_Resolve_Lunar20261226AndHolidayCountdown(t *testing.T) {
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "2026.json"):
			_, _ = w.Write([]byte(sample2026JSON))
		case strings.Contains(r.URL.Path, "2027.json"):
			_, _ = w.Write([]byte(sample2027JSON))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc := NewService(dir, srv.Client())
	svc.urlTemplates = []string{srv.URL + "/%d.json"}

	loc := time.FixedZone("CST", 8*3600)
	dec26 := time.Date(2026, 12, 26, 20, 30, 0, 0, loc)
	info := svc.Resolve(context.Background(), dec26)

	if info.GanZhiYear != "丙午年" || info.Zodiac != "马" {
		t.Fatalf("unexpected GanZhi/Zodiac: %q / %q", info.GanZhiYear, info.Zodiac)
	}
	if info.LunarMonthDay != "冬月十八" {
		t.Fatalf("LunarMonthDay = %q, want 冬月十八", info.LunarMonthDay)
	}
	if info.ISOWeek != 52 || info.WeekdayCN != "星期六" {
		t.Fatalf("ISOWeek=%d WeekdayCN=%q, want 52 / 星期六", info.ISOWeek, info.WeekdayCN)
	}
	if info.BadgeText != "周六·休" || !info.IsOffDay || !info.IsHolidayBadgeRed {
		t.Fatalf("weekend badge = %+v", info)
	}
	if info.NextHolidayName != "元旦" || info.NextHolidayDays != 6 {
		t.Fatalf("NextHoliday = (%q, %d), want (元旦, 6)", info.NextHolidayName, info.NextHolidayDays)
	}

	// Verify cache files were written.
	if _, err := os.Stat(filepath.Join(dir, "holidays-2026.json")); err != nil {
		t.Fatalf("expected cached 2026 file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "holidays-2027.json")); err != nil {
		t.Fatalf("expected cached 2027 file: %v", err)
	}

	// Statutory off-day
	jan1 := time.Date(2027, 1, 1, 9, 0, 0, 0, loc)
	jan1Info := svc.Resolve(context.Background(), jan1)
	if jan1Info.BadgeText != "元旦·休" || !jan1Info.IsOffDay || !jan1Info.IsHolidayBadgeRed {
		t.Fatalf("jan1 badge = %+v", jan1Info)
	}
	// On 元旦, next holiday should advance to 春节
	if jan1Info.NextHolidayName != "春节" {
		t.Fatalf("jan1 NextHolidayName = %q, want 春节", jan1Info.NextHolidayName)
	}

	// Workday adjustment on Saturday 2026-02-28 (isOffDay=false)
	feb28 := time.Date(2026, 2, 28, 9, 0, 0, 0, loc)
	feb28Info := svc.Resolve(context.Background(), feb28)
	if feb28Info.BadgeText != "春节·班" || feb28Info.IsOffDay || feb28Info.IsHolidayBadgeRed {
		t.Fatalf("feb28 workday adjustment = %+v", feb28Info)
	}
}

func TestService_OfflineFallbackAndCache(t *testing.T) {
	// Review Focus #3: unreachable network with no cache falls back cleanly.
	dir := t.TempDir()
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream down", http.StatusBadGateway)
	}))
	defer failSrv.Close()

	svc := NewService(dir, failSrv.Client())
	svc.urlTemplates = []string{failSrv.URL + "/%d.json"}

	loc := time.FixedZone("CST", 8*3600)
	mon := time.Date(2026, 12, 28, 10, 0, 0, 0, loc)
	info := svc.Resolve(context.Background(), mon)
	if info.BadgeText != "工作日" || info.IsOffDay || info.IsHolidayBadgeRed {
		t.Fatalf("offline weekday fallback = %+v", info)
	}
	if info.NextHolidayName != "" || info.NextHolidayDays != 0 {
		t.Fatalf("expected no countdown when offline without cache, got %q %d", info.NextHolidayName, info.NextHolidayDays)
	}

	// Now place a local cache file and verify offline resolution uses it without network.
	if err := os.WriteFile(filepath.Join(dir, "holidays-2027.json"), []byte(sample2027JSON), 0644); err != nil {
		t.Fatal(err)
	}
	svc2 := NewService(dir, failSrv.Client())
	svc2.urlTemplates = []string{failSrv.URL + "/%d.json"}
	jan1 := time.Date(2027, 1, 1, 8, 0, 0, 0, loc)
	cached := svc2.Resolve(context.Background(), jan1)
	if cached.BadgeText != "元旦·休" || !cached.IsOffDay || !cached.IsHolidayBadgeRed {
		t.Fatalf("cached offline jan1 = %+v", cached)
	}
}
