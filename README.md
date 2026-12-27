# epd-todo

一个纯 Go 编写、单二进制（`CGO_ENABLED=0`）的低功耗蓝牙（BLE）墨水屏待办看板守护进程。程序从自托管的 **Vikunja** 自动拉取未完成任务，结合公历/农历/节气与中国法定节假日调休信息渲染墨水屏画面（默认适配 4.2 寸 400×300 黑白红三色价签/日历墨水屏 `NRF_EPD_9D05`），并在内容发生变化时通过蓝牙按需推图刷新。

同时内置本地 Web 管理台，支持实时三色量化预览、抖动调参、Vikunja 项目过滤以及自定义图片裁剪推送，全程无需依赖 Chrome、Playwright 或 Python 运行时。

---

## 核心特性

- **纯 Go 单文件运行**：基于 `tinygo.org/x/bluetooth`（Windows 11 使用 WinRT，Linux 使用 BlueZ D-Bus），支持跨平台编译与零运行时依赖部署。
- **Windows 系统托盘与无黑框运行**：
  - 使用 `-ldflags="-H=windowsgui"` 编译后在后台静默运行，提供通知区域托盘图标与右键菜单（状态概览、打开管理界面、立即同步并推送、自动同步开关、开机自启动开关、查看运行日志、退出；左键单击托盘图标可直接打开管理界面）。
  - 支持单实例互斥锁：程序已在运行时再次双击启动将直接打开本地 Web 管理台。
  - 默认配置文件（`config.json`、`state.json`、`data/` 与 `epd-todo.log`）自动定位到 `.exe` 同级目录，写入当前用户注册表开机自启动后无需人工切换工作目录。
  - Linux 等非 Windows 平台保持纯 Headless 模式，不编译托盘依赖，标准输出/错误日志可直接由 `systemd` / `journald` 托管。
- **日历风格 Todo 看板布局**：
  - **顶部信息栏**：公历月日与星期、干支年份/生肖/节气、农历月日与 ISO 周数（由 `lunar-go` 本地计算），以及固件上报时的实时电池电压与电量图标、设备名称。
  - **红黑状态条**：左侧显示当日节假日/调休/周末/工作日徽章（如 `元旦·休`、`春节·班`、`周六·休`、`工作日`），右侧显示待办总数、下一法定节假日倒计时与最近同步时间。
  - **待办任务列表**：展示复选框、项目标签（如 `[工作]`）、优先级标记（`!低`、`!中`、`!高`、`!急`、`!立刻`）、自动省略截断的标题及右对齐相对截止时间（`逾期X天`、`今天`、`明天`、`X天内`）；逾期、今日到期及高优先级任务自动以红色墨水高亮显示。
- **法定节假日自动同步与离线降级**：自动从 `NateScarlet/holiday-cn`（jsDelivr CDN + GitHub Raw 备用）拉取当年与次年数据并原子缓存至 `data/holidays-{year}.json`；离线或拉取失败时自动退化为常规周末/工作日判定。
- **省电按需蓝牙刷新策略**：
  - 按配置的轮询间隔定时拉取任务，并在每日本地时间 `00:01` 自动触发跨天刷新。
  - 对日期、节假日状态、可见待办列表及画质调参计算 SHA-256 摘要（刻意忽略电量电压与 `HH:MM` 时间戳），**仅当显示内容实际变化或手动触发推送时才连接蓝牙**。
  - 推图前先完成蓝牙 `INIT` 握手以获取最新电压与设备能力（MTU、RLE 压缩、Slot 槽位），再渲染最终像素并上传；推图时不发送 `SET_TIME (0x20)` 指令，避免部分固件切回原厂日历模式；发送 `REFRESH (0x05)` 后维持连接约 25 秒等待三色刷新完成再断开，遇到 `err=busy` 时自动等待 20 秒后重试一次。
- **内嵌 Web 管理台（默认 `http://127.0.0.1:8080`）**：
  - **Todo 预览与调参**：实时查看经过实际亮度、对比度、抖动算法与 BWR/BW 量化后的像素级预览图，支持 `400×300`、`800×480`、`648×480` 等画布尺寸、6 种抖动算法及即时同步/蓝牙连接测试。
  - **同步与设备配置**：可视化配置 Vikunja 地址与 Token、HTTP/SOCKS5 代理、动态拉取并勾选目标项目、轮询间隔、自动同步开关、BLE 设备名/MAC、Flash 槽位与字体路径。
  - **自定义图片推送**：支持上传 PNG / JPG / GIF / BMP / WEBP 图片，提供交互式裁剪与独立的亮度/对比度/抖动调参并单次推送，**不会修改** Todo 模式的持久化配置或自动同步状态。
  - **运行状态与日志**：实时展示最近同步时间、推图时间、固件版本、电池电压、错误状态与内存日志流。
