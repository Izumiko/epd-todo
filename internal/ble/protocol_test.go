package ble

import (
	"bytes"
	"encoding/hex"
	"errors"
	"testing"
)

func TestParseNotification(t *testing.T) {
	info := DeviceInfo{
		MTU:              20,
		InterleavedCount: 10,
	}

	// idx == 0: raw binary epd_config_t
	cfgBytes, _ := hex.DecodeString("ffffffffffffff02ffffff0100ff")
	if err := ParseNotification(0, cfgBytes, &info); err != nil {
		t.Fatalf("idx 0 unexpected err: %v", err)
	}
	if info.RawConfigHex != "ffffffffffffff02ffffff0100ff" {
		t.Fatalf("RawConfigHex = %q, want ffffffffffffff02ffffff0100ff", info.RawConfigHex)
	}

	// drva binary packet should be ignored without error
	if err := ParseNotification(1, []byte{'d', 'r', 'v', 'a', 0x01, 0x02}, &info); err != nil {
		t.Fatalf("drva unexpected err: %v", err)
	}

	// mtu without rle
	if err := ParseNotification(2, []byte("mtu=244"), &info); err != nil {
		t.Fatalf("mtu=244 err: %v", err)
	}
	if info.MTU != 244 || info.RLESupport {
		t.Fatalf("got MTU=%d RLESupport=%v, want 244 false", info.MTU, info.RLESupport)
	}

	// mtu with rle=1 and intl=20 (and capping > 50)
	if err := ParseNotification(3, []byte("mtu=244 rle=1 intl=20"), &info); err != nil {
		t.Fatalf("mtu+rle err: %v", err)
	}
	if info.MTU != 244 || !info.RLESupport || info.InterleavedCount != 20 {
		t.Fatalf("got MTU=%d RLE=%v intl=%d", info.MTU, info.RLESupport, info.InterleavedCount)
	}

	if err := ParseNotification(4, []byte("mtu=244 rle=1 intl=99"), &info); err != nil {
		t.Fatalf("intl cap err: %v", err)
	}
	if info.InterleavedCount != 50 {
		t.Fatalf("InterleavedCount = %d, want capped 50", info.InterleavedCount)
	}

	// t= with bat= and sync
	if err := ParseNotification(5, []byte("t=1798288212 bat=3200 sync"), &info); err != nil {
		t.Fatalf("t= err: %v", err)
	}
	if info.DeviceTime != 1798288212 || info.BatteryMv != 3200 {
		t.Fatalf("got DeviceTime=%d BatteryMv=%d", info.DeviceTime, info.BatteryMv)
	}

	// slots=
	if err := ParseNotification(6, []byte("slots=3 1 0"), &info); err != nil {
		t.Fatalf("slots= err: %v", err)
	}
	if info.SlotCount != 3 {
		t.Fatalf("SlotCount = %d, want 3", info.SlotCount)
	}

	// err=busy
	if err := ParseNotification(7, []byte("err=busy"), &info); !errors.Is(err, ErrDeviceBusy) {
		t.Fatalf("got err=%v, want ErrDeviceBusy", err)
	}
}

func TestBuildImagePackets_LegacyAndRLE(t *testing.T) {
	t.Run("legacy rle=0 framing", func(t *testing.T) {
		plane := bytes.Repeat([]byte{0xFF}, 60)
		bwPkts := BuildImagePackets(plane, true, 22, false) // chunkMax = 20 -> 3 chunks
		if len(bwPkts) != 3 {
			t.Fatalf("bwPkts len = %d, want 3", len(bwPkts))
		}
		if bwPkts[0][0] != 0x30 || bwPkts[0][1] != 0x0F {
			t.Fatalf("bwPkts[0] prefix = %X, want 30 0F", bwPkts[0][:2])
		}
		if bwPkts[1][0] != 0x30 || bwPkts[1][1] != 0xFF {
			t.Fatalf("bwPkts[1] prefix = %X, want 30 FF", bwPkts[1][:2])
		}

		rdPkts := BuildImagePackets(plane, false, 22, false)
		if rdPkts[0][0] != 0x30 || rdPkts[0][1] != 0x00 {
			t.Fatalf("rdPkts[0] prefix = %X, want 30 00", rdPkts[0][:2])
		}
		if rdPkts[1][0] != 0x30 || rdPkts[1][1] != 0xF0 {
			t.Fatalf("rdPkts[1] prefix = %X, want 30 F0", rdPkts[1][:2])
		}
		for i, p := range bwPkts {
			if len(p) > 22 {
				t.Fatalf("pkt %d exceeds mtu 22: %d", i, len(p))
			}
		}
	})

	t.Run("rle=1 compressible uses 3-bit header with 0x04 bit", func(t *testing.T) {
		plane := bytes.Repeat([]byte{0xFF}, 300)
		bwPkts := BuildImagePackets(plane, true, 244, true)
		if len(bwPkts) != 1 {
			t.Fatalf("expected 1 compressed packet, got %d", len(bwPkts))
		}
		// BW(0) | first(2) | rle(4) = 0x06
		if bwPkts[0][0] != 0x30 || bwPkts[0][1] != 0x06 {
			t.Fatalf("bw prefix = %X, want 30 06", bwPkts[0][:2])
		}

		rdPkts := BuildImagePackets(plane, false, 244, true)
		// Red(1) | first(2) | rle(4) = 0x07
		if rdPkts[0][0] != 0x30 || rdPkts[0][1] != 0x07 {
			t.Fatalf("red prefix = %X, want 30 07", rdPkts[0][:2])
		}
	})

	t.Run("rle=1 incompressible falls back to raw with 3-bit header WITHOUT 0x04", func(t *testing.T) {
		// Incompressible non-repeating bytes: RLE adds control bytes and is larger than raw.
		plane := make([]byte, 80)
		for i := range plane {
			plane[i] = byte((i*37 + 13) & 0xFF)
		}
		bwPkts := BuildImagePackets(plane, true, 22, true) // chunkMax = 20 -> 4 chunks
		if len(bwPkts) != 4 {
			t.Fatalf("expected 4 raw chunks, got %d", len(bwPkts))
		}
		if bwPkts[0][1] != 0x02 || bwPkts[1][1] != 0x00 {
			t.Fatalf("bw headers = 0x%02X, 0x%02X; want 0x02, 0x00", bwPkts[0][1], bwPkts[1][1])
		}

		rdPkts := BuildImagePackets(plane, false, 22, true)
		if len(rdPkts) != 4 {
			t.Fatalf("expected 4 raw chunks, got %d", len(rdPkts))
		}
		if rdPkts[0][1] != 0x03 || rdPkts[1][1] != 0x01 {
			t.Fatalf("red headers = 0x%02X, 0x%02X; want 0x03, 0x01", rdPkts[0][1], rdPkts[1][1])
		}
	})
}

func TestBatteryPercent(t *testing.T) {
	if p := BatteryPercent(3200); p != 100 {
		t.Fatalf("3200mV = %d%%, want 100%%", p)
	}
	if p := BatteryPercent(2900); p <= 28 || p >= 100 {
		t.Fatalf("2900mV = %d%%, expected in (28, 100)", p)
	}
	if p := BatteryPercent(2500); p <= 4 || p > 28 {
		t.Fatalf("2500mV = %d%%, expected in (4, 28]", p)
	}
	if p := BatteryPercent(1900); p != 0 {
		t.Fatalf("1900mV = %d%%, want 0%%", p)
	}
	if p := BatteryPercent(0); p != 0 {
		t.Fatalf("0mV = %d%%, want 0%%", p)
	}
}
