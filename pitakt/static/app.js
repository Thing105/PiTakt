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
document.addEventListener("visibilitychange", () => {
  clearTimeout(nextPoll);
  if (!document.hidden && signIn.hidden) poll();
});
poll();
