package ble

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"tinygo.org/x/bluetooth"
)

// Client manages serialized on-demand BLE sessions with the EPD display.
type Client struct {
	mu              sync.Mutex
	enableOnce      sync.Once
	enableErr       error
	postRefreshWait time.Duration
}

// NewClient creates a new BLE EPD client.
func NewClient() *Client {
	return &Client{
		postRefreshWait: 25 * time.Second,
	}
}

func (c *Client) ensureAdapter() error {
	c.enableOnce.Do(func() {
		c.enableErr = bluetooth.DefaultAdapter.Enable()
	})
	return c.enableErr
}

// ScannedDevice describes an advertisement observed during a BLE scan.
type ScannedDevice struct {
	Name         string   `json:"name"`
	Address      string   `json:"address"`
	RSSI         int16    `json:"rssi"`
	ServiceUUIDs []string `json:"service_uuids,omitempty"`
}

// ScanDevices scans for nearby BLE advertisements until ctx expires.
func (c *Client) ScanDevices(ctx context.Context) ([]ScannedDevice, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := c.ensureAdapter(); err != nil {
		return nil, fmt.Errorf("enable bluetooth adapter: %w", err)
	}

	adapter := bluetooth.DefaultAdapter
	var (
		mu   sync.Mutex
		seen = make(map[string]ScannedDevice)
		stop sync.Once
	)
	stopScan := func() {
		stop.Do(func() {
			_ = adapter.StopScan()
		})
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- adapter.Scan(func(_ *bluetooth.Adapter, res bluetooth.ScanResult) {
			addr := res.Address.String()
			var uuids []string
			for _, u := range res.ServiceUUIDs() {
				uuids = append(uuids, u.String())
			}
			mu.Lock()
			prev := seen[addr]
			name := strings.TrimSpace(res.LocalName())
			if name == "" {
				name = prev.Name
			}
			if len(uuids) == 0 {
				uuids = prev.ServiceUUIDs
			}
			seen[addr] = ScannedDevice{
				Name:         name,
				Address:      addr,
				RSSI:         res.RSSI,
				ServiceUUIDs: uuids,
			}
			mu.Unlock()
		})
	}()

	<-ctx.Done()
	stopScan()
	if err := <-errCh; err != nil {
		return nil, fmt.Errorf("ble scan failed: %w", err)
	}

	mu.Lock()
	defer mu.Unlock()
	out := make([]ScannedDevice, 0, len(seen))
	for _, d := range seen {
		out = append(out, d)
	}
	return out, nil
}

// TestConnection connects to the device, reads version and INIT metadata, and disconnects
// without modifying the e-ink screen.
func (c *Client) TestConnection(ctx context.Context, deviceName, deviceAddr string) (DeviceInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	sess, err := c.openSession(ctx, deviceName, deviceAddr)
	if err != nil {
		return DeviceInfo{}, err
	}
	defer sess.close()

	effMTU := sess.effectiveMTU()
	sess.notifyMu.Lock()
	sess.info.EffectiveMTU = effMTU
	sess.notifyMu.Unlock()

	return sess.snapshotInfo(), sess.firstErr()
}

// PushImage connects to the device, completes the INIT handshake, calls renderFn with
// fresh DeviceInfo (including any reported BatteryMv), uploads BW/Red planes, triggers
// REFRESH, and disconnects. Never sends SET_TIME (0x20).
func (c *Client) PushImage(
	ctx context.Context,
	deviceName, deviceAddr string,
	slot int,
	renderFn func(DeviceInfo) (bwPlane, redPlane []byte, err error),
) (DeviceInfo, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	sess, err := c.openSession(ctx, deviceName, deviceAddr)
	if err != nil {
		return DeviceInfo{}, err
	}
	defer sess.close()

	info := sess.snapshotInfo()
	if err := sess.firstErr(); err != nil {
		return info, err
	}

	bwPlane, redPlane, err := renderFn(info)
	if err != nil {
		return info, fmt.Errorf("render image planes: %w", err)
	}
	if len(bwPlane) == 0 {
		return info, errors.New("bwPlane is empty")
	}

	if info.SlotCount > 0 && slot >= 0 && slot < info.SlotCount {
		if _, err := sess.cmdChar.Write([]byte{cmdSetSlot, 0x00, byte(slot)}); err != nil {
			return info, fmt.Errorf("select slot %d: %w", slot, err)
		}
	}

	if _, err := sess.cmdChar.Write([]byte{cmdInit}); err != nil {
		return info, fmt.Errorf("pre-upload INIT: %w", err)
	}
	if err := sleepCtx(ctx, 200*time.Millisecond); err != nil {
		return info, err
	}
	if err := sess.firstErr(); err != nil {
		return info, err
	}

	mtu := sess.effectiveMTU()
	bwPkts := BuildImagePackets(bwPlane, true, mtu, info.RLESupport)
	var redPkts [][]byte
	if len(redPlane) > 0 {
		redPkts = BuildImagePackets(redPlane, false, mtu, info.RLESupport)
	}

	sess.notifyMu.Lock()
	sess.info.EffectiveMTU = mtu
	sess.info.PacketsSent = len(bwPkts) + len(redPkts)
	sess.notifyMu.Unlock()

	if err := sess.streamPackets(ctx, bwPkts); err != nil {
		return sess.snapshotInfo(), fmt.Errorf("send BW plane: %w", err)
	}
	if len(redPkts) > 0 {
		if err := sess.streamPackets(ctx, redPkts); err != nil {
			return sess.snapshotInfo(), fmt.Errorf("send Red plane: %w", err)
		}
	}
	if err := sess.firstErr(); err != nil {
		return sess.snapshotInfo(), err
	}

	if err := sleepCtx(ctx, 300*time.Millisecond); err != nil {
		return sess.snapshotInfo(), err
	}

	if info.SlotCount > 0 && slot >= 0 && slot < info.SlotCount {
		if _, err := sess.cmdChar.Write([]byte{cmdSetSlot, 0x01, byte(slot)}); err != nil {
			return sess.snapshotInfo(), fmt.Errorf("activate slot %d: %w", slot, err)
		}
	}

	if _, err := sess.cmdChar.Write([]byte{cmdRefresh}); err != nil {
		return sess.snapshotInfo(), fmt.Errorf("send REFRESH: %w", err)
	}

	// Keep the BLE link alive while the 3-color panel finishes its refresh waveform;
	// disconnecting too early triggers on_disconnect() -> sleep() + EPD_EN_PIN LOW.
	wait := c.postRefreshWait
	if wait <= 0 {
		wait = 25 * time.Second
	}
	if err := sleepCtx(ctx, wait); err != nil {
		return sess.snapshotInfo(), err
	}
	return sess.snapshotInfo(), sess.firstErr()
}