- **跨平台中文字体自动探测**：Windows 自动探测微软雅黑/黑体/宋体（`msyh.ttc`、`msyhbd.ttc`、`simhei.ttf`、`simsun.ttc`），Linux 自动探测 Noto Sans CJK / 文泉驿正黑 / 微米黑，也可通过 `font_path` 指定自定义字体。

---

## 环境要求与编译

### 环境要求

- **Go**：1.27 及以上（参见 `go.mod`）
- **操作系统与蓝牙**：
  - **Windows 11**：需开启系统蓝牙适配器（内置 WinRT 后端）。
  - **Linux（x86_64 / arm64）**：需运行 BlueZ 并确保当前用户拥有访问蓝牙 D-Bus 的权限；建议安装中文字体（如 `fonts-noto-cjk` 或 `fonts-wqy-zenhei`）。

### 编译与测试

**Windows（PowerShell，无控制台黑框托盘版）：**

```powershell
$env:CGO_ENABLED="0"
go build -ldflags="-H=windowsgui" -o epd-todo.exe ./cmd/epd-todo
```

> 若需调试时临时保留控制台输出，可去掉 `-ldflags="-H=windowsgui"`。

**Linux（可在 Linux 本机或 Windows 上交叉编译，纯 Headless 守护进程）：**

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o epd-todo-linux ./cmd/epd-todo
```

**运行单元测试：**

```powershell
go test ./...
```

---

## 快速开始

### 1. 启动服务

Windows：

直接双击 `epd-todo.exe`（或运行 `.\epd-todo.exe`），程序将在系统托盘静默运行，可在托盘图标上右键打开管理界面、触发推送、开关自动同步/开机自启动或查看 `epd-todo.log`；若程序已在运行，再次双击将直接打开浏览器管理页。

Linux（适合搭配 `systemd` service 运行）：

```bash
./epd-todo-linux
```

首次启动时若不存在 `config.json`，程序会使用默认配置启动并在保存配置后自动生成 `config.json` 与 `state.json`。Windows 下未显式传入 `-config`/`-state`/`-data`/`-log` 时，默认读写 `.exe` 所在目录（`go run` 临时构建目录除外）。

### 2. 打开 Web 管理台完成配置

在浏览器访问默认地址 `http://127.0.0.1:8080`：

1. 切换到 **「同步与设备配置」** 标签页：
   - 填写 **Vikunja 服务地址**（例如 `https://todo.example.com`）和 **API Token**（`tk_...`）。
   - 如网络需要代理，可填写 **代理地址**（支持 `http://`、`https://`、`socks5://`、`socks5h://`）。
   - 点击 **「加载项目列表」**，勾选需要展示在墨水屏上的 Vikunja 项目（不勾选则显示全部可访问项目）。
   - 确认 **BLE 广播设备名**（默认 `NRF_EPD_9D05`）或填写 **BLE MAC 地址**、**Flash 图片槽位**（默认 `0`，填 `-1` 表示不使用槽位）及轮询间隔。
   - 点击 **「保存全部配置」**。
2. 切回 **「Todo 预览与调参」** 标签页：
   - 检查右侧 **「实时画面预览」** 效果，必要时调整画布尺寸、颜色模式或抖动参数并保存。
   - 点击 **「测试蓝牙连接」** 验证电脑与墨水屏的 BLE 握手、版本、MTU、电量及槽位读取是否正常。
   - 点击 **「立即同步并推送」** 将当前待办画面下发至墨水屏。
3. 如需临时展示照片或海报，可在 **「自定义图片推送」** 标签页上传图片、框选裁剪区域并单独调整抖动与对比度后直接推送。

---

## 命令行参数与 BLE 诊断

### 参数说明

| 参数 | 默认值 | 说明 |
| --- | --- | --- |
| `-config` | `config.json` | 配置文件路径（Windows 未指定时默认位于 `.exe` 同级目录） |
| `-state` | `state.json` | 运行时状态持久化文件路径（Windows 未指定时默认位于 `.exe` 同级目录） |
| `-data` | `data` | 节假日 JSON 缓存目录（Windows 未指定时默认位于 `.exe` 同级目录） |
| `-log` | `""` | 日志文件路径；Windows 未指定时默认写入 `.exe` 同级 `epd-todo.log`（超过 2 MiB 时下次启动自动轮转覆盖），Linux 默认输出到 `stderr`（传入 `-` 可强制输出到 `stderr`） |
| `-addr` | `""` | 覆盖配置文件中的 HTTP 监听地址（例如 `127.0.0.1:8080`） |
| `-ble-scan` | `false` | 扫描附近 BLE 广播设备，打印 JSON 结果后退出 |
| `-ble-test` | `false` | 连接指定 BLE 墨水屏并打印设备信息及原始通知后退出（不刷屏） |
| `-ble-test-push` | `false` | 向指定 BLE 墨水屏推送一张 400×300 BWR 测试图案后退出 |
| `-device` | `NRF_EPD_9D05` | 诊断模式使用的 BLE 设备广播名称 |
| `-mac` | `""` | 诊断模式使用的 BLE MAC 地址（可选） |
| `-slot` | `0` | 诊断模式使用的 Flash 槽位索引 |
| `-timeout` | `120s` | 诊断模式 BLE 操作超时时间（`-ble-scan` 未显式指定时默认 `15s`） |

