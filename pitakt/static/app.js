"use strict";

const byId = (id) => document.getElementById(id);
const theme = byId("theme");
const signIn = byId("signin");
const dashboard = byId("dashboard");
const status = byId("status");
const ranking = byId("ranking");
let sample;
let nextPoll;
let updating = false;
let sessionGeneration = 0;
const historyPanel = byId("history");
const historyCanvas = byId("history-chart");
const historyStatus = byId("history-status");
const historyMetric = byId("history-metric");
const historyRange = byId("history-range");
const metricLabels = {
  cpu: "CPU", temperature: "Temperature", ram: "Memory", swap: "Swap",
  disk: "Storage", download: "Download", upload: "Upload",
};
let historyData;
let historyRequest = 0;
let sendingTest = false;

function node(tag, value, className) {
  const element = document.createElement(tag);
  if (value !== undefined) element.textContent = value;
  if (className) element.className = className;
  return element;
}

function applyTheme(mode) {
  document.documentElement.dataset.theme = mode;
  theme.textContent = mode === "dark" ? "Light mode" : "Dark mode";
}
applyTheme(localStorage.getItem("pitakt-theme") ||
  (matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light"));
theme.addEventListener("click", () => {
  const mode = document.documentElement.dataset.theme === "dark" ? "light" : "dark";
  localStorage.setItem("pitakt-theme", mode);
  applyTheme(mode);
  drawHistory();
});

async function request(path, data) {
  const options = {signal: AbortSignal.timeout(6000)};
  if (data !== undefined) {
    options.method = "POST";
    options.headers = {"Content-Type": "application/json", "X-PiTakt": "1"};
    options.body = JSON.stringify(data);
  }
  return fetch("/api/" + path, options);
}

function showLogin() {
  sessionGeneration++;
  clearTimeout(nextPoll);
  sample = undefined;
  historyData = undefined;
  historyPanel.open = false;
  historyCanvas.hidden = true;
  byId("history-controls").hidden = true;
  historyStatus.textContent = "";
  byId("ntfy-panel").hidden = true;
  byId("ntfy-feedback").textContent = "";
  dashboard.hidden = true;
  byId("logout").hidden = true;
  signIn.hidden = false;
}

function showDashboard() {
  signIn.hidden = true;
  dashboard.hidden = false;
  byId("logout").hidden = false;
}

function units(value) {
  if (value == null) return "—";
  const labels = ["B", "KiB", "MiB", "GiB", "TiB"];
  let i = 0;
  while (value >= 1024 && i < labels.length - 1) {
    value /= 1024;
    i++;
  }
  return (i ? value.toFixed(1) : Math.round(value)) + " " + labels[i];
}

const pct = (value) => value == null ? "—" : value.toFixed(1) + "%";
const speed = (value) => value == null ? "—" : units(value) + "/s";
const state = (value) => ({true: "Detected", false: "Clear"})[value] ?? "Unavailable";

function historyValue(metric, value) {
  if (metric === "temperature") return value.toFixed(1) + " °C";
  if (metric === "download" || metric === "upload") return speed(value);
  return pct(value);
}

function drawHistory() {
  if (!historyData || !historyPanel.open || dashboard.hidden) return;
  const {start, end, rows, fields, bucket_seconds: bucket} = historyData;
  const metric = historyMetric.value;
  const column = fields.indexOf(metric) + 1;
  const points = column ? rows.filter((row) => Number.isFinite(row[column])) : [];
  historyCanvas.hidden = !points.length;
  if (!points.length) {
    historyStatus.textContent = "No recorded values for this metric and range.";
    return;
  }
  const values = points.map((row) => row[column]);
  const low = Math.min(...values);
  const high = Math.max(...values);
  const format = (value) => historyValue(metric, value);
  historyStatus.textContent = "Latest " + format(values.at(-1)) + " · Min " + format(low) +
    " · Max " + format(high) + " · " + points.length + " points";
  historyCanvas.setAttribute("aria-label", metricLabels[metric] + " history over " +
    historyRange.selectedOptions[0].textContent);

  const width = historyCanvas.clientWidth;
  const height = historyCanvas.clientHeight;
  if (!width || !height) return;
  const density = Math.min(devicePixelRatio || 1, 2);
  historyCanvas.width = Math.round(width * density);
  historyCanvas.height = Math.round(height * density);
  const ctx = historyCanvas.getContext("2d");
  if (!ctx) return;
  ctx.scale(density, density);
  const styles = getComputedStyle(historyCanvas);
  const left = 73, right = width - 8, top = 12, bottom = height - 31;
  const lower = ["cpu", "ram", "swap", "disk"].includes(metric) ? 0 : low;
  const upper = ["cpu", "ram", "swap", "disk"].includes(metric) ? 100 : Math.max(high, lower + 1);
  ctx.font = "11px system-ui, sans-serif";
  ctx.fillStyle = styles.getPropertyValue("--muted");
  ctx.strokeStyle = styles.getPropertyValue("--line");
  for (let step = 0; step < 3; step++) {
    const ratio = step / 2;
    const y = top + (bottom - top) * ratio;
    ctx.beginPath();
    ctx.moveTo(left, y);
    ctx.lineTo(right, y);
    ctx.stroke();
    ctx.fillText(format(upper - (upper - lower) * ratio), 0, y + 4, left - 5);
  }
  const stamp = new Intl.DateTimeFormat(undefined, historyRange.value === "1h" ?
    {hour: "2-digit", minute: "2-digit"} : {month: "short", day: "numeric"});
  ctx.fillText(stamp.format(start * 1000), left, height - 7);
  ctx.textAlign = "right";
  ctx.fillText(stamp.format(end * 1000), right, height - 7);
  ctx.strokeStyle = ctx.fillStyle = styles.getPropertyValue("--accent");
  ctx.lineWidth = 2;
  ctx.beginPath();
  let previous = -2;
  for (const point of points) {
    const x = left + (right - left) * (point[0] - start) / Math.max(1, end - start);
    const y = bottom - (bottom - top) * (point[column] - lower) / (upper - lower);
    const index = Math.floor((point[0] - start) / bucket);
    if (index === previous + 1) ctx.lineTo(x, y);
    else ctx.moveTo(x, y);
    ctx.fillRect(x - 1.5, y - 1.5, 3, 3);
    previous = index;
  }
  ctx.stroke();
}

async function loadHistory() {
  const id = ++historyRequest;
  const generation = sessionGeneration;
  const isCurrent = () => id === historyRequest && generation === sessionGeneration && historyPanel.open;
  historyData = undefined;
  historyCanvas.hidden = true;
  historyStatus.textContent = "Loading history…";
  try {
    const result = await request("history?range=" + encodeURIComponent(historyRange.value));
    if (!isCurrent()) return;
    if (result.status === 401) {
      showLogin();
      return;
    }
    if (!result.ok) throw new Error("History unavailable");
    const payload = await result.json();
    if (!isCurrent()) return;
    byId("history-controls").hidden = !payload.enabled;
    if (!payload.enabled) {
      historyStatus.textContent = "History recording is off. Enable it in config.toml and restart PiTakt.";
      return;
    }
    const selected = historyMetric.value;
    historyMetric.replaceChildren(...payload.fields.map((field) => {
      const option = node("option", metricLabels[field]);
      option.value = field;
      return option;
    }));
    if (payload.fields.includes(selected)) historyMetric.value = selected;
    historyData = payload;
    drawHistory();
  } catch {
    if (isCurrent()) historyStatus.textContent = "History is temporarily unavailable.";
  }
}

function meter(value, label) {
  const progress = node("progress");
  progress.max = 100;
  progress.value = value ?? 0;
  progress.setAttribute("aria-label", label);
  return progress;
}

function card(label, value, detail, progress) {
  const container = node("section", undefined, "panel");
  container.append(node("h2", label), node("p", value, "value"), node("p", detail, "meta"));
  if (progress != null) container.append(meter(progress, label));
  return container;
}

function renderTasks() {
  if (!sample) return;
  const {top} = sample;
  byId("processes").hidden = !top.cpu.length && !top.ram.length && !top.threads.length;
  ranking.options[2].hidden = !top.threads.length;
  if (ranking.value === "threads" && !top.threads.length) ranking.value = "cpu";
  const rows = top[ranking.value].map((task) => {
    const row = node("tr");
    for (const value of [task.pid, task.name, pct(task.cpu), task.tid ?? units(task.rss)]) {
      row.append(node("td", value));
    }
    return row;
  });
  byId("tasks").replaceChildren(...rows);
}

function render(data) {
  sample = data;
  byId("host").textContent = data.host + " · " + data.os;
  byId("cards").replaceChildren(
    card("CPU load", pct(data.cpu), data.mhz ? data.mhz + " MHz" : "Frequency unavailable", data.cpu),
    card("Temperature", data.temperature == null ? "—" : data.temperature.toFixed(1) + " °C", "CPU sensor"),
    card("Memory", pct(data.ram), units(data.memory.used) + " used of " + units(data.memory.total), data.ram),
    card("Storage", pct(data.disk), units(data.storage.free) + " free on " + data.storage.mount, data.disk),
    card("Swap", data.swap_total ? pct(data.swap) : "Disabled", units(data.swap_used) + " of " + units(data.swap_total), data.swap_total ? data.swap : null),
  );
  byId("cores").replaceChildren(...data.cores.map((value, i) => {
    const label = "Core " + i;
    const element = node("div", label + " · " + pct(value), "core");
    if (value != null) element.append(meter(value, label));
    return element;
  }));
  const days = Math.floor(data.uptime / 86400);
  const hours = Math.floor(data.uptime / 3600) % 24;
  const minutes = Math.floor(data.uptime / 60) % 60;
  const details = [
    ["Hardware", data.model + " · " + data.arch], ["Uptime", days + "d " + hours + "h " + minutes + "m"],
    ["Load · 1/5/15 min", data.load.map((x) => x.toFixed(2)).join(" / ")],
    ["Available RAM", units(data.memory.available)], ["Cached RAM", units(data.memory.cache)],
    ["Storage used / total", units(data.storage.used) + " / " + units(data.storage.total)],
    ["Processes / threads", data.processes + " / " + data.threads],
    ["Undervoltage", state(data.voltage)], ["Throttling", state(data.throttle)],
    ["Soft thermal limit", state(data.limit)],
  ];
  byId("details").replaceChildren(...details.map(([key, value]) => {
    const row = node("div");
    row.append(node("dt", key), node("dd", value));
    return row;
  }));
  byId("network").hidden = !data.network.length;
  byId("interfaces").replaceChildren(...data.network.map((item) => {
    const line = node("p");
    line.append(node("strong", item.name + " · " + (item.up ? "Up" : "Down")), node("br"),
      node("span", item.addresses.join(" · ") || "No IP address", "meta"), node("br"),
      node("span", "↓ " + speed(item.download) + " (" + units(item.rx) + ") · ↑ " +
        speed(item.upload) + " (" + units(item.tx) + ")", "meta"));
    return line;
  }));
  renderTasks();
}

function renderNotification(state) {
  byId("ntfy-panel").hidden = state === "disabled" || !state;
  byId("ntfy-test").disabled = sendingTest || state === "pending";
  const messages = {
    idle: "Send a test to check delivery to the configured topic.",
    pending: "Sending test notification…",
    sent: "Test notification sent.",
    failed: "Delivery failed. Check the ntfy settings and try again.",
  };
  byId("ntfy-status").textContent = messages[state] || "";
}

async function sendTestNotification() {
  const generation = sessionGeneration;
  const feedback = byId("ntfy-feedback");
  sendingTest = true;
  byId("ntfy-test").disabled = true;
  feedback.textContent = "";
  try {
    const result = await request("ntfy/test", {});
    if (generation !== sessionGeneration) return;
    if (result.status === 401) showLogin();
    else if (result.status === 202) renderNotification("pending");
    else if (result.status === 429) feedback.textContent = "Wait 30 seconds between tests.";
    else feedback.textContent = "Could not queue a test notification.";
  } catch {
    if (generation === sessionGeneration) feedback.textContent = "Could not reach PiTakt.";
  } finally {
    sendingTest = false;
  }
}

async function poll() {
  if (document.hidden || updating) return;
  updating = true;
  const generation = sessionGeneration;
  let delay = 5000;
  try {
    const result = await request("live");
    if (generation !== sessionGeneration) return;
    if (result.status === 401) {
      showLogin();
      return;
    }
    showDashboard();
    if (!result.ok) throw new Error("Sample unavailable");
    const payload = await result.json();
    if (generation !== sessionGeneration) return;
    render(payload.data);
    renderNotification(payload.ntfy_test);
    delay = payload.interval * 1000;
    const age = Date.now() / 1000 - payload.data.time;
    status.dataset.state = age > payload.interval * 3 ? "stale" : "live";
    status.textContent = (age > payload.interval * 3 ? "Stale · " : "Updated · ") +
      new Date(payload.data.time * 1000).toLocaleTimeString();
  } catch {
    if (generation !== sessionGeneration) return;
    showDashboard();
    status.dataset.state = "stale";
    status.textContent = "Waiting for a system sample";
  } finally {
    updating = false;
    if (signIn.hidden && !document.hidden) nextPoll = setTimeout(poll, delay);
  }
}

async function submit(event, path, statusId, done) {
  event.preventDefault();
  const form = event.currentTarget;
  const button = form.querySelector("button");
  const feedback = byId(statusId);
  button.disabled = true;
  feedback.textContent = "";
  try {
    const result = await request(path, Object.fromEntries(new FormData(form)));
    if (result.ok) {
      form.reset();
      done();
    } else {
      feedback.textContent = result.status === 429 ? "Try again in a few seconds." : "Check the credentials and try again.";
    }
  } catch {
    feedback.textContent = "Could not reach PiTakt.";
  } finally {
    button.disabled = false;
  }
}
byId("login").addEventListener("submit", (event) => submit(event, "login", "login-status", poll));
byId("password").addEventListener("submit", (event) => submit(event, "password", "password-status", showLogin));
byId("logout").addEventListener("click", async () => {
  try {
    const result = await request("logout", {});
    if (result.ok || result.status === 401) showLogin();
    else status.textContent = "Sign out failed. Try again.";
  } catch {
    status.textContent = "Sign out failed. Try again.";
  }
});
ranking.addEventListener("change", renderTasks);
byId("ntfy-test").addEventListener("click", sendTestNotification);
historyPanel.addEventListener("toggle", () => {
  if (historyPanel.open) loadHistory();
});
historyMetric.addEventListener("change", drawHistory);
historyRange.addEventListener("change", loadHistory);
byId("history-refresh").addEventListener("click", loadHistory);
new ResizeObserver(drawHistory).observe(historyPanel);
document.addEventListener("visibilitychange", () => {
  clearTimeout(nextPoll);
  if (!document.hidden && signIn.hidden) poll();
});
poll();
