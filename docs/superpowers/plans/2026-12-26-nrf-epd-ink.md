# nrf-epd-ink Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build a pure-Go single-binary daemon (`nrf-epd-ink`) that fetches unfinished tasks from a self-hosted Vikunja instance via REST API v1, renders a 400×300 BWR e-ink screen (stock-calendar-style top header with date/lunar/holiday/battery/device name + Vikunja Todo list below), serves an embedded local Web UI for configuration and `epdiy.cn`-style image preview/tuning, and pushes frames directly over BLE to `NRF_EPD_9D05` (GR5513 + SSD1619 v1.10) on Windows 11 (primary) and Linux (secondary).

**Architecture:** Modular pure-Go (`CGO_ENABLED=0`) application with 7 focused `internal/` packages (`config`, `vikunja`, `holiday`, `render`, `ble`, `scheduler`, `web`) wired by `cmd/nrf-epd-ink/main.go`. On-demand short BLE connections push SSD1619 BWR bitmaps using the verified `epdiy.cn` / `EPD-nRF5` GATT protocol. Milestone 1 validates real Windows 11 BLE handshake against `NRF_EPD_9D05` before building the upper layers.

**Tech Stack:** Go (`CGO_ENABLED=0`), `tinygo.org/x/bluetooth`, `github.com/6tail/lunar-go`, `golang.org/x/image`, standard `net/http` + `embed.FS`.

**Spec:** `docs/superpowers/specs/2026-12-26-nrf-epd-ink-design.md`

---

## Global Constraints
- Pure Go (`CGO_ENABLED=0`), no Chrome/Chromium/Python runtime dependency.
- Primary OS: Windows 11 (WinRT BLE); Secondary OS: Linux (BlueZ D-Bus).
- Target hardware: `NRF_EPD_9D05`, Goodix GR5513 (`v1.10-gr5513`), 4.2" `400×300` BWR `SSD1619` (driver `02`), MTU `244`, supports flash slots (`slots > 0`).
- **BLE UUIDs:** Service `62750001-d828-918d-fb46-b6c11c675aec`, Cmd/Data/Notify `62750002-d828-918d-fb46-b6c11c675aec`, Version `62750003-d828-918d-fb46-b6c11c675aec`.
- **NEVER send `SET_TIME (0x20)`** during connection or image push (open-source `EPD_service.c` defaults 5-byte `SET_TIME` to `MODE_CALENDAR` and triggers calendar redraw). `REFRESH (0x05)` locks firmware into `MODE_PICTURE`.
- **SSD1619 BWR polarity:** Row-major MSB-first (`50` bytes/row, `15,000` bytes/plane). BW plane: `1=White, 0=Black` (`round(0.299R+0.587G+0.114B) >= 140`). Red plane: `0=Red, 1=Non-Red` (`R > 160 && R > G && R > B`).
- **Windows environment note:** `go.exe` on this machine is a Scoop shim (`D:\Scoop\Scoop\apps\go\current\bin\go.exe`) outside the sandbox. Try sandboxed first per rules; if blocked by Scoop path, network (`go get`), or WinRT BLE radio access, re-run the single `go` / `nrf-epd-ink.exe` command with `BypassSandbox: true` using an identical `toolSummary`.
- No backward-compatibility shims, no premature CalDAV abstraction layer, no silent error swallowing.

## Review Focus (5 Failure Modes Pinned by Tests)
1. Vikunja unset due date (`"0001-01-01T00:00:00Z"`) must be treated as no due date (`HasDueDate=false`), never as overdue — pinned in Task 3.
2. `WRITE_IMG (0x30)` framing when `rle=1` is reported must use 3-bit headers (`0x02`/`0x00` BW, `0x03`/`0x01` Red) even for uncompressed chunks, and legacy headers (`0x0F`/`0xFF`/`0x00`/`0xF0`) only when `rle=0` — pinned in Task 1.
3. `holiday-cn` fetch failure / offline startup must cleanly fall back to cached JSON or weekend/weekday logic without failing render — pinned in Task 4.
4. Content digest must ignore battery voltage and `HH:MM` timestamp (no spurious BLE refreshes) while changing on any visible Todo, date/holiday, or Todo image tuning change — pinned in Task 6.
5. Ad-hoc custom image upload (`POST /api/push-image`) must not mutate persisted Todo `config.json` image tuning or `auto_sync` — pinned in Task 7.

