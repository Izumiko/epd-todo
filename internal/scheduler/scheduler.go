package scheduler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"log"
	"strings"
	"sync"
	"time"

	"epd-todo/internal/ble"
	"epd-todo/internal/config"
	"epd-todo/internal/holiday"
	"epd-todo/internal/render"
	"epd-todo/internal/vikunja"
)

// TaskFetcher retrieves open Vikunja tasks.
type TaskFetcher interface {
	ListOpenTasks(ctx context.Context, projectIDs []int64, now time.Time) ([]vikunja.Task, error)
}

// ScreenPusher pushes rendered planes or inspects the BLE display.
type ScreenPusher interface {
	TestConnection(ctx context.Context, name, addr string) (ble.DeviceInfo, error)
	PushImage(ctx context.Context, name, addr string, slot int, renderFn func(ble.DeviceInfo) ([]byte, []byte, error)) (ble.DeviceInfo, error)
}

// LogEntry records one daemon log line for the Web UI.
type LogEntry struct {
	Time    time.Time `json:"time"`
	Level   string    `json:"level"`
	Message string    `json:"message"`
}

// Service coordinates periodic Vikunja polling, midnight updates, dedup, and BLE pushes.
type Service struct {
	store          *config.Store
	holidays       *holiday.Service
	fontsMu        sync.RWMutex
	fonts          *render.FontSet
	pusher         ScreenPusher
	fetcherFactory func(url, token, proxyURL string) TaskFetcher

	nowFn          func() time.Time
	bleTimeout     time.Duration
	busyRetryDelay time.Duration

	syncMu sync.Mutex

	cacheMu    sync.Mutex
	cachedAt   time.Time
	cachedKey  string
	cachedTask []vikunja.Task

	logMu sync.Mutex
	logs  []LogEntry
}

// NewService constructs a scheduler Service.
func NewService(
	store *config.Store,
	holidays *holiday.Service,
	fonts *render.FontSet,
	pusher ScreenPusher,
	fetcherFactory func(url, token, proxyURL string) TaskFetcher,
) *Service {
	return &Service{
		store:          store,
		holidays:       holidays,
		fonts:          fonts,
		pusher:         pusher,
		fetcherFactory: fetcherFactory,
		nowFn:          time.Now,
		bleTimeout:     120 * time.Second,
		busyRetryDelay: 20 * time.Second,
	}
}

// Start runs the background polling and midnight rollover loops until ctx is cancelled.
func (s *Service) Start(ctx context.Context) {
	s.addLog("INFO", "调度服务已启动")
	if s.store.GetConfig().AutoSync {
		if err := s.SyncAndPush(ctx, false); err != nil {
			s.addLog("WARN", "启动同步失败: "+err.Error())
		}
	}

	pollCheck := time.NewTicker(30 * time.Second)
	defer pollCheck.Stop()

	lastPoll := s.nowFn()
	nextMidnight := nextMidnightTrigger(s.nowFn())

	for {
		midnightWait := time.Until(nextMidnight)
		if midnightWait < time.Second {
			midnightWait = time.Second
		}
		midnightTimer := time.NewTimer(midnightWait)

		select {
		case <-ctx.Done():
			midnightTimer.Stop()
			s.addLog("INFO", "调度服务已停止")
			return
		case <-midnightTimer.C:
			nextMidnight = nextMidnightTrigger(s.nowFn().Add(time.Minute))
			if s.store.GetConfig().AutoSync {
				s.addLog("INFO", "触发零点跨天刷新")
				if err := s.SyncAndPush(ctx, false); err != nil {
					s.addLog("ERROR", "零点刷新失败: "+err.Error())
				}
				lastPoll = s.nowFn()
			}
		case <-pollCheck.C:
			midnightTimer.Stop()
			cfg := s.store.GetConfig()
			if !cfg.AutoSync {
				continue
			}
			interval := time.Duration(cfg.PollIntervalMinutes) * time.Minute
			if s.nowFn().Sub(lastPoll) >= interval {
				lastPoll = s.nowFn()
				if err := s.SyncAndPush(ctx, false); err != nil {
					s.addLog("ERROR", "定时同步失败: "+err.Error())
				}
			}
		}
	}
}

