const $ = (id) => document.getElementById(id);

let currentConfig = null;
let loadedProjects = [];
let customImageObj = null;

function showToast(msg, isErr = false) {
  const el = $("toast");
  el.textContent = msg;
  el.className = isErr ? "toast err" : "toast";
}

function parseSize(val) {
  const [w, h] = val.split("x").map((n) => parseInt(n, 10));
  return { width: w || 400, height: h || 300 };
}

function formatTime(iso) {
  if (!iso || iso.startsWith("0001-")) return "—";
  const d = new Date(iso);
  return isNaN(d.getTime()) ? iso : d.toLocaleString("zh-CN", { hour12: false });
}

// Tabs
document.querySelectorAll(".tab").forEach((btn) => {
  btn.addEventListener("click", () => {
    document.querySelectorAll(".tab").forEach((b) => b.classList.remove("active"));
    document.querySelectorAll(".panel").forEach((p) => p.classList.remove("active"));
    btn.classList.add("active");
    $("tab-" + btn.dataset.tab).classList.add("active");
  });
});

async function apiJSON(url, opts = {}) {
  const resp = await fetch(url, opts);
  const data = await resp.json().catch(() => ({}));
  if (!resp.ok) {
    throw new Error(data.error || `HTTP ${resp.status}`);
  }
  return data;
}

function updateTodoPreview() {
  const sz = parseSize($("todo-size").value);
  const qs = new URLSearchParams({
    width: String(sz.width),
    height: String(sz.height),
    colorMode: $("todo-color").value,
    dither: $("todo-dither").value,
    strength: $("todo-strength").value,
    brightness: $("todo-brightness").value,
    contrast: $("todo-contrast").value,
    _t: String(Date.now()),
  });
  $("todo-preview").src = "/api/preview.png?" + qs.toString();
}

function syncRangeLabels() {
  $("val-todo-strength").textContent = Number($("todo-strength").value).toFixed(1);
  $("val-todo-brightness").textContent = Number($("todo-brightness").value).toFixed(2);
  $("val-todo-contrast").textContent = Number($("todo-contrast").value).toFixed(2);
  $("val-custom-strength").textContent = Number($("custom-strength").value).toFixed(1);
  $("val-custom-brightness").textContent = Number($("custom-brightness").value).toFixed(2);
  $("val-custom-contrast").textContent = Number($("custom-contrast").value).toFixed(2);
}

["todo-size", "todo-color", "todo-dither", "todo-strength", "todo-brightness", "todo-contrast"].forEach((id) => {
  $(id).addEventListener("input", () => {
    syncRangeLabels();
    updateTodoPreview();
  });
});

["custom-strength", "custom-brightness", "custom-contrast"].forEach((id) => {
  $(id).addEventListener("input", syncRangeLabels);
});

function renderProjectCheckboxes(projects, selectedIDs) {
  const box = $("project-list");
  if (!projects || projects.length === 0) {
    box.innerHTML = `<span class="muted">未找到 Vikunja 项目</span>`;
    return;
  }
  const set = new Set(selectedIDs || []);
  box.innerHTML = "";
  projects.forEach((p) => {
    const lbl = document.createElement("label");
    lbl.className = "project-chip";
    const cb = document.createElement("input");
    cb.type = "checkbox";
    cb.value = String(p.id);
    cb.checked = set.has(p.id);
    lbl.appendChild(cb);
    lbl.appendChild(document.createTextNode(p.title));
    box.appendChild(lbl);
  });
}

function selectedProjectIDs() {
  const out = [];
  $("project-list").querySelectorAll('input[type="checkbox"]:checked').forEach((cb) => {
    out.push(parseInt(cb.value, 10));
  });
  return out;
}

function applyConfigToForm(cfg) {
  currentConfig = cfg;
  $("cfg-vikunja-url").value = cfg.vikunja_url || "";
  $("cfg-vikunja-token").value = cfg.vikunja_token || "";
  $("cfg-proxy-url").value = cfg.proxy_url || "";
  $("cfg-max-tasks").value = cfg.max_tasks || 8;
  $("cfg-poll-min").value = cfg.poll_interval_minutes || 15;
  $("cfg-auto-sync").checked = !!cfg.auto_sync;
  $("cfg-dev-name").value = cfg.device_name || "";
  $("cfg-dev-mac").value = cfg.device_address || "";
  $("cfg-slot").value = cfg.slot ?? 0;
  $("cfg-listen").value = cfg.listen_addr || "127.0.0.1:8080";
  $("cfg-font-path").value = cfg.font_path || "";

  const img = cfg.image || {};
  const sizeKey = `${img.width || 400}x${img.height || 300}`;
  if ([...$("todo-size").options].some((o) => o.value === sizeKey)) {
    $("todo-size").value = sizeKey;
  }
  $("todo-color").value = img.color_mode || "BWR";
  $("todo-dither").value = img.dither || "none";
  $("todo-strength").value = img.strength ?? 1.0;
  $("todo-brightness").value = img.brightness ?? 1.0;
  $("todo-contrast").value = img.contrast ?? 1.0;

  $("pill-device").textContent = cfg.device_name || cfg.device_address || "未设置设备";
  syncRangeLabels();
  updateTodoPreview();
}

