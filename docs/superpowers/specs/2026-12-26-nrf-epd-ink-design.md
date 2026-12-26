# Design Document: `nrf-epd-ink` (Vikunja E-Ink Todo Daemon)

## 1. Intent & Why
Build a lightweight, single-binary Go daemon (`nrf-epd-ink`) that automatically keeps a 4.2" 3-color (BWR, 400×300) BLE e-ink display (`NRF_EPD_9D05`, Goodix GR5513 running closed-source `epdiy.cn` v1.10 firmware, driver `02` SSD1619) updated with unfinished tasks from a self-hosted **Vikunja** instance, without requiring Chrome or manual interaction.

The display visually preserves the stock calendar's top header style (date with day of month, lunar date/zodiac/week, statutory holiday/workday badge, live battery voltage when reported, device name) while replacing the lower calendar grid with a live Vikunja Todo list. A local embedded Web UI provides configuration, live quantized 3-color preview with `epdiy.cn`-style image tuning controls, manual push, and custom image upload.

## 2. Goals, Non-Goals, and Anti-Goals

### Goals
- Pure Go single binary (`CGO_ENABLED=0`), primary target **Windows 11**, secondary target **Linux (x86_64/arm64 with BlueZ)**.
- Direct BLE control via `tinygo.org/x/bluetooth` using the verified `epdiy.cn` / `EPD-nRF5` GATT protocol (on-demand short connections, disconnecting immediately after refresh).
- Vikunja REST API v1 integration (Bearer API Token `tk_...`), pulling unfinished tasks and project names (`工作`, `兼职`, `任务`, `收件箱`, etc.), filtering by user-selected projects, and sorting deterministically (`overdue → due today → priority desc → due date asc → id`).
- Full 400×300 BWR rendering:
  - **Top header (white background, ~54px):**
    - Left: bold large date `MM月DD日` (red/black) + `YYYY年 星期X`.
    - Middle: lunar year & zodiac (`丙午年 [马]`) + lunar month/day & ISO week (`冬月十八 [52周]`) computed via `github.com/6tail/lunar-go`.
    - Right: live device battery voltage (`3.20V`) + battery icon (only when reported by firmware via `bat=<mV>`; omitted cleanly when unknown/`0`) + device name (`NRF_EPD_9D05`).
  - **Status strip (red/black bar, ~24px, echoing stock calendar's weekday strip):**
    - Left red block: today's statutory holiday / workday adjustment status (e.g. `元旦·休`, `春节·班`, `周六·休`, `工作日`).
    - Right black block: pending task count + next statutory holiday countdown (e.g. `待办 6 项 · 距元旦 6天`) + last push `HH:MM`.
  - **Todo body (white background, ~222px, 7–8 rows):**
    - Each row displays: checkbox `☐`, compact project tag `[工作]`, priority indicator (if priority ≥ 1: `!低` / `!中` / `!高` / `!急` / `!立刻`), task title (auto-truncated with `...` to fit remaining pixel width), right-aligned relative due text (`逾期16天` / `今天` / `明天` / `19天内`, omitted if no due date).
    - Color highlighting: **Red ink** for overdue tasks, tasks due today, and priority ≥ 3 (High/Urgent/DO NOW); **Black ink** for normal tasks (priority 2 `!中` badge highlighted in red).
- Chinese statutory holiday/workday auto-sync from `NateScarlet/holiday-cn` annual JSON (jsDelivr CDN with GitHub raw fallback), cached locally to `data/holidays-{year}.json`.
- Local Web UI (`127.0.0.1:8080`, configurable via `-addr` or `config.json`) served via `embed.FS`:
  - Settings: Vikunja base URL, API Token, project filter checkboxes (fetched live from Vikunja), max visible tasks, poll interval (minutes), `auto_sync` toggle (default `true`), BLE device name (default `NRF_EPD_9D05`) or MAC address, flash slot index (default `0` when device supports slots), font path override.
  - Live Preview & Image Tuning (mirroring `epdiy.cn`): canvas size (`4.2 400×300`), color mode (`BWR` / `BW`), dithering algorithm (`none` default for Todo text, plus `floydSteinberg`, `atkinson`, `bayer`, `stucki`, `jarvis`), dithering strength (`0.0–2.0`, default `1.0`), brightness (`0.5–1.5`, default `1.0`), contrast (`0.5–2.0`, default `1.0` for Todo / `1.2` for custom photo).
  - Actions: "立即同步并推送" (force Todo sync + BLE push), "测试蓝牙连接" (connect, read version/MTU/battery/slots, disconnect), independent "自定义图片推送" tab (upload + crop + independent tuning + push without mutating persisted Todo `config.json` or `auto_sync`), and live status/log panel.
- Battery-saving push policy:
  - Poll Vikunja every `poll_interval_minutes` (default `15`) + midnight rollover trigger (`00:01` local time).
  - Compute a SHA-256 content digest over `(date, holidayStatus, visibleTodos, imageTuningConfig)` — deliberately excluding battery voltage and `HH:MM` timestamp.
  - Only connect via BLE and push if content digest changed (or manual push requested).
  - During an actual push: connect BLE → `INIT` → receive fresh `bat=<mV>`, `mtu`, `rle`, `intl`, `slots` → re-render the final 400×300 image with the fresh battery voltage & current `HH:MM` → encode & upload → `REFRESH` → disconnect.

### Non-Goals
- CalDAV protocol support (planned for a future version; no speculative CalDAV abstraction layer now).
- Flashing firmware, modifying MCU pins, or `epdiy.cn` ECC device activation.
- Multi-device management or remote multi-user authentication (local trusted machine use only).
- Partial screen refresh (SSD1619 3-color panel performs full refresh).

### Anti-Goals
- Runtime dependency on Chrome/Chromium/Playwright/Python.
- Persistent 24/7 BLE connection (drains e-ink battery).
- Refreshing the e-ink screen on every poll when tasks and date haven't changed.

## 3. Approaches Considered & Decision
1. **Approach A — Pure Go Single Binary (Selected):** `tinygo.org/x/bluetooth` (WinRT on Windows 11, BlueZ D-Bus on Linux) + Go native 2D rendering (`golang.org/x/image/font/opentype`) + `6tail/lunar-go` + `net/http` with `embed.FS`. Zero external runtime dependencies, sharp 1-bit/3-color pixel rendering, simple copy-and-run deployment. First milestone validates direct BLE handshake against `NRF_EPD_9D05` on Windows 11 before building upper layers.
2. **Approach B — Go Core + Python `bleak` Subprocess:** Avoids potential WinRT quirks in Go, but adds a dual-runtime (Go + Python) deployment burden. Only considered as fallback if Approach A fails hardware verification.
3. **Approach C — Go + Headless Browser HTML Renderer:** Easier CSS styling, but directly violates the no-Chrome requirement and produces blurry antialiased edges on 3-color e-ink.

## 4. Verified Technical Specifications & Cross-Check Findings

Cross-checking `epdiy.cn` (`js/747.7bff225c.js`) against open-source `tsl0922/EPD-nRF5` (`EPD/EPD_service.c`, `EPD/SSD16xx.c`, `main.c`) confirmed:
1. **NEVER send `SET_TIME (0x20)`** during connection or image push: `EPD_service.c` defaults 5-byte `SET_TIME` payloads (when mode byte is omitted) to `MODE_CALENDAR` and immediately triggers a calendar redraw, whereas `REFRESH (0x05)` switches and persists `MODE_PICTURE` (disabling midnight firmware calendar redraws). Skipping `SET_TIME` guarantees firmware never switches back to stock calendar mode.
2. **Dynamic `WRITE_IMG (0x30)` framing (`rle=0` vs `rle=1`):** Both `epdiy.cn` and `EPD-nRF5` v1.10+ use the identical 3-bit header `(isBW ? 0 : 1) | (firstChunk ? 2 : 0) | (useRLE ? 4 : 0)` whenever the firmware reports `rle=1` in `mtu=...` (even if an incompressible plane sends raw bytes with `useRLE=false`). Legacy `0x0F`/`0xFF`/`0x00`/`0xF0` headers are only for older firmwares with `rle=0`.
3. **Dynamic `bat=` battery reporting:** Open-source `EPD-nRF5` does not emit `bat=` over BLE, and some commercial firmwares may or may not emit `bat=<mV>` in `t=<ts> ...`. The renderer displays voltage + battery icon only when `BatteryMv > 0`.

### BLE GATT Protocol (`NRF_EPD_9D05`, GR5513 `v1.10-gr5513`, SSD1619 driver `02`)
- **Service UUID:** `62750001-d828-918d-fb46-b6c11c675aec`
- **Command / Data / Notify Characteristic UUID:** `62750002-d828-918d-fb46-b6c11c675aec`
- **Version Read Characteristic UUID:** `62750003-d828-918d-fb46-b6c11c675aec`
- **Connect & Handshake:**
  1. Scan for device matching configured name (`NRF_EPD_9D05`) or MAC address, connect, discover service & characteristics.
  2. Enable notifications on `62750002` (first raw notification = `epd_config_t`; subsequent UTF-8 notifications include `mtu=<n> [rle=0|1] [intl=<m>]`, `t=<unixSec> [bat=<mv>] [sync]`, `slots=<count> [<usedMask>] [<activeSlot>]`, `err=<msg>`).
  3. Read `62750003` (UTF-8 version string when len > 1, else 1-byte `0x%02x`).
  4. Write `[0x01]` (`INIT`) with response; wait up to `1200ms` (returning early ~250ms after `t=` arrives) for notifications.
  5. Do **NOT** send `SET_TIME (0x20)`.
- **Image Upload Sequence (400×300 BWR = 15,000B BW + 15,000B Red):**
  1. If firmware reported `slots > 0` and configured `slot >= 0`: write `SET_SLOT` `[0x31, 0x00, byte(slot)]` with response.
  2. Write `INIT` `[0x01]` with response, sleep `200ms`.
  3. Send BW plane chunks via `WRITE_IMG` (`0x30`), then Red plane chunks via `WRITE_IMG` (`0x30`).
     - Chunk max payload `c = effectiveMTU - 2` (default `mtu=20`, updated from device `mtu=` capped by negotiated ATT `MTU - 3`).
     - Flow control per plane: send `interleavedCount` (default `10`, capped at `50` from `intl=`) chunks with `WriteWithoutResponse`, then 1 chunk with `Write` (with response), repeating.
  4. Sleep `300ms`.
  5. If `slots > 0` and `slot >= 0`: write `SET_SLOT` `[0x31, 0x01, byte(slot)]` with response.
  6. Write `REFRESH` `[0x05]` with response.
  7. Disconnect.
  8. On `err=busy`, retry once after `20s`.
- **SSD1619 BWR Bit Packing (400×300, row-major MSB-first, 50 bytes/row):**
  - BW plane (15,000B): `1` = White, `0` = Black (`round(0.299R + 0.587G + 0.114B) >= 140 ? 1 : 0`).
  - Red plane (15,000B): `0` = Red, `1` = Non-Red (`(R > 160 && R > G && R > B) ? 0 : 1`).
- **Image Tuning Pipeline (`epdiy.cn` parity):**
  - Brightness: `C' = clamp(C + 128*(brightness - 1), 0, 255)`
  - Contrast: `C' = clamp((C - 128)*contrast + 128, 0, 255)`
  - BWR quantization: Euclidean squared RGB distance to `{Black(0,0,0), White(255,255,255), Red(255,0,0)}`; BW quantization: luma `< 128`.
  - Dithering: `none`, `floydSteinberg`, `atkinson`, `bayer` (8×8 ordered), `stucki`, `jarvis` (error scaled by `strength`).

### Font Handling
- Auto-detect crisp OS Chinese fonts (Windows: `C:\Windows\Fonts\msyh.ttc` / `msyhbd.ttc` / `simhei.ttf`; Linux: Noto Sans CJK / WenQuanYi Zen Hei / Micro Hei), with optional `font_path` override in `config.json`.

### Package Structure
- `cmd/nrf-epd-ink/main.go` — entrypoint, CLI flags (`-config`, `-state`, `-data`, `-addr`, `-ble-test`, `-ble-test-push`, `-device`, `-mac`), signal handling.
- `internal/config/` — `config.json` & `state.json` persistence, thread-safe access.
- `internal/vikunja/` — REST API v1 client (`GET /api/v1/projects`, `GET /api/v1/tasks/all`), filtering & sorting.
- `internal/holiday/` — `6tail/lunar-go` lunar/zodiac/week helper + `holiday-cn` fetcher & local JSON cache.
- `internal/render/` — `font.go`, `layout.go` (400×300 header/status/Todo drawing), `dither.go` (brightness/contrast/dithering/quantization/crop), `encode.go` (BWR/BW plane packer + RLE compressor).
- `internal/ble/` — `tinygo.org/x/bluetooth` client, notification parser, `UploadImage`, `TestConnection`, single-flight mutex.
- `internal/scheduler/` — poll loop, midnight rollover timer, SHA-256 content-change dedup, in-memory log ring buffer.
- `internal/web/` — `net/http` API + `embed.FS` single-page Web UI (config, live preview & image tuning, manual push, custom image upload/crop, status/logs).

## 5. What's Left to the Builder
- Exact pixel spacing, font sizes, and icon drawing details within the 400×300 canvas (as long as all specified fields fit cleanly without overlap).
- Exact HTTP JSON payload field names and frontend styling of the embedded Web UI.
- Retry/backoff tuning on transient network or BLE scan errors.
- Comprehensive unit tests for Vikunja sorting/filtering, holiday/lunar formatting, dithering/encoding/RLE, BLE packet framing, scheduler dedup, and HTTP handlers.