func nextMidnightTrigger(now time.Time) time.Time {
	lt := now.Local()
	next := time.Date(lt.Year(), lt.Month(), lt.Day()+1, 0, 1, 0, 0, lt.Location())
	return next
}

// ComputeDigest hashes date, holiday metadata, visible Todo rows, and Todo image tuning.
// Battery voltage and HH:MM timestamps are deliberately excluded so minor telemetry or
// time changes never trigger unnecessary BLE e-ink refreshes.
func (s *Service) ComputeDigest(day holiday.DayInfo, tasks []vikunja.Task, cfg config.Config) string {
	h := sha256.New()
	fmt.Fprintf(h, "date=%04d-%02d-%02d|badge=%s|off=%v|red=%v|nh=%s:%d|",
		day.Year, day.Month, day.Day, day.BadgeText, day.IsOffDay, day.IsHolidayBadgeRed,
		day.NextHolidayName, day.NextHolidayDays)
	fmt.Fprintf(h, "dev=%s|max=%d|font=%s|img=%dx%d:%s:%s:%.3f:%.3f:%.3f|",
		cfg.DeviceName, cfg.MaxTasks, cfg.FontPath, cfg.Image.Width, cfg.Image.Height,
		cfg.Image.ColorMode, cfg.Image.Dither, cfg.Image.Strength, cfg.Image.Brightness, cfg.Image.Contrast)
	fmt.Fprintf(h, "total=%d|", len(tasks))

	limit := min(len(tasks), max(1, cfg.MaxTasks))
	for i := 0; i < limit; i++ {
		t := tasks[i]
		dueLbl, dueUrg := vikunja.FormatDueLabel(t.DueDate, t.HasDueDate, day.Date)
		fmt.Fprintf(h, "#%d:%s:%s:%d:%s:%v|", t.ID, t.ProjectName, t.Title, t.Priority, dueLbl, dueUrg)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// InvalidateTaskCache clears the short-lived preview task cache.
func (s *Service) InvalidateTaskCache() {
	s.cacheMu.Lock()
	s.cachedAt = time.Time{}
	s.cachedKey = ""
	s.cachedTask = nil
	s.cacheMu.Unlock()
}

// ReloadFonts loads fonts from fontPath (or built-in pixel fonts when empty) and atomically swaps them.
func (s *Service) ReloadFonts(fontPath string) error {
	p := strings.TrimSpace(fontPath)
	next, err := render.LoadFonts(p)
	if err != nil {
		return err
	}
	s.fontsMu.Lock()
	s.fonts = next
	s.fontsMu.Unlock()
	if p == "" {
		s.addLog("INFO", "字体已切换为内置像素点阵字体")
	} else {
		s.addLog("INFO", "已切换自定义字体: "+p)
	}
	return nil
}

func (s *Service) currentFonts() *render.FontSet {
	s.fontsMu.RLock()
	defer s.fontsMu.RUnlock()
	return s.fonts
}

// RenderPreview generates a quantized RGBA preview image for the Web UI.
func (s *Service) RenderPreview(ctx context.Context, override *render.TuneOptions) (*image.RGBA, error) {
	cfg := s.store.GetConfig()
	now := s.nowFn()
	day := s.holidays.Resolve(ctx, now)

	tasks, err := s.getTasksForPreview(ctx, cfg, now)
	if err != nil {
		s.addLog("WARN", "预览拉取任务失败，仅使用缓存或空列表: "+err.Error())
	}

	st := s.store.GetState()
	raw := render.RenderTodoCanvas(s.currentFonts(), render.RenderInput{
		Day:            day,
		DeviceName:     cfg.DeviceName,
		BatteryMv:      st.LastBatteryMv,
		BatteryPct:     ble.BatteryPercent(st.LastBatteryMv),
		Tasks:          tasks,
		TotalOpenCount: len(tasks),
		MaxTasks:       cfg.MaxTasks,
		UpdatedAt:      now,
	}, chooseInt(override, func(o render.TuneOptions) int { return o.Width }, cfg.Image.Width),
		chooseInt(override, func(o render.TuneOptions) int { return o.Height }, cfg.Image.Height))

	opts := tuneFromConfig(cfg.Image)
	if override != nil {
		opts = mergeTuneOptions(opts, *override)
	}
	return render.ProcessImage(raw, opts), nil
}

func (s *Service) getTasksForPreview(ctx context.Context, cfg config.Config, now time.Time) ([]vikunja.Task, error) {
	if cfg.VikunjaURL == "" || cfg.VikunjaToken == "" {
		return nil, nil
	}
	key := fmt.Sprintf("%s|%s|%s|%v", cfg.VikunjaURL, cfg.VikunjaToken, cfg.ProxyURL, cfg.ProjectIDs)

	s.cacheMu.Lock()
	if s.cachedKey == key && !s.cachedAt.IsZero() && now.Sub(s.cachedAt) < 15*time.Second {
		cp := append([]vikunja.Task(nil), s.cachedTask...)
		s.cacheMu.Unlock()
		return cp, nil
	}
	prev := append([]vikunja.Task(nil), s.cachedTask...)
	s.cacheMu.Unlock()

	tasks, err := s.fetcherFactory(cfg.VikunjaURL, cfg.VikunjaToken, cfg.ProxyURL).ListOpenTasks(ctx, cfg.ProjectIDs, now)
	if err != nil {
		return prev, err
	}

	s.cacheMu.Lock()
	s.cachedKey = key
	s.cachedAt = now
	s.cachedTask = append([]vikunja.Task(nil), tasks...)
	s.cacheMu.Unlock()
	return tasks, nil
}

// SyncAndPush fetches Vikunja tasks and pushes to the e-ink screen when content changed (or force=true).
func (s *Service) SyncAndPush(ctx context.Context, force bool) error {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()

	cfg := s.store.GetConfig()
	if cfg.VikunjaURL == "" || cfg.VikunjaToken == "" {
		err := errors.New("请先配置 Vikunja 地址和 API Token")
		_ = s.store.UpdateState(func(st *config.State) { st.LastError = err.Error() })
		return err
	}

	now := s.nowFn()
	tasks, err := s.fetcherFactory(cfg.VikunjaURL, cfg.VikunjaToken, cfg.ProxyURL).ListOpenTasks(ctx, cfg.ProjectIDs, now)
	if err != nil {
		_ = s.store.UpdateState(func(st *config.State) { st.LastError = err.Error() })
		s.addLog("ERROR", "拉取 Vikunja 任务失败: "+err.Error())
		return err
	}

	s.cacheMu.Lock()
	s.cachedKey = fmt.Sprintf("%s|%s|%s|%v", cfg.VikunjaURL, cfg.VikunjaToken, cfg.ProxyURL, cfg.ProjectIDs)
	s.cachedAt = now
	s.cachedTask = append([]vikunja.Task(nil), tasks...)
	s.cacheMu.Unlock()

	day := s.holidays.Resolve(ctx, now)
	digest := s.ComputeDigest(day, tasks, cfg)
	st := s.store.GetState()

	if !force && digest == st.LastDigest {
		_ = s.store.UpdateState(func(st *config.State) {
			st.LastSyncAt = now
			st.LastError = ""
		})
		s.addLog("INFO", fmt.Sprintf("任务无变化（共 %d 项待办），跳过蓝牙刷新", len(tasks)))
		return nil
	}

	info, pushErr := s.pushWithBusyRetry(ctx, cfg.DeviceName, cfg.DeviceAddress, cfg.Slot, func(di ble.DeviceInfo) ([]byte, []byte, error) {
		renderNow := s.nowFn()
		renderDay := s.holidays.Resolve(ctx, renderNow)
		raw := render.RenderTodoCanvas(s.currentFonts(), render.RenderInput{
			Day:            renderDay,
			DeviceName:     chooseName(di.Name, cfg.DeviceName),
			BatteryMv:      di.BatteryMv,
			BatteryPct:     ble.BatteryPercent(di.BatteryMv),
			Tasks:          tasks,
			TotalOpenCount: len(tasks),
			MaxTasks:       cfg.MaxTasks,
			UpdatedAt:      renderNow,
		}, cfg.Image.Width, cfg.Image.Height)
		quant := render.ProcessImage(raw, tuneFromConfig(cfg.Image))
		bw, red := render.EncodePlanes(quant, render.ColorMode(cfg.Image.ColorMode))
		return bw, red, nil
	})
	if pushErr != nil {
		_ = s.store.UpdateState(func(st *config.State) {
			st.LastSyncAt = now
			st.LastError = pushErr.Error()
		})
		s.addLog("ERROR", "蓝牙推图失败: "+pushErr.Error())
		return pushErr
	}

	_ = s.store.UpdateState(func(st *config.State) {
		st.LastDigest = digest
		st.LastSyncAt = now
		st.LastPushAt = s.nowFn()
		if info.BatteryMv > 0 {
			st.LastBatteryMv = info.BatteryMv
		}
		if info.Version != "" {
			st.LastDeviceVersion = info.Version
		}
		if info.SlotCount > 0 {
			st.LastSlotCount = info.SlotCount
		}
		st.LastError = ""
	})
	mtu := info.EffectiveMTU
	if mtu == 0 {
		mtu = info.MTU
	}
	s.addLog("INFO", fmt.Sprintf("已推送最新待办到墨水屏（待办 %d 项，MTU=%d，共 %d 包）", len(tasks), mtu, info.PacketsSent))
	return nil
}

// PushCustomImage quantizes and pushes a one-off image without mutating config.json or AutoSync.
func (s *Service) PushCustomImage(ctx context.Context, img image.Image, opts render.TuneOptions) error {
	s.syncMu.Lock()
	defer s.syncMu.Unlock()

	cfg := s.store.GetConfig()
	if opts.Width <= 0 {
		opts.Width = cfg.Image.Width
	}
	if opts.Height <= 0 {
		opts.Height = cfg.Image.Height
	}
	if opts.ColorMode == "" {
		opts.ColorMode = render.ColorMode(cfg.Image.ColorMode)
	}
	if opts.Dither == "" {
		opts.Dither = "floydSteinberg"
	}

	quant := render.ProcessImage(img, opts)
	bw, red := render.EncodePlanes(quant, opts.ColorMode)

	info, err := s.pushWithBusyRetry(ctx, cfg.DeviceName, cfg.DeviceAddress, cfg.Slot, func(di ble.DeviceInfo) ([]byte, []byte, error) {
		return bw, red, nil
	})
	if err != nil {
		_ = s.store.UpdateState(func(st *config.State) { st.LastError = err.Error() })
		s.addLog("ERROR", "自定义图片推送失败: "+err.Error())
		return err
	}

	_ = s.store.UpdateState(func(st *config.State) {
		st.LastPushAt = s.nowFn()
		if info.BatteryMv > 0 {
			st.LastBatteryMv = info.BatteryMv
		}
		if info.Version != "" {
			st.LastDeviceVersion = info.Version
		}
		if info.SlotCount > 0 {
			st.LastSlotCount = info.SlotCount
		}
		st.LastError = ""
	})
	s.addLog("INFO", fmt.Sprintf("已推送自定义图片到墨水屏（%dx%d %s/%s）", opts.Width, opts.Height, opts.ColorMode, opts.Dither))
	return nil
}

// TestBLE connects to the configured BLE display and updates device telemetry in state.
func (s *Service) TestBLE(ctx context.Context) (ble.DeviceInfo, error) {
	cfg := s.store.GetConfig()
	bleCtx, cancel := withMinTimeout(ctx, s.bleTimeout)
	defer cancel()

	info, err := s.pusher.TestConnection(bleCtx, cfg.DeviceName, cfg.DeviceAddress)
	if err != nil {
		_ = s.store.UpdateState(func(st *config.State) { st.LastError = err.Error() })
		s.addLog("ERROR", "蓝牙连接测试失败: "+err.Error())
		return info, err
	}

	_ = s.store.UpdateState(func(st *config.State) {
		if info.BatteryMv > 0 {
			st.LastBatteryMv = info.BatteryMv
		}
		if info.Version != "" {
			st.LastDeviceVersion = info.Version
		}
		if info.SlotCount > 0 {
			st.LastSlotCount = info.SlotCount
		}
		st.LastError = ""
	})
	s.addLog("INFO", fmt.Sprintf("蓝牙连接测试成功: %s (%s), MTU=%d, 槽位=%d", info.Name, info.Version, info.MTU, info.SlotCount))
	return info, nil
}

func (s *Service) pushWithBusyRetry(
	ctx context.Context,
	name, addr string,
	slot int,
	renderFn func(ble.DeviceInfo) ([]byte, []byte, error),
) (ble.DeviceInfo, error) {
	bleCtx, cancel := withMinTimeout(ctx, s.bleTimeout)
	defer cancel()

	info, err := s.pusher.PushImage(bleCtx, name, addr, slot, renderFn)
	if errors.Is(err, ble.ErrDeviceBusy) {
		s.addLog("WARN", "墨水屏正忙（err=busy），等待重试...")
		t := time.NewTimer(s.busyRetryDelay)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return info, ctx.Err()
		}
		bleCtx2, cancel2 := withMinTimeout(ctx, s.bleTimeout)
		defer cancel2()
		return s.pusher.PushImage(bleCtx2, name, addr, slot, renderFn)
	}
	return info, err
}

// Logs returns up to the last 100 log entries in chronological order.
func (s *Service) Logs() []LogEntry {
	s.logMu.Lock()
	defer s.logMu.Unlock()
	out := make([]LogEntry, len(s.logs))
	copy(out, s.logs)
	return out
}

// AddLog appends an entry to the in-memory log ring buffer.
func (s *Service) AddLog(level, msg string) {
	s.addLog(level, msg)
}

func (s *Service) addLog(level, msg string) {
	log.Printf("[%s] %s", level, msg)
	s.logMu.Lock()
	defer s.logMu.Unlock()
	s.logs = append(s.logs, LogEntry{
		Time:    s.nowFn(),
		Level:   level,
		Message: msg,
	})
	if len(s.logs) > 100 {
		s.logs = append([]LogEntry(nil), s.logs[len(s.logs)-100:]...)
	}
}

func tuneFromConfig(ic config.ImageConfig) render.TuneOptions {
	return render.TuneOptions{
		Width:      ic.Width,
		Height:     ic.Height,
		ColorMode:  render.ColorMode(ic.ColorMode),
		Dither:     ic.Dither,
		Strength:   ic.Strength,
		Brightness: ic.Brightness,
		Contrast:   ic.Contrast,
	}
}

func mergeTuneOptions(base, over render.TuneOptions) render.TuneOptions {
	if over.Width > 0 {
		base.Width = over.Width
	}
	if over.Height > 0 {
		base.Height = over.Height
	}
	if over.ColorMode != "" {
		base.ColorMode = over.ColorMode
	}
	if over.Dither != "" {
		base.Dither = over.Dither
	}
	if over.Strength >= 0 {
		base.Strength = over.Strength
	}
	if over.Brightness > 0 {
		base.Brightness = over.Brightness
	}
	if over.Contrast > 0 {
		base.Contrast = over.Contrast
	}
	return base
}

func chooseInt(over *render.TuneOptions, fn func(render.TuneOptions) int, fallback int) int {
	if over != nil {
		if v := fn(*over); v > 0 {
			return v
		}
	}
	return fallback
}

func chooseName(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func withMinTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, d)
}
