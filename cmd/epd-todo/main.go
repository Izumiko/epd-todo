package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"image"
	"image/color"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"epd-todo/internal/ble"
	"epd-todo/internal/config"
	"epd-todo/internal/holiday"
	"epd-todo/internal/render"
	"epd-todo/internal/scheduler"
	"epd-todo/internal/vikunja"
	"epd-todo/internal/web"
)

type appDeps struct {
	ctx       context.Context
	cancel    context.CancelFunc
	store     *config.Store
	sched     *scheduler.Service
	webURL    string
	logPath   string
	httpErrCh <-chan error
}

func main() {
	configPath := flag.String("config", "config.json", "path to config.json")
	statePath := flag.String("state", "state.json", "path to state.json")
	dataDir := flag.String("data", "data", "directory for cached holiday JSON files")
	logPath := flag.String("log", "", "path to log file (Windows defaults to epd-todo.log next to exe; Linux defaults to stderr)")
	listenAddr := flag.String("addr", "", "override HTTP listen address (e.g. 127.0.0.1:8080)")

	bleScan := flag.Bool("ble-scan", false, "scan nearby BLE devices and exit")
	bleTest := flag.Bool("ble-test", false, "connect to BLE EPD, print device info and raw notifications, then exit")
	bleTestPush := flag.Bool("ble-test-push", false, "push a 400x300 BWR test pattern to the BLE EPD, then exit")
	deviceName := flag.String("device", "NRF_EPD_9D05", "BLE device advertised name (diagnostic flags)")
	deviceAddr := flag.String("mac", "", "BLE device MAC address (diagnostic flags)")
	slot := flag.Int("slot", 0, "flash slot index when supported (diagnostic flags)")
	timeout := flag.Duration("timeout", 120*time.Second, "BLE operation timeout (diagnostic flags)")
	flag.Parse()

	var configSet, stateSet, dataSet, logSet, timeoutSet bool
	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "config":
			configSet = true
		case "state":
			stateSet = true
		case "data":
			dataSet = true
		case "log":
			logSet = true
		case "timeout":
			timeoutSet = true
		}
	})

	baseDir := defaultBaseDir()
	resolvedConfigPath := *configPath
	if !configSet {
		resolvedConfigPath = filepath.Join(baseDir, "config.json")
	}
	resolvedStatePath := *statePath
	if !stateSet {
		resolvedStatePath = filepath.Join(baseDir, "state.json")
	}
	resolvedDataDir := *dataDir
	if !dataSet {
		resolvedDataDir = filepath.Join(baseDir, "data")
	}
	resolvedLogPath := *logPath
	if !logSet {
		resolvedLogPath = defaultLogPath(baseDir)
	}

	isDiag := *bleScan || *bleTest || *bleTestPush
	var releaseLock func()
	var lockErr error
	if !isDiag {
		var alreadyRunning bool
		releaseLock, alreadyRunning, lockErr = acquireSingleInstance("epd-todo-daemon")
		if alreadyRunning {
			targetURL := resolveExistingWebURL(resolvedConfigPath, *listenAddr)
			log.Printf("检测到 epd-todo 已在运行，打开管理页面: %s", targetURL)
			if err := openTarget(targetURL); err != nil {
				log.Printf("打开管理页面失败: %v", err)
			}
			return
		}
		defer releaseLock()
	}

	logFile, closeLog, logErr := setupLogging(resolvedLogPath)
	if logErr != nil {
		log.Printf("WARN 初始化日志文件 %s 失败: %v", resolvedLogPath, logErr)
		resolvedLogPath = ""
	}
	defer closeLog()

	if lockErr != nil {
		log.Printf("WARN 创建单实例锁失败: %v", lockErr)
	}

	bleClient := ble.NewClient()
	if isDiag {
		if err := runDiagnostics(bleClient, *bleScan, *bleTest, *bleTestPush, *deviceName, *deviceAddr, *slot, *timeout, timeoutSet, logFile); err != nil {
			closeLog()
			os.Exit(1)
		}
		return
	}

	store, err := config.NewStore(resolvedConfigPath, resolvedStatePath)
	if err != nil {
		log.Printf("load store: %v", err)
		closeLog()
		os.Exit(1)
	}
	cfg := store.GetConfig()

	var fontLoadWarn string
	fonts, err := render.LoadFonts(cfg.FontPath)
	if err != nil {
		if cfg.FontPath != "" {
			fontLoadWarn = "加载自定义字体失败，已回退为内置像素字体: " + err.Error()
			_ = store.UpdateState(func(st *config.State) { st.LastError = fontLoadWarn })
			fonts, err = render.LoadFonts("")
		}
		if err != nil {
			log.Printf("load fonts: %v", err)
			closeLog()
			os.Exit(1)
		}
	}

	holidays := holiday.NewService(resolvedDataDir, config.NewHTTPClient(cfg.ProxyURL, 10*time.Second))
	holidays.SetClientProvider(func() *http.Client {
		return config.NewHTTPClient(store.GetConfig().ProxyURL, 10*time.Second)
	})
	go func() {
		hCtx, hCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer hCancel()
		y := time.Now().Year()
		_ = holidays.EnsureYear(hCtx, y)
		_ = holidays.EnsureYear(hCtx, y+1)
	}()

	sched := scheduler.NewService(
		store,
		holidays,
		fonts,
		bleClient,
		func(baseURL, token, proxyURL string) scheduler.TaskFetcher {
			return vikunja.NewClient(baseURL, token, config.NewHTTPClient(proxyURL, 15*time.Second))
		},
	)
	if fontLoadWarn != "" {
		sched.AddLog("WARN", fontLoadWarn)
	}

	srv := web.NewServer(
		store,
		sched,
		holidays,
		func(ctx context.Context, baseURL, token, proxyURL string) ([]vikunja.Project, error) {
			return vikunja.NewClient(baseURL, token, config.NewHTTPClient(proxyURL, 15*time.Second)).ListProjects(ctx)
		},
	)

	addr := cfg.ListenAddr
	if *listenAddr != "" {
		addr = *listenAddr
	}
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	uiURL := webUIURL(addr)

	httpSrv := &http.Server{
		Addr:              addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      180 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go sched.Start(ctx)

	errCh := make(chan error, 1)
	go func() {
		log.Printf("epd-todo 已启动，Web 配置与预览页面: %s", uiURL)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	runErr := runPlatformLoop(appDeps{
		ctx:       ctx,
		cancel:    stop,
		store:     store,
		sched:     sched,
		webURL:    uiURL,
		logPath:   resolvedLogPath,
		httpErrCh: errCh,
	})

	stop()
	log.Println("正在优雅关闭 epd-todo...")
	shutCtx, shutCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutCancel()
	_ = httpSrv.Shutdown(shutCtx)

	if runErr != nil {
		log.Printf("http server error: %v", runErr)
		closeLog()
		os.Exit(1)
	}
}

func resolveExistingWebURL(configPath, listenAddrFlag string) string {
	if strings.TrimSpace(listenAddrFlag) != "" {
		return webUIURL(listenAddrFlag)
	}
	if data, err := os.ReadFile(configPath); err == nil {
		var partial struct {
			ListenAddr string `json:"listen_addr"`
		}
		if json.Unmarshal(data, &partial) == nil && strings.TrimSpace(partial.ListenAddr) != "" {
			return webUIURL(partial.ListenAddr)
		}
	}
	return webUIURL("127.0.0.1:8080")
}

func runDiagnostics(
	client *ble.Client,
	bleScan, bleTest, bleTestPush bool,
	deviceName, deviceAddr string,
	slot int,
	timeout time.Duration,
	timeoutSet bool,
	logFile *os.File,
) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	if bleScan {
		scanDur := timeout
		if !timeoutSet {
			scanDur = 15 * time.Second
		}
		scanCtx, scanCancel := context.WithTimeout(context.Background(), scanDur)
		defer scanCancel()
		devs, err := client.ScanDevices(scanCtx)
		out, _ := json.MarshalIndent(devs, "", "  ")
		writeDiagOutput("ble-scan", out, err, logFile)
		return err
	}

	if bleTest {
		info, err := client.TestConnection(ctx, deviceName, deviceAddr)
		out, _ := json.MarshalIndent(info, "", "  ")
		writeDiagOutput("ble-test", out, err, logFile)
		return err
	}

	if bleTestPush {
		info, err := client.PushImage(ctx, deviceName, deviceAddr, slot, func(di ble.DeviceInfo) ([]byte, []byte, error) {
			img := buildTestPattern(400, 300)
			bw, red := render.EncodePlanes(img, render.ColorModeBWR)
			return bw, red, nil
		})
		out, _ := json.MarshalIndent(info, "", "  ")
		writeDiagOutput("ble-test-push", out, err, logFile)
		return err
	}
	return nil
}

func buildTestPattern(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	white := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	black := color.RGBA{R: 0, G: 0, B: 0, A: 255}
	red := color.RGBA{R: 255, G: 0, B: 0, A: 255}

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := white
			if x < 4 || x >= w-4 || y < 4 || y >= h-4 {
				c = black
			} else if y < 60 && x < 120 {
				c = red
			}
			img.SetRGBA(x, y, c)
		}
	}
	return img
}
