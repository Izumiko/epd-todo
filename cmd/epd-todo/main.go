package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	"log"
	"net/http"
	"os"
	"os/signal"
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

func main() {
	configPath := flag.String("config", "config.json", "path to config.json")
	statePath := flag.String("state", "state.json", "path to state.json")
	dataDir := flag.String("data", "data", "directory for cached holiday JSON files")
	listenAddr := flag.String("addr", "", "override HTTP listen address (e.g. 127.0.0.1:8080)")

	bleScan := flag.Bool("ble-scan", false, "scan nearby BLE devices and exit")
	bleTest := flag.Bool("ble-test", false, "connect to BLE EPD, print device info and raw notifications, then exit")
	bleTestPush := flag.Bool("ble-test-push", false, "push a 400x300 BWR test pattern to the BLE EPD, then exit")
	deviceName := flag.String("device", "NRF_EPD_9D05", "BLE device advertised name (diagnostic flags)")
	deviceAddr := flag.String("mac", "", "BLE device MAC address (diagnostic flags)")
	slot := flag.Int("slot", 0, "flash slot index when supported (diagnostic flags)")
	timeout := flag.Duration("timeout", 120*time.Second, "BLE operation timeout (diagnostic flags)")
	flag.Parse()

	timeoutSet := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "timeout" {
			timeoutSet = true
		}
	})

	bleClient := ble.NewClient()
	if *bleScan || *bleTest || *bleTestPush {
		runDiagnostics(bleClient, *bleScan, *bleTest, *bleTestPush, *deviceName, *deviceAddr, *slot, *timeout, timeoutSet)
		return
	}

	store, err := config.NewStore(*configPath, *statePath)
	if err != nil {
		log.Fatalf("load store: %v", err)
	}
	cfg := store.GetConfig()

	var fontLoadWarn string
	fonts, err := render.LoadFonts(cfg.FontPath)
	if err != nil {
		if cfg.FontPath != "" {
			fontLoadWarn = fmt.Sprintf("加载自定义字体失败，已回退为内置像素字体: %v", err)
			log.Printf("WARN %s", fontLoadWarn)
			_ = store.UpdateState(func(st *config.State) { st.LastError = fontLoadWarn })
			fonts, err = render.LoadFonts("")
		}
		if err != nil {
			log.Fatalf("load fonts: %v", err)
		}
	}

	holidays := holiday.NewService(*dataDir, config.NewHTTPClient(cfg.ProxyURL, 10*time.Second))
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
		log.Printf("epd-todo 已启动，Web 配置与预览页面: http://%s", addr)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		if err != nil {
			log.Fatalf("http server error: %v", err)
		}
	case <-ctx.Done():
		log.Println("正在优雅关闭 epd-todo...")
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
	}
}

func runDiagnostics(
	client *ble.Client,
	bleScan, bleTest, bleTestPush bool,
	deviceName, deviceAddr string,
	slot int,
	timeout time.Duration,
	timeoutSet bool,
) {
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
		fmt.Println(string(out))
		if err != nil {
			fmt.Fprintf(os.Stderr, "ble-scan error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if bleTest {
		info, err := client.TestConnection(ctx, deviceName, deviceAddr)
		out, _ := json.MarshalIndent(info, "", "  ")
		fmt.Println(string(out))
		if err != nil {
			fmt.Fprintf(os.Stderr, "ble-test error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if bleTestPush {
		info, err := client.PushImage(ctx, deviceName, deviceAddr, slot, func(di ble.DeviceInfo) ([]byte, []byte, error) {
			img := buildTestPattern(400, 300)
			bw, red := render.EncodePlanes(img, render.ColorModeBWR)
			return bw, red, nil
		})
		out, _ := json.MarshalIndent(info, "", "  ")
		fmt.Println(string(out))
		if err != nil {
			fmt.Fprintf(os.Stderr, "ble-test-push error: %v\n", err)
			os.Exit(1)
		}
	}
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