function collectConfigFromForm() {
  const sz = parseSize($("todo-size").value);
  return {
    listen_addr: $("cfg-listen").value.trim() || "127.0.0.1:8080",
    auto_sync: $("cfg-auto-sync").checked,
    poll_interval_minutes: parseInt($("cfg-poll-min").value, 10) || 15,
    device_name: $("cfg-dev-name").value.trim(),
    device_address: $("cfg-dev-mac").value.trim(),
    slot: parseInt($("cfg-slot").value, 10),
    vikunja_url: $("cfg-vikunja-url").value.trim(),
    vikunja_token: $("cfg-vikunja-token").value.trim(),
    proxy_url: $("cfg-proxy-url").value.trim(),
    project_ids: loadedProjects.length > 0 ? selectedProjectIDs() : (currentConfig?.project_ids || []),
    max_tasks: parseInt($("cfg-max-tasks").value, 10) || 8,
    font_path: $("cfg-font-path").value.trim(),
    image: {
      width: sz.width,
      height: sz.height,
      color_mode: $("todo-color").value,
      dither: $("todo-dither").value,
      strength: parseFloat($("todo-strength").value),
      brightness: parseFloat($("todo-brightness").value),
      contrast: parseFloat($("todo-contrast").value),
    },
  };
}

async function saveConfig(msg = "配置已保存") {
  const payload = collectConfigFromForm();
  const saved = await apiJSON("/api/config", {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(payload),
  });
  applyConfigToForm(saved);
  await refreshStatus();
  showToast(msg);
}

async function loadProjects() {
  const qs = new URLSearchParams({
    url: $("cfg-vikunja-url").value.trim(),
    token: $("cfg-vikunja-token").value.trim(),
    proxy: $("cfg-proxy-url").value.trim(),
  });
  const projects = await apiJSON("/api/vikunja/projects?" + qs.toString());
  loadedProjects = projects;
  renderProjectCheckboxes(projects, currentConfig?.project_ids || []);
  showToast(`已加载 ${projects.length} 个项目`);
}

async function refreshStatus() {
  const st = await apiJSON("/api/status");
  const s = st.state || {};
  const pill = $("pill-sync");
  pill.textContent = st.auto_sync ? "自动同步已开启" : "自动同步已暂停";
  pill.className = st.auto_sync ? "pill" : "pill pill-warn";

  const batt = s.last_battery_mv > 0 ? `${(s.last_battery_mv / 1000).toFixed(2)}V` : "固件未上报";
  const items = [
    ["设备版本", s.last_device_version || "—"],
    ["槽位数量", s.last_slot_count > 0 ? String(s.last_slot_count) : "—"],
    ["电池电压", batt],
    ["上次同步", formatTime(s.last_sync_at)],
    ["上次推图", formatTime(s.last_push_at)],
    ["最近错误", s.last_error || "无"],
  ];
  $("status-summary").innerHTML = items
    .map(([k, v]) => `<div class="status-item"><span class="k">${k}</span><span class="v">${escapeHtml(v)}</span></div>`)
    .join("");

  const logs = (st.logs || []).slice().reverse().map((l) => {
    const t = new Date(l.time).toLocaleTimeString("zh-CN", { hour12: false });
    return `[${t}] [${l.level}] ${l.message}`;
  });
  $("log-box").textContent = logs.join("\n") || "暂无日志";
}

function escapeHtml(str) {
  return String(str)
    .replaceAll("&", "&amp;")
    .replaceAll("<", "&lt;")
    .replaceAll(">", "&gt;");
}

// Button handlers
$("btn-refresh-preview").addEventListener("click", updateTodoPreview);
$("btn-save-tune").addEventListener("click", () => saveConfig("Todo 调参已保存").catch((e) => showToast(e.message, true)));
$("btn-save-config").addEventListener("click", () => saveConfig("全部配置已保存").catch((e) => showToast(e.message, true)));

$("btn-reset-tune").addEventListener("click", () => {
  $("todo-size").value = "400x300";
  $("todo-color").value = "BWR";
  $("todo-dither").value = "none";
  $("todo-strength").value = "1.0";
  $("todo-brightness").value = "1.0";
  $("todo-contrast").value = "1.0";
  syncRangeLabels();
  updateTodoPreview();
});

$("btn-load-projects").addEventListener("click", () => loadProjects().catch((e) => showToast(e.message, true)));

