package scheduler

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"epd-todo/internal/ble"
	"epd-todo/internal/config"
	"epd-todo/internal/holiday"
	"epd-todo/internal/render"
	"epd-todo/internal/vikunja"
)

type fakeFetcher struct {
	mu    sync.Mutex
	tasks []vikunja.Task
	err   error
}

func (f *fakeFetcher) ListOpenTasks(ctx context.Context, projectIDs []int64, now time.Time) ([]vikunja.Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	cp := make([]vikunja.Task, len(f.tasks))
	copy(cp, f.tasks)
	return cp, nil
}

type fakePusher struct {
	mu        sync.Mutex
	pushCalls int
	testCalls int
	nextInfos []ble.DeviceInfo
	nextErrs  []error
	lastBW    []byte
	lastRed   []byte
}

func (p *fakePusher) TestConnection(ctx context.Context, name, addr string) (ble.DeviceInfo, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.testCalls++
	return ble.DeviceInfo{Name: name, Version: "v1.10-gr5513", MTU: 244, SlotCount: 7}, nil
}

func (p *fakePusher) PushImage(
	ctx context.Context,
	name, addr string,
	slot int,
	renderFn func(ble.DeviceInfo) ([]byte, []byte, error),
) (ble.DeviceInfo, error) {
	p.mu.Lock()
	idx := p.pushCalls
	p.pushCalls++
	info := ble.DeviceInfo{Name: name, Version: "v1.10-gr5513", MTU: 244, SlotCount: 7, BatteryMv: 3200}
	if idx < len(p.nextInfos) {
		info = p.nextInfos[idx]
	}
	var err error
	if idx < len(p.nextErrs) {
		err = p.nextErrs[idx]
	}
	p.mu.Unlock()

	if err != nil {
		return info, err
	}
	bw, rd, rerr := renderFn(info)
	if rerr != nil {
		return info, rerr
	}
	p.mu.Lock()
	p.lastBW = bw
	p.lastRed = rd
	p.mu.Unlock()
	return info, nil
}

func newTestScheduler(t *testing.T) (*Service, *config.Store, *fakeFetcher, *fakePusher, *time.Time) {
	t.Helper()
	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"), filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultConfig()
	cfg.VikunjaURL = "https://todo.local"
	cfg.VikunjaToken = "tk_test"
	if err := store.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}

	fonts, err := render.LoadFonts("")
	if err != nil {
		t.Fatalf("LoadFonts: %v", err)
	}

	hol := holiday.NewService(filepath.Join(dir, "data"), nil)
	now := time.Date(2026, 12, 26, 20, 0, 0, 0, time.FixedZone("CST", 8*3600))

	fetcher := &fakeFetcher{
		tasks: []vikunja.Task{
			{ID: 1, Title: "测试任务A", Priority: 2, ProjectName: "工作", DueDate: now, HasDueDate: true},
		},
	}
	pusher := &fakePusher{}

	svc := NewService(store, hol, fonts, pusher, func(url, token, proxyURL string) TaskFetcher {
		return fetcher
	})
	svc.nowFn = func() time.Time { return now }
	svc.busyRetryDelay = 5 * time.Millisecond
	return svc, store, fetcher, pusher, &now
}