type bleSession struct {
	dev      bluetooth.Device
	cmdChar  bluetooth.DeviceCharacteristic
	info     DeviceInfo
	notifyMu sync.Mutex
	notifyN  int
	notifyErr error
	gotTime  chan struct{}
	timeOnce sync.Once
}

func (c *Client) openSession(ctx context.Context, deviceName, deviceAddr string) (*bleSession, error) {
	if err := c.ensureAdapter(); err != nil {
		return nil, fmt.Errorf("enable bluetooth adapter: %w", err)
	}

	scanCtx := ctx
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		scanCtx, cancel = context.WithTimeout(ctx, 60*time.Second)
		defer cancel()
	}

	result, err := scanTarget(scanCtx, deviceName, deviceAddr)
	if err != nil {
		return nil, err
	}

	dispName := strings.TrimSpace(result.LocalName())
	if dispName == "" {
		dispName = strings.TrimSpace(deviceName)
	}

	connParams := bluetooth.ConnectionParams{
		ConnectionTimeout: bluetooth.NewDuration(35 * time.Second),
	}
	var dev bluetooth.Device
	var connErr error
	for attempt := 0; attempt < 2; attempt++ {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		dev, connErr = bluetooth.DefaultAdapter.Connect(result.Address, connParams)
		if connErr == nil {
			break
		}
		if attempt == 0 {
			if err := sleepCtx(ctx, time.Second); err != nil {
				return nil, connErr
			}
		}
	}
	if connErr != nil {
		return nil, fmt.Errorf("connect %s (%s): %w", dispName, result.Address.String(), connErr)
	}

	sess := &bleSession{
		dev: dev,
		info: DeviceInfo{
			Name:             dispName,
			Address:          result.Address.String(),
			MTU:              20,
			InterleavedCount: 10,
		},
		gotTime: make(chan struct{}),
	}
	if sess.info.Name == "" {
		sess.info.Name = deviceName
	}

	svcUUID, _ := bluetooth.ParseUUID(ServiceUUID)
	cmdUUID, _ := bluetooth.ParseUUID(CommandCharUUID)
	verUUID, _ := bluetooth.ParseUUID(VersionCharUUID)

	svcs, err := dev.DiscoverServices([]bluetooth.UUID{svcUUID})
	if err != nil {
		sess.close()
		return nil, fmt.Errorf("discover service %s: %w", ServiceUUID, err)
	}

	chars, err := svcs[0].DiscoverCharacteristics([]bluetooth.UUID{cmdUUID, verUUID})
	if err != nil {
		sess.close()
		return nil, fmt.Errorf("discover characteristics: %w", err)
	}
	sess.cmdChar = chars[0]
	verChar := chars[1]

	if err := sess.cmdChar.EnableNotifications(func(buf []byte) {
		cp := make([]byte, len(buf))
		copy(cp, buf)

		sess.notifyMu.Lock()
		idx := sess.notifyN
		sess.notifyN++
		err := ParseNotification(idx, cp, &sess.info)
		if err != nil && sess.notifyErr == nil {
			sess.notifyErr = err
		}
		hasTime := sess.info.DeviceTime != 0
		sess.notifyMu.Unlock()

		if hasTime {
			sess.timeOnce.Do(func() { close(sess.gotTime) })
		}
	}); err != nil {
		sess.close()
		return nil, fmt.Errorf("enable notifications: %w", err)
	}

	verBuf := make([]byte, 128)
	if n, err := verChar.Read(verBuf); err == nil && n > 0 {
		rawVer := verBuf[:n]
		if n == 1 {
			sess.info.Version = fmt.Sprintf("0x%02x", rawVer[0])
		} else if utf8.Valid(rawVer) {
			sess.info.Version = strings.TrimRight(string(rawVer), "\x00\r\n ")
		} else {
			sess.info.Version = fmt.Sprintf("0x%x", rawVer)
		}
	}

	if _, err := sess.cmdChar.Write([]byte{cmdInit}); err != nil {
		sess.close()
		return nil, fmt.Errorf("send INIT: %w", err)
	}

	// Wait up to 1200ms for firmware INIT notifications (or settle 250ms after t= arrives).
	select {
	case <-sess.gotTime:
		_ = sleepCtx(ctx, 250*time.Millisecond)
	case <-time.After(1200 * time.Millisecond):
	case <-ctx.Done():
		sess.close()
		return nil, ctx.Err()
	}

	return sess, nil
}

