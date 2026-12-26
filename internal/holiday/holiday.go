package holiday

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/6tail/lunar-go/calendar"
)

var defaultURLTemplates = []string{
	"https://fastly.jsdelivr.net/gh/NateScarlet/holiday-cn@master/%d.json",
	"https://raw.githubusercontent.com/NateScarlet/holiday-cn/master/%d.json",
}

// DayInfo summarizes Gregorian, lunar, statutory holiday, and next-holiday data for one day.
type DayInfo struct {
	Date              time.Time
	Year              int
	Month             int
	Day               int
	WeekdayCN         string
	ISOWeek           int
	GanZhiYear        string
	Zodiac            string
	LunarMonthDay     string
	SolarTerm         string
	BadgeText         string
	IsOffDay          bool
	IsHolidayBadgeRed bool
	NextHolidayName   string
	NextHolidayDays   int
}

type holidayEntry struct {
	Name     string `json:"name"`
	Date     string `json:"date"`
	IsOffDay bool   `json:"isOffDay"`
}

type holidayFile struct {
	Year int            `json:"year"`
	Days []holidayEntry `json:"days"`
}

// Service computes lunar calendar metadata and syncs Chinese statutory holiday JSONs.
type Service struct {
	cacheDir     string
	httpClient   *http.Client
	clientFn     func() *http.Client
	urlTemplates []string

	mu            sync.RWMutex
	years         map[int]map[string]holidayEntry
	sortedOffDays map[int][]parsedOffDay
	lastAttempt   map[int]time.Time
}

type parsedOffDay struct {
	Date time.Time
	Name string
}

// NewService creates a holiday Service caching annual JSON files under cacheDir.
func NewService(cacheDir string, httpClient *http.Client) *Service {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	return &Service{
		cacheDir:      cacheDir,
		httpClient:    httpClient,
		urlTemplates:  append([]string(nil), defaultURLTemplates...),
		years:         make(map[int]map[string]holidayEntry),
		sortedOffDays: make(map[int][]parsedOffDay),
		lastAttempt:   make(map[int]time.Time),
	}
}

// SetClientProvider overrides the HTTP client dynamically (e.g. to follow proxy changes).
func (s *Service) SetClientProvider(fn func() *http.Client) {
	s.mu.Lock()
	s.clientFn = fn
	s.mu.Unlock()
}

func (s *Service) currentClient() *http.Client {
	s.mu.RLock()
	fn := s.clientFn
	def := s.httpClient
	s.mu.RUnlock()
	if fn != nil {
		if c := fn(); c != nil {
			return c
		}
	}
	return def
}

// EnsureYear ensures holiday data for year is loaded from cache or downloaded if missing.
func (s *Service) EnsureYear(ctx context.Context, year int) error {
	s.mu.RLock()
	_, loaded := s.years[year]
	s.mu.RUnlock()
	if loaded {
		return nil
	}

	if err := s.loadCache(year); err == nil {
		return nil
	}

	return s.ForceRefresh(ctx, year)
}

// ForceRefresh downloads and atomically caches holiday JSON for year.
func (s *Service) ForceRefresh(ctx context.Context, year int) error {
	s.mu.Lock()
	s.lastAttempt[year] = time.Now()
	s.mu.Unlock()

	var errs []error
	for _, tmpl := range s.urlTemplates {
		u := fmt.Sprintf(tmpl, year)
		data, err := s.fetchJSON(ctx, u)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", u, err))
			continue
		}
		var hf holidayFile
		if err := json.Unmarshal(data, &hf); err != nil {
			errs = append(errs, fmt.Errorf("%s decode: %w", u, err))
			continue
		}
		if err := s.saveCache(year, data); err != nil {
			errs = append(errs, err)
			continue
		}
		s.storeYear(year, hf.Days)
		return nil
	}
	return errors.Join(errs...)
}

