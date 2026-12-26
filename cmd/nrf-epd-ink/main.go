package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"image"
	"image/color"
	"os"
	"time"

	"nrf-epd-todo/internal/ble"
	"nrf-epd-todo/internal/render"
)

func main() {
	bleScan := flag.Bool("ble-scan", false, "scan nearby BLE devices and exit")
	bleTest := flag.Bool("ble-test", false, "connect to BLE EPD, print device info and raw notifications, then exit")
	bleTestPush := flag.Bool("ble-test-push", false, "push a 400x300 BWR test pattern to the BLE EPD, then exit")
	deviceName := flag.String("device", "NRF_EPD_9D05", "BLE device advertised name")
	deviceAddr := flag.String("mac", "", "BLE device MAC address (optional)")
	slot := flag.Int("slot", 0, "flash slot index when supported")
	timeout := flag.Duration("timeout", 120*time.Second, "BLE operation timeout")
	flag.Parse()

	timeoutSet := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "timeout" {
			timeoutSet = true
		}
	})

	client := ble.NewClient()
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	if *bleScan {
		scanDur := *timeout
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

	if *bleTest {
		info, err := client.TestConnection(ctx, *deviceName, *deviceAddr)
		out, _ := json.MarshalIndent(info, "", "  ")
		fmt.Println(string(out))
		if err != nil {
			fmt.Fprintf(os.Stderr, "ble-test error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if *bleTestPush {
		info, err := client.PushImage(ctx, *deviceName, *deviceAddr, *slot, func(di ble.DeviceInfo) ([]byte, []byte, error) {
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
		return
	}

	fmt.Println("Run with -ble-test or -ble-test-push (daemon mode coming in final wiring).")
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