$("btn-push-now").addEventListener("click", async () => {
  const btn = $("btn-push-now");
  btn.disabled = true;
  showToast("正在连接蓝牙并推送（低功耗广播可能需要 20~30 秒）...");
  try {
    await apiJSON("/api/push", { method: "POST" });
    await refreshStatus();
    updateTodoPreview();
    showToast("Todo 画面已推送到墨水屏！");
  } catch (e) {
    await refreshStatus();
    showToast("推送失败: " + e.message, true);
  } finally {
    btn.disabled = false;
  }
});

$("btn-ble-test").addEventListener("click", async () => {
  const btn = $("btn-ble-test");
  btn.disabled = true;
  showToast("正在扫描并连接蓝牙设备...");
  try {
    const info = await apiJSON("/api/ble/test", { method: "POST" });
    await refreshStatus();
    showToast(`蓝牙连接成功: ${info.name} (${info.version}), MTU=${info.mtu}, 槽位=${info.slot_count}`);
  } catch (e) {
    await refreshStatus();
    showToast("蓝牙测试失败: " + e.message, true);
  } finally {
    btn.disabled = false;
  }
});

$("btn-refresh-holidays").addEventListener("click", async () => {
  try {
    await apiJSON("/api/holidays/refresh", { method: "POST" });
    updateTodoPreview();
    showToast("节假日缓存已更新");
  } catch (e) {
    showToast("节假日更新失败: " + e.message, true);
  }
});

// Custom image crop preview
function resetCropBox() {
  if (!customImageObj) return;
  const sz = parseSize($("custom-size").value);
  const aspect = sz.width / sz.height;
  const iw = customImageObj.width;
  const ih = customImageObj.height;
  let cw = iw;
  let ch = Math.round(iw / aspect);
  if (ch > ih) {
    ch = ih;
    cw = Math.round(ih * aspect);
  }
  $("crop-x").value = Math.floor((iw - cw) / 2);
  $("crop-y").value = Math.floor((ih - ch) / 2);
  $("crop-w").value = cw;
  $("crop-h").value = ch;
  drawCustomCropPreview();
}

function drawCustomCropPreview() {
  const canvas = $("custom-crop-canvas");
  const sz = parseSize($("custom-size").value);
  canvas.width = sz.width;
  canvas.height = sz.height;
  const ctx = canvas.getContext("2d");
  ctx.fillStyle = "#fff";
  ctx.fillRect(0, 0, canvas.width, canvas.height);
  if (!customImageObj) return;
  const cx = parseInt($("crop-x").value, 10) || 0;
  const cy = parseInt($("crop-y").value, 10) || 0;
  const cw = parseInt($("crop-w").value, 10) || customImageObj.width;
  const ch = parseInt($("crop-h").value, 10) || customImageObj.height;
  ctx.drawImage(customImageObj, cx, cy, cw, ch, 0, 0, canvas.width, canvas.height);
}

$("custom-file").addEventListener("change", (ev) => {
  const f = ev.target.files?.[0];
  if (!f) return;
  const img = new Image();
  img.onload = () => {
    customImageObj = img;
    resetCropBox();
  };
  img.src = URL.createObjectURL(f);
});

["crop-x", "crop-y", "crop-w", "crop-h", "custom-size"].forEach((id) => {
  $(id).addEventListener("input", drawCustomCropPreview);
});
$("btn-crop-reset").addEventListener("click", resetCropBox);

$("btn-push-custom").addEventListener("click", async () => {
  const f = $("custom-file").files?.[0];
  if (!f) {
    showToast("请先选择一张图片", true);
    return;
  }
  const btn = $("btn-push-custom");
  btn.disabled = true;
  showToast("正在处理并推送自定义图片...");
  try {
    const sz = parseSize($("custom-size").value);
    const fd = new FormData();
    fd.append("file", f);
    fd.append("width", String(sz.width));
    fd.append("height", String(sz.height));
    fd.append("colorMode", $("custom-color").value);
    fd.append("dither", $("custom-dither").value);
    fd.append("strength", $("custom-strength").value);
    fd.append("brightness", $("custom-brightness").value);
    fd.append("contrast", $("custom-contrast").value);
    fd.append("cropX", $("crop-x").value);
    fd.append("cropY", $("crop-y").value);
    fd.append("cropW", $("crop-w").value);
    fd.append("cropH", $("crop-h").value);

    await apiJSON("/api/push-image", { method: "POST", body: fd });
    await refreshStatus();
    showToast("自定义图片已推送到墨水屏！");
  } catch (e) {
    await refreshStatus();
    showToast("推送失败: " + e.message, true);
  } finally {
    btn.disabled = false;
  }
});

// Boot
(async function init() {
  try {
    const cfg = await apiJSON("/api/config");
    applyConfigToForm(cfg);
    if (cfg.vikunja_url && cfg.vikunja_token) {
      loadProjects().catch(() => {});
    }
    await refreshStatus();
  } catch (e) {
    showToast("初始化失败: " + e.message, true);
  }
  setInterval(() => refreshStatus().catch(() => {}), 5000);
})();