### 常用诊断命令

> Windows 无黑框版本（`-H=windowsgui`）在终端下不会回显控制台文本，所有诊断 JSON 结果与错误会同步写入日志文件（默认为 `.exe` 同级 `epd-todo.log`），也支持通过重定向 `.\epd-todo.exe -ble-scan > scan.json` 输出到文件。

```powershell
# 1. 扫描周围 BLE 设备，确认设备名称与 MAC 地址
.\epd-todo.exe -ble-scan

# 2. 测试连接并查看固件版本、MTU、RLE 支持、槽位与原始通知
.\epd-todo.exe -ble-test -device NRF_EPD_9D05

# 3. 推送 400x300 三色测试图案验证链路与像素编码
.\epd-todo.exe -ble-test-push -device NRF_EPD_9D05 -slot 0
```

若通过设备名匹配不稳定，可补充 `-mac A0:A3:B8:2D:9D:05` 指定 MAC 地址。

---

## 配置文件说明（`config.json`）

`config.json` 可通过 Web UI 自动生成和更新，也可手动编辑后重启程序。以下为完整配置示例（已脱敏）：

```json
{
  "listen_addr": "127.0.0.1:8080",
  "auto_sync": true,
  "poll_interval_minutes": 15,
  "device_name": "NRF_EPD_9D05",
  "device_address": "",
  "slot": 0,
  "vikunja_url": "https://todo.example.com",
  "vikunja_token": "tk_your_api_token_here",
  "proxy_url": "",
  "project_ids": [],
  "max_tasks": 8,
  "font_path": "",
  "image": {
    "width": 400,
    "height": 300,
    "color_mode": "BWR",
    "dither": "none",
    "strength": 1.0,
    "brightness": 1.0,
    "contrast": 1.0
  }
}
```

### 字段与取值范围

| 字段 | 默认值 | 允许范围 / 说明 |
| --- | --- | --- |
| `listen_addr` | `"127.0.0.1:8080"` | Web 管理台 HTTP 监听地址 |
| `auto_sync` | `true` | 是否开启启动同步、定时轮询与零点自动推图 |
| `poll_interval_minutes` | `15` | Vikunja 轮询间隔（分钟），范围 `1` ~ `1440` |
| `device_name` | `"NRF_EPD_9D05"` | 目标 BLE 设备广播名 |
| `device_address` | `""` | 目标 BLE MAC 地址（可选，留空则按设备名或服务 UUID 匹配） |
| `slot` | `0` | 设备 Flash 槽位索引，范围 `-1` ~ `15`（`-1` 表示不发送槽位切换） |
| `vikunja_url` | `""` | Vikunja 服务根地址 |
| `vikunja_token` | `""` | Vikunja API Bearer Token（`tk_...`） |
| `proxy_url` | `""` | 可选代理 URL，支持 `http` / `https` / `socks5` / `socks5h` |
| `project_ids` | `[]` | 需展示的 Vikunja 项目 ID 列表；为空表示全部项目 |
| `max_tasks` | `8` | 屏幕最多展示的待办条数，范围 `1` ~ `20`（会随画布高度自适应约束） |
| `font_path` | `""` | 自定义 `.ttf` / `.otf` / `.ttc` 字体路径；留空自动探测系统字体 |
| `image.width` / `image.height` | `400` / `300` | 输出画布宽高（像素），范围 `1` ~ `2000` |
| `image.color_mode` | `"BWR"` | 颜色模式：`BWR`（黑白红三色）或 `BW`（黑白） |
| `image.dither` | `"none"` | 抖动算法：`none`、`floydSteinberg`、`atkinson`、`bayer`、`stucki`、`jarvis` |
| `image.strength` | `1.0` | 抖动强度，范围 `0.0` ~ `2.0` |
| `image.brightness` | `1.0` | 亮度系数，范围 `0.5` ~ `1.5` |
| `image.contrast` | `1.0` | 对比度系数，范围 `0.5` ~ `2.0` |

> 注意：`config.json` 中包含 Vikunja API Token，`.gitignore` 已默认忽略 `config.json`、`state.json` 及 `data/`，请勿将其提交至公共仓库。