func (s *Service) fetchJSON(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.currentClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("http %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}

func (s *Service) cachePath(year int) string {
	return filepath.Join(s.cacheDir, fmt.Sprintf("holidays-%d.json", year))
}

func (s *Service) loadCache(year int) error {
	if s.cacheDir == "" {
		return os.ErrNotExist
	}
	data, err := os.ReadFile(s.cachePath(year))
	if err != nil {
		return err
	}
	var hf holidayFile
	if err := json.Unmarshal(data, &hf); err != nil {
		return err
	}
	s.storeYear(year, hf.Days)
	return nil
}

func (s *Service) saveCache(year int, data []byte) error {
	if s.cacheDir == "" {
		return nil
	}
	if err := os.MkdirAll(s.cacheDir, 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.cacheDir, ".tmp-holiday-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, s.cachePath(year)); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func (s *Service) storeYear(year int, entries []holidayEntry) {
	byDate := make(map[string]holidayEntry, len(entries))
	var offDays []parsedOffDay
	for _, e := range entries {
		byDate[e.Date] = e
		if e.IsOffDay {
			if dt, err := time.Parse("2006-01-02", e.Date); err == nil {
				offDays = append(offDays, parsedOffDay{Date: dt, Name: e.Name})
			}
		}
	}
	sort.Slice(offDays, func(i, j int) bool {
		return offDays[i].Date.Before(offDays[j].Date)
	})

	s.mu.Lock()
	s.years[year] = byDate
	s.sortedOffDays[year] = offDays
	s.mu.Unlock()
}

func (s *Service) ensureYearCachedOrTry(ctx context.Context, year int) {
	s.mu.RLock()
	_, loaded := s.years[year]
	lastTry := s.lastAttempt[year]
	s.mu.RUnlock()
	if loaded {
		return
	}
	if err := s.loadCache(year); err == nil {
		return
	}
	if !lastTry.IsZero() && time.Since(lastTry) < 10*time.Minute {
		return
	}
	_ = s.ForceRefresh(ctx, year)
}

var weekdayNamesCN = [7]string{
	"星期日", "星期一", "星期二", "星期三", "星期四", "星期五", "星期六",
}

// Resolve computes full Gregorian, lunar, statutory holiday, and next-holiday info for t.
// Never fails if holiday network sync is unavailable; gracefully degrades to weekday/weekend.
func (s *Service) Resolve(ctx context.Context, t time.Time) DayInfo {
	loc := t.Location()
	lt := t.In(loc)
	y, m, d := lt.Year(), int(lt.Month()), lt.Day()
	today := time.Date(y, lt.Month(), d, 0, 0, 0, 0, loc)
	_, isoWeek := today.ISOWeek()

	solar := calendar.NewSolarFromYmd(y, m, d)
	lunar := solar.GetLunar()

	info := DayInfo{
		Date:          today,
		Year:          y,
		Month:         m,
		Day:           d,
		WeekdayCN:     weekdayNamesCN[lt.Weekday()],
		ISOWeek:       isoWeek,
		GanZhiYear:    lunar.GetYearInGanZhi() + "年",
		Zodiac:        lunar.GetYearShengXiao(),
		LunarMonthDay: lunar.GetMonthInChinese() + "月" + lunar.GetDayInChinese(),
		SolarTerm:     lunar.GetJieQi(),
	}

	s.ensureYearCachedOrTry(ctx, y)
	s.ensureYearCachedOrTry(ctx, y+1)

	dateKey := today.Format("2006-01-02")

	s.mu.RLock()
	entry, hasEntry := s.years[y][dateKey]
	offCur := append([]parsedOffDay(nil), s.sortedOffDays[y]...)
	offNext := append([]parsedOffDay(nil), s.sortedOffDays[y+1]...)
	s.mu.RUnlock()

	var currentHolidayName string
	if hasEntry {
		if entry.IsOffDay {
			info.BadgeText = entry.Name + "·休"
			info.IsOffDay = true
			info.IsHolidayBadgeRed = true
			currentHolidayName = entry.Name
		} else {
			info.BadgeText = entry.Name + "·班"
			info.IsOffDay = false
			info.IsHolidayBadgeRed = false
		}
	} else {
		switch lt.Weekday() {
		case time.Saturday:
			info.BadgeText = "周六·休"
			info.IsOffDay = true
			info.IsHolidayBadgeRed = true
		case time.Sunday:
			info.BadgeText = "周日·休"
			info.IsOffDay = true
			info.IsHolidayBadgeRed = true
		default:
			info.BadgeText = "工作日"
		}
	}

	todayUTC := time.Date(y, lt.Month(), d, 0, 0, 0, 0, time.UTC)
	for _, list := range [][]parsedOffDay{offCur, offNext} {
		for _, od := range list {
			if !od.Date.After(todayUTC) {
				continue
			}
			if currentHolidayName != "" && od.Name == currentHolidayName {
				continue
			}
			info.NextHolidayName = od.Name
			info.NextHolidayDays = int(math.Round(od.Date.Sub(todayUTC).Hours() / 24.0))
			return info
		}
	}

	return info
}