func TestScheduler_DedupIgnoresTimeAndBattery(t *testing.T) {
	svc, store, fetcher, pusher, nowPtr := newTestScheduler(t)

	// Review Focus #4: Digest ignores HH:MM and LastBatteryMv
	if err := svc.SyncAndPush(context.Background(), false); err != nil {
		t.Fatalf("first SyncAndPush: %v", err)
	}
	if pusher.pushCalls != 1 {
		t.Fatalf("pushCalls = %d, want 1", pusher.pushCalls)
	}
	if st := store.GetState(); st.LastBatteryMv != 3200 || st.LastDeviceVersion != "v1.10-gr5513" {
		t.Fatalf("unexpected state after push: %+v", st)
	}

	// Advance clock by 15 minutes and alter state battery voltage -> MUST skip BLE push
	*nowPtr = nowPtr.Add(15 * time.Minute)
	_ = store.UpdateState(func(st *config.State) { st.LastBatteryMv = 2950 })
	if err := svc.SyncAndPush(context.Background(), false); err != nil {
		t.Fatalf("second SyncAndPush: %v", err)
	}
	if pusher.pushCalls != 1 {
		t.Fatalf("expected skip push on unchanged content, got pushCalls=%d", pusher.pushCalls)
	}

	// Mutate a task title -> MUST trigger BLE push
	fetcher.mu.Lock()
	fetcher.tasks[0].Title = "测试任务B"
	fetcher.mu.Unlock()
	if err := svc.SyncAndPush(context.Background(), false); err != nil {
		t.Fatalf("third SyncAndPush: %v", err)
	}
	if pusher.pushCalls != 2 {
		t.Fatalf("expected push on task change, got pushCalls=%d", pusher.pushCalls)
	}

	// Advance across midnight -> MUST trigger BLE push
	*nowPtr = nowPtr.AddDate(0, 0, 1)
	if err := svc.SyncAndPush(context.Background(), false); err != nil {
		t.Fatalf("midnight SyncAndPush: %v", err)
	}
	if pusher.pushCalls != 3 {
		t.Fatalf("expected push on date change, got pushCalls=%d", pusher.pushCalls)
	}
}

func TestScheduler_BusyRetryAndForceWhenAutoSyncOff(t *testing.T) {
	svc, store, _, pusher, _ := newTestScheduler(t)

	cfg := store.GetConfig()
	cfg.AutoSync = false
	if err := store.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}

	pusher.nextErrs = []error{ble.ErrDeviceBusy, nil}
	pusher.nextInfos = []ble.DeviceInfo{
		{Name: "NRF_EPD_9D05"},
		{Name: "NRF_EPD_9D05", Version: "v1.10-gr5513", MTU: 244, BatteryMv: 0},
	}

	if err := svc.SyncAndPush(context.Background(), true); err != nil {
		t.Fatalf("SyncAndPush with busy retry failed: %v", err)
	}
	if pusher.pushCalls != 2 {
		t.Fatalf("pushCalls = %d, want 2 (initial + 1 retry)", pusher.pushCalls)
	}
	if len(pusher.lastBW) != 15000 || len(pusher.lastRed) != 15000 {
		t.Fatalf("expected 15000B planes, got %d/%d", len(pusher.lastBW), len(pusher.lastRed))
	}
}

func TestScheduler_ReloadFontsAndDigest(t *testing.T) {
	svc, store, _, _, _ := newTestScheduler(t)
	cfg := store.GetConfig()
	day := svc.holidays.Resolve(context.Background(), svc.nowFn())
	baseDigest := svc.ComputeDigest(day, nil, cfg)

	cfg.FontPath = filepath.Join("..", "render", "fonts", "ChillBitmap_16px.ttf")
	if svc.ComputeDigest(day, nil, cfg) == baseDigest {
		t.Fatalf("expected ComputeDigest to change when FontPath changes")
	}

	if err := svc.ReloadFonts(filepath.Join(t.TempDir(), "missing.ttf")); err == nil {
		t.Fatalf("expected ReloadFonts to fail on missing font path")
	}
	if !svc.currentFonts().IsPixel() {
		t.Fatalf("expected failed ReloadFonts to preserve existing pixel fonts")
	}

	if err := svc.ReloadFonts(cfg.FontPath); err != nil {
		t.Fatalf("ReloadFonts(custom) err: %v", err)
	}
	if svc.currentFonts().IsPixel() {
		t.Fatalf("expected IsPixel()=false after ReloadFonts(custom)")
	}

	if err := svc.ReloadFonts(""); err != nil {
		t.Fatalf("ReloadFonts(\"\") err: %v", err)
	}
	if !svc.currentFonts().IsPixel() {
		t.Fatalf("expected IsPixel()=true after ReloadFonts(\"\")")
	}
}