---

## HTTP API 一览

Web 管理台底层通过以下本地 HTTP 接口与守护进程交互：

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/config` | 获取当前 `config.json` 配置 |
| `PUT /api/config` | 校验并原子保存配置，同时清理预览任务缓存 |
| `GET /api/vikunja/projects` | 查询 Vikunja 项目列表（支持临时传入 `url`、`token`、`proxy` 查询参数） |
| `GET /api/preview.png` | 生成并返回当前看板的三色量化 PNG 预览图（支持通过查询参数临时覆盖调参） |
| `POST /api/push` | 强制执行一次 Vikunja 同步并推送至蓝牙墨水屏 |
| `POST /api/push-image` | 上传自定义图片（`multipart/form-data`，字段 `file` 与裁剪/调参参数）并直接推图 |
| `POST /api/ble/test` | 连接蓝牙设备并读取固件版本、MTU、电量、槽位与原始通知 |
| `POST /api/holidays/refresh` | 强制刷新当年及次年的中国法定节假日 JSON 缓存 |
| `GET /api/status` | 返回运行状态（`state`）、`auto_sync` 标志及最近 100 条运行日志 |

---

## 项目结构

```text
nrf-epd-ink/
├── cmd/
│   └── epd-todo/
│       ├── main.go                 # 程序入口、路径解析、单实例调度与 BLE 诊断模式
│       ├── logging.go              # 日志文件写入/轮转、诊断输出与托盘状态格式化
│       ├── platform_windows.go     # Windows 基准目录、Named Mutex 单实例锁与 ShellExecute
│       ├── autostart_windows.go    # Windows 当前用户注册表开机自启动管理
│       ├── tray_windows.go         # Windows 系统托盘图标与右键菜单事件循环
│       ├── platform_other.go       # Linux / 非 Windows 平台 Headless 运行循环
│       └── icon.ico                # 内嵌多分辨率托盘图标（16×16 / 32×32）
├── internal/
│   ├── ble/                    # tinygo BLE GATT 会话、通知解析、RLE 分包与协议控制
│   ├── config/                 # config.json / state.json 校验、原子读写与 HTTP 代理客户端
│   ├── holiday/                # lunar-go 农历/节气计算与 holiday-cn 节假日缓存服务
│   ├── render/                 # 字体加载、400x300 看板排版、抖动量化与 SSD1619 位平面编码
│   ├── scheduler/              # 轮询调度、00:01 跨天刷新、SHA-256 摘要去重与日志缓冲
│   ├── vikunja/                # Vikunja REST API v1 客户端、项目过滤与任务优先级排序
│   └── web/                    # HTTP 控制接口与 embed.FS 内嵌前端页面
├── data/                       # 运行时自动下载的年度节假日缓存（holidays-YYYY.json）
├── go.mod
└── go.sum
```

---

## 待办排序规则与常见问题

### 待办排序与高亮规则

未完成任务按以下优先级分桶排序：

1. **已逾期任务**：按截止日期从早到晚，其次按优先级降序。
2. **今日到期任务**：按优先级降序，其次按具体截止时间升序。
3. **中及以上优先级任务（优先级 ≥ 2）**：按优先级降序，有截止日期优先于无截止日期。
4. **近期即将到期任务**：按截止日期升序，其次按优先级降序。
5. **无截止日期且低优先级任务**：按优先级降序。

上述各分组内均以任务 `ID` 升序作为最终稳定排序依据。所有**已逾期**、**今日到期**或**优先级 ≥ 3（高/急/立刻）**的任务将以红色墨水绘制整行；优先级为 2（`!中`）时仅优先级标记以红色高亮。

### 常见问题

- **BLE 扫描不到设备或连接超时**：墨水屏低功耗广播间隔可能较长，程序已配置 35 秒单次连接超时与自动重连；请确保设备未同时被手机 App 或网页端占用连接，也可尝试在配置中显式填写设备的 MAC 地址。
- **屏幕电量图标未显示**：不同版本固件并非都会在蓝牙通知中上报 `bat=<mV>`。仅当设备实际返回有效的毫伏数值时，右上角才会绘制电压与电量图标。
- **Linux 下启动报找不到中文字体**：请安装常见开源中文字体（例如 Debian/Ubuntu 可安装 `fonts-noto-cjk` 或 `fonts-wqy-zenhei`），或在 `config.json` 中设置 `font_path` 指向本地 `.ttf` / `.otf` / `.ttc` 字体文件。
- **推图后等待较长时间才返回成功**：这是正常现象。为了防止提前断开蓝牙导致部分固件立即进入休眠并切断墨水屏供电，客户端在发送 `REFRESH` 指令后会保持连接等待约 25 秒让三色波形刷新完成。
