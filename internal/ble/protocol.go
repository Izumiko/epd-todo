package ble

import (
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"epd-todo/internal/render"
)

const (
	ServiceUUID     = "62750001-d828-918d-fb46-b6c11c675aec"
	CommandCharUUID = "62750002-d828-918d-fb46-b6c11c675aec"
	VersionCharUUID = "62750003-d828-918d-fb46-b6c11c675aec"

	cmdInit     byte = 0x01
	cmdRefresh  byte = 0x05
	cmdWriteImg byte = 0x30
	cmdSetSlot  byte = 0x31
)

// ErrDeviceBusy indicates the e-ink display reported err=busy and cannot accept commands yet.
var ErrDeviceBusy = errors.New("epd device busy")

// DeviceInfo holds metadata and negotiated parameters reported by the BLE e-ink device.
type DeviceInfo struct {
	Name             string   `json:"name"`
	Address          string   `json:"address"`
	Version          string   `json:"version"`
	RawConfigHex     string   `json:"raw_config_hex"`
	MTU              int      `json:"mtu"`
	EffectiveMTU     int      `json:"effective_mtu"`
	PacketsSent      int      `json:"packets_sent"`
	InterleavedCount int      `json:"interleaved_count"`
	BatteryMv        int      `json:"battery_mv"`
	BatteryPct       int      `json:"battery_pct"`
	SlotCount        int      `json:"slot_count"`
	ActiveSlot       int      `json:"active_slot"`
	RLESupport       bool     `json:"rle_support"`
	DeviceTime       int64    `json:"device_time"`
	RawNotifications []string `json:"raw_notifications"`
}

// ParseNotification parses one GATT notification payload from characteristic 62750002.
// Index 0 is always the raw binary epd_config_t struct; subsequent packets are binary drva
// driver lists or UTF-8 key=value lines.
func ParseNotification(idx int, payload []byte, info *DeviceInfo) error {
	if len(payload) == 0 {
		return nil
	}
	if idx == 0 {
		info.RawConfigHex = hex.EncodeToString(payload)
		info.RawNotifications = append(info.RawNotifications, "cfg:"+info.RawConfigHex)
		return nil
	}
	if len(payload) >= 4 && string(payload[:4]) == "drva" {
		info.RawNotifications = append(info.RawNotifications, fmt.Sprintf("drva:%s", hex.EncodeToString(payload[4:])))
		return nil
	}

	text := strings.TrimRight(string(payload), "\x00\r\n ")
	if text == "" {
		return nil
	}
	info.RawNotifications = append(info.RawNotifications, text)

	switch {
	case strings.HasPrefix(text, "err="):
		msg := strings.TrimPrefix(text, "err=")
		if msg == "busy" {
			return ErrDeviceBusy
		}
		return fmt.Errorf("epd device error: %s", msg)

	case strings.HasPrefix(text, "mtu="):
		for _, tok := range strings.Fields(text) {
			k, v, ok := strings.Cut(tok, "=")
			if !ok {
				continue
			}
			switch k {
			case "mtu":
				if n, err := strconv.Atoi(v); err == nil && n >= 20 {
					info.MTU = n
				}
			case "rle":
				info.RLESupport = (v == "1")
			case "intl":
				if n, err := strconv.Atoi(v); err == nil && n >= 0 {
					if n > 50 {
						n = 50
					}
					info.InterleavedCount = n
				}
			}
		}

	case strings.HasPrefix(text, "t="):
		// Note: "sync" tokens are intentionally ignored; we never send SET_TIME (0x20)
		// because open-source EPD_service.c defaults 5-byte SET_TIME to MODE_CALENDAR.
		for _, tok := range strings.Fields(text) {
			k, v, ok := strings.Cut(tok, "=")
			if !ok {
				continue
			}
			switch k {
			case "t":
				if ts, err := strconv.ParseInt(v, 10, 64); err == nil {
					info.DeviceTime = ts
				}
			case "bat":
				if mv, err := strconv.Atoi(v); err == nil && mv > 0 {
					info.BatteryMv = mv
					info.BatteryPct = BatteryPercent(mv)
				}
			}
		}

	case strings.HasPrefix(text, "slots="):
		fields := strings.Fields(strings.TrimPrefix(text, "slots="))
		if len(fields) >= 1 {
			if n, err := strconv.Atoi(fields[0]); err == nil && n >= 0 {
				info.SlotCount = n
			}
		}
		if len(fields) >= 3 {
			if active, err := strconv.Atoi(fields[2]); err == nil && active >= 0 {
				info.ActiveSlot = active
			}
		}
	}

	return nil
}

// BuildImagePackets frames an encoded display plane into WRITE_IMG (0x30) BLE packets.
// Each packet is <= mtu bytes: [0x30, headerByte, ...payload].
func BuildImagePackets(plane []byte, isBW bool, mtu int, rleSupport bool) [][]byte {
	if len(plane) == 0 {
		return nil
	}
	if mtu < 20 {
		mtu = 20
	}
	chunkMax := mtu - 2

	if !rleSupport {
		rawChunks := splitChunks(plane, chunkMax)
		pkts := make([][]byte, len(rawChunks))
		for i, ch := range rawChunks {
			var header byte
			if isBW {
				header |= 0x0F
			}
			if i > 0 {
				header |= 0xF0
			}
			pkt := make([]byte, 2+len(ch))
			pkt[0] = cmdWriteImg
			pkt[1] = header
			copy(pkt[2:], ch)
			pkts[i] = pkt
		}
		return pkts
	}

	rleChunks := render.CompressRLEChunks(plane, chunkMax)
	rleTotal := 0
	for _, ch := range rleChunks {
		rleTotal += len(ch)
	}

	useRLE := rleTotal < len(plane)
	chunks := rleChunks
	if !useRLE {
		chunks = splitChunks(plane, chunkMax)
	}

	pkts := make([][]byte, len(chunks))
	for i, ch := range chunks {
		var header byte
		if !isBW {
			header |= 0x01
		}
		if i == 0 {
			header |= 0x02
		}
		if useRLE {
			header |= 0x04
		}
		pkt := make([]byte, 2+len(ch))
		pkt[0] = cmdWriteImg
		pkt[1] = header
		copy(pkt[2:], ch)
		pkts[i] = pkt
	}
	return pkts
}

func splitChunks(data []byte, chunkMax int) [][]byte {
	var chunks [][]byte
	for off := 0; off < len(data); off += chunkMax {
		end := off + chunkMax
		if end > len(data) {
			end = len(data)
		}
		chunks = append(chunks, data[off:end])
	}
	return chunks
}

// BatteryPercent converts battery voltage in mV to percentage using epdiy.cn's
// 11-bit ADC curve (3.6V reference).
func BatteryPercent(mv int) int {
	if mv <= 0 {
		return 0
	}
	adc := float64(2047*mv) / 3600.0
	switch {
	case adc > 1705:
		return 100
	case adc > 1584:
		return 28 + int(math.Floor(72.0*(adc-1584.0)/121.0))
	case adc > 1360:
		return 4 + int(math.Floor(24.0*(adc-1360.0)/224.0))
	case adc > 1136:
		return int(math.Floor(4.0 * (adc - 1136.0) / 224.0))
	default:
		return 0
	}
}