func (s *bleSession) close() {
	_ = s.cmdChar.EnableNotifications(nil)
	_ = s.dev.Disconnect()
}

func (s *bleSession) snapshotInfo() DeviceInfo {
	s.notifyMu.Lock()
	defer s.notifyMu.Unlock()
	cp := s.info
	if len(s.info.RawNotifications) > 0 {
		cp.RawNotifications = append([]string(nil), s.info.RawNotifications...)
	}
	return cp
}

func (s *bleSession) firstErr() error {
	s.notifyMu.Lock()
	defer s.notifyMu.Unlock()
	return s.notifyErr
}

func (s *bleSession) effectiveMTU() int {
	s.notifyMu.Lock()
	mtu := s.info.MTU
	s.notifyMu.Unlock()
	if mtu < 20 {
		mtu = 20
	}
	if attMTU, err := s.cmdChar.GetMTU(); err == nil && attMTU > 22 {
		maxPayload := int(attMTU) - 3
		if maxPayload >= 20 && maxPayload < mtu {
			mtu = maxPayload
		}
	}
	return mtu
}

func (s *bleSession) streamPackets(ctx context.Context, pkts [][]byte) error {
	for _, pkt := range pkts {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.firstErr(); err != nil {
			return err
		}
		if _, err := s.cmdChar.Write(pkt); err != nil {
			return err
		}
	}
	return nil
}

func scanTarget(ctx context.Context, deviceName, deviceAddr string) (bluetooth.ScanResult, error) {
	adapter := bluetooth.DefaultAdapter
	wantName := strings.TrimSpace(deviceName)
	wantAddr := normalizeMAC(deviceAddr)
	if wantName == "" && wantAddr == "" {
		return bluetooth.ScanResult{}, errors.New("device name or mac address must be configured")
	}
	svcUUID, _ := bluetooth.ParseUUID(ServiceUUID)

	var (
		foundMu sync.Mutex
		found   bluetooth.ScanResult
		matched bool
		stop    sync.Once
	)
	stopScan := func() {
		stop.Do(func() {
			_ = adapter.StopScan()
		})
	}

	scanErrCh := make(chan error, 1)
	go func() {
		scanErrCh <- adapter.Scan(func(_ *bluetooth.Adapter, res bluetooth.ScanResult) {
			resName := strings.TrimSpace(res.LocalName())
			nameMatch := wantName != "" && strings.EqualFold(resName, wantName)
			addrMatch := wantAddr != "" && normalizeMAC(res.Address.String()) == wantAddr
			svcMatch := res.HasServiceUUID(svcUUID) && (wantName == "" || resName == "" || strings.EqualFold(resName, wantName))
			if !nameMatch && !addrMatch && !svcMatch {
				return
			}
			foundMu.Lock()
			if !matched {
				found = res
				matched = true
			}
			foundMu.Unlock()
			stopScan()
		})
	}()

	select {
	case err := <-scanErrCh:
		foundMu.Lock()
		ok := matched
		res := found
		foundMu.Unlock()
		if ok {
			return res, nil
		}
		if err != nil {
			return bluetooth.ScanResult{}, fmt.Errorf("ble scan failed: %w", err)
		}
		return bluetooth.ScanResult{}, fmt.Errorf("device %q/%q not found", wantName, deviceAddr)
	case <-ctx.Done():
		stopScan()
		<-scanErrCh
		foundMu.Lock()
		ok := matched
		res := found
		foundMu.Unlock()
		if ok {
			return res, nil
		}
		return bluetooth.ScanResult{}, fmt.Errorf("scan timeout for device %q/%q: %w", wantName, deviceAddr, ctx.Err())
	}
}

func normalizeMAC(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, "-", ":")
	return s
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