---

### Task 0: Save Spec, Plan, and Initialize Go Module
- [ ] Write `docs/superpowers/specs/2026-12-26-nrf-epd-ink-design.md`, `docs/superpowers/plans/2026-12-26-nrf-epd-ink.md`, and `.gitignore`.
- [ ] Initialize `go.mod` (`module nrf-epd-ink`) and fetch `tinygo.org/x/bluetooth`, `github.com/6tail/lunar-go`, and `golang.org/x/image`.
- [ ] Verify `go list -m all` succeeds and commit.

### Task 1 (Milestone 1 — Hardware BLE Validation): SSD1619 Encoder, RLE, BLE Protocol Client & `-ble-test` CLI
- [ ] Write unit tests in `internal/render/encode_test.go` and `internal/ble/protocol_test.go`.
- [ ] Implement `internal/render/encode.go`, `internal/ble/protocol.go`, `internal/ble/client.go`, and initial `cmd/nrf-epd-ink/main.go`.
- [ ] Run `go test ./internal/render/... ./internal/ble/... -v` and verify PASS.
- [ ] Build `nrf-epd-ink.exe` and run `.\nrf-epd-ink.exe -ble-test -device NRF_EPD_9D05` against the real hardware.
- [ ] Commit.

### Task 2: Configuration & Persistent State (`internal/config`)
- [ ] Write tests in `internal/config/config_test.go`.
- [ ] Implement `internal/config/config.go`.
- [ ] Run `go test ./internal/config/... -v` and commit.

### Task 3: Vikunja REST API v1 Client (`internal/vikunja`)
- [ ] Write `httptest`-backed tests in `internal/vikunja/client_test.go`.
- [ ] Implement `internal/vikunja/client.go`.
- [ ] Run `go test ./internal/vikunja/... -v` and commit.

### Task 4: Lunar Calendar & Chinese Statutory Holiday Sync (`internal/holiday`)
- [ ] Write tests in `internal/holiday/holiday_test.go`.
- [ ] Implement `internal/holiday/holiday.go`.
- [ ] Run `go test ./internal/holiday/... -v` and commit.

### Task 5: 400×300 Layout Renderer, Fonts, & `epdiy.cn`-Parity Dithering (`internal/render`)
- [ ] Write tests in `internal/render/dither_test.go` and `internal/render/layout_test.go`.
- [ ] Implement `internal/render/font.go`, `internal/render/dither.go`, and `internal/render/layout.go`.
- [ ] Run `go test ./internal/render/... -v` and commit.

### Task 6: Scheduler, Dedup & Live-Voltage Re-Render Loop (`internal/scheduler`)
- [ ] Write tests in `internal/scheduler/scheduler_test.go`.
- [ ] Implement `internal/scheduler/scheduler.go`.
- [ ] Run `go test ./internal/scheduler/... -v` and commit.

### Task 7: Embedded Web Configuration & Preview UI + Full CLI (`internal/web` & `cmd/nrf-epd-ink`)
- [ ] Write HTTP handler tests in `internal/web/server_test.go`.
- [ ] Implement `internal/web/server.go`, `internal/web/static/{index.html,app.js,style.css}`, and full `cmd/nrf-epd-ink/main.go`.
- [ ] Run `go test ./... -v`, `go vet ./...`, build Windows binary and cross-compile Linux `amd64` binary with `CGO_ENABLED=0`.
- [ ] Commit.
