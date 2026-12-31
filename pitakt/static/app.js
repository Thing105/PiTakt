"use strict";

const byId = (id) => document.getElementById(id);
const modules = {monitor:"Monitor", history:"History", processes:"Processes", alerts:"Alerts", settings:"Settings"};
const metrics = {
  cpu:["CPU","cpu"], temperature:["Temperature","temperature"], ram:["Memory","memory"],
  disk:["Storage","disk"], swap:["Swap","swap"], network:["Network","network"],
  download:["Download","network"], upload:["Upload","network"], cores:["CPU cores","cpu"],
  gpu:["GPU","gpu"], gram:["Graphics memory","memory"],
};
const ruleDefaults = {
  cpu:["CPU",90,60,"%"], ram:["Memory",90,0,"%"], disk:["Storage",90,0,"%"], swap:["Swap",75,0,"%"],
  temperature:["Temperature warning",70,0,"°C"], critical:["Temperature critical",80,0,"°C"],
  voltage:["Undervoltage",1,0,"flag"], throttle:["Throttling",1,0,"flag"],
};
const cards = new Map(), historyCards = new Map(), serviceHistoryCards = new Map(), opened = new Set(), trail = [];
const chartReadouts = new WeakMap();
let current = location.pathname.slice(1);
if (!(current in modules)) current = "monitor";
let sample, liveInterval = 5, epoch = 0, polling = false, liveTimer;
let archive, archiveRange, archiveTag, archivePath, archiveDue = 0, archiveID = 0, archiveRetry;
let processPage = 1, processID = 0, processDue = 0, searchTimer;
let config, chartFrame;
const sendingTests = new Set();
const deliveryNames = {ntfy:"ntfy",webhook:"the custom API"};
let serviceBusy = false;
let extrema, extremaDue = 0;
let performancePlots;

function node(tag, value, className) {
  const item = document.createElement(tag);
  if (value !== undefined) item.textContent = value;
  if (className) item.className = className;
  return item;
}

function icon(name) {
  const item = node("span", undefined, "icon " + name);
  item.setAttribute("aria-hidden", "true");
  return item;
}

function theme(mode) {
  document.documentElement.dataset.theme = mode;
  byId("theme").textContent = mode === "dark" ? "Light mode" : "Dark mode";
}
theme(localStorage.getItem("pitakt-theme") ||
  (matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light"));
byId("theme").addEventListener("click", () => {
  const mode = document.documentElement.dataset.theme === "dark" ? "light" : "dark";
  localStorage.setItem("pitakt-theme", mode);
  theme(mode);
  queueCharts();
});

function request(path, data, headers) {
  const options = {signal: AbortSignal.timeout(7000)};
  if (headers) options.headers=headers;
  if (data !== undefined) {
    options.method = "POST";
    options.headers = {"Content-Type":"application/json","X-PiTakt":"1"};
    options.body = JSON.stringify(data);
  }
  return fetch("/api/" + path, options);
}

function loginView() {
  clearTimeout(liveTimer);
  clearTimeout(archiveRetry);
  epoch++;
  archiveID++;
  processID++;
  sample = archive = config = undefined;
  archiveRange = undefined;
  archiveTag = archivePath = undefined;
  archiveDue = processDue = 0;
  extrema = undefined;
  extremaDue = 0;
  trail.length = 0;
  byId("dashboard").hidden = byId("sidebar").hidden = byId("logout").hidden = byId("menu").hidden = true;
  byId("signin").hidden = false;
  byId("remember-login").hidden = true;
  loadLoginOptions();
  for (const provider of Object.keys(deliveryNames)) {
    byId(provider+"-feedback").textContent="";
    byId(provider+"-settings").reset();
    byId(provider+"-fields").disabled=true;
  }
  byId("watch-status").textContent = "";
  document.title = "PiTakt - Sign in";
}

async function loadLoginOptions() {
  const generation=epoch;
  try {
    const response=await request("login/options");
    if (!response.ok || generation!==epoch) return;
    const {certificate:details,remember}=await response.json();
    if (generation!==epoch || byId("signin").hidden) return;
    byId("remember-login").hidden=location.protocol!=="https:"||!remember;
    if (!details || location.protocol!=="http:") return;
    byId("lan-https-url").href=details.url;
    byId("lan-certificate-details").textContent=details.name+" · Server certificate expires "+details.expires;
    byId("lan-fingerprint").textContent=details.fingerprint;
    byId("lan-enrollment").hidden=false;
  } catch {}
}

function title() {
  byId("module").textContent = modules[current];
  document.title = "PiTakt - " + modules[current] + (sample?.host ? " - " + sample.host : "");
}

function closeMenu() {
  byId("sidebar").classList.remove("menu-open");
  byId("menu").setAttribute("aria-expanded", "false");
}
byId("menu").addEventListener("click", () => {
  const open = byId("sidebar").classList.toggle("menu-open");
  byId("menu").setAttribute("aria-expanded", String(open));
});
document.addEventListener("keydown", (event) => {
  if (event.key === "Escape") closeMenu();
});

function showView(view) {
  current = view in modules ? view : "monitor";
  for (const key of Object.keys(modules)) byId("view-" + key).hidden = current !== key;
  for (const a of byId("navigation").querySelectorAll("a")) {
    if (a.dataset.view === current) a.setAttribute("aria-current", "page");
    else a.removeAttribute("aria-current");
  }
  closeMenu();
  title();
  archiveDue = processDue = 0;
  if (byId("dashboard").hidden) return;
  if (current === "settings" || current === "alerts") loadSettings();
  if (current === "alerts") {
    loadDeliverySettings("ntfy");
    loadDeliverySettings("webhook");
  }
  if (current === "processes") loadProcesses();
  scheduleHistory();
  queueCharts();
}

document.addEventListener("click", (event) => {
  const link = event.target.closest("a[data-view]");
  if (!link || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey || event.button) return;
  event.preventDefault();
  if (location.pathname !== link.getAttribute("href")) history.pushState(null, "", link.href);
  showView(link.dataset.view);
  if (sample && current === "monitor") render(sample);
  window.scrollTo(0,0);
});
window.addEventListener("popstate", () => {
  showView(location.pathname.slice(1));
  if (sample && current === "monitor") render(sample);
});

function dashboardView() {
  if (!byId("dashboard").hidden) return;
  byId("signin").hidden = true;
  byId("dashboard").hidden = byId("sidebar").hidden = byId("logout").hidden = byId("menu").hidden = false;
  showView(current);
}

function units(value) {
  if (value == null) return "—";
  const labels = ["B","KiB","MiB","GiB","TiB"];
  let i = 0;
  while (value >= 1024 && i < labels.length - 1) { value /= 1024; i++; }
  return (i ? value.toFixed(1) : Math.round(value)) + " " + labels[i];
}
const pct = (value) => Number.isFinite(value) ? value.toFixed(1) + "%" : "—";
const speed = (value) => Number.isFinite(value) ? units(value) + "/s" : "—";
const degrees = (value) => Number.isFinite(value) ? value.toFixed(1) + " °C" : "—";
const fmt = (key, value) => key === "temperature" ? degrees(value) :
  key === "frequency" ? Math.round(value) + " MHz" :
  ["gram","service-ram"].includes(key) ? units(value) :
  ["network","upload","download"].includes(key) ? speed(value) : pct(value);

function limitMeter(label, value) {
  const meter = node("progress");
  meter.max = 100;
  meter.value = Number.isFinite(value) ? value : 0;
  meter.setAttribute("aria-label", label);
  return meter;
}

function buildCards() {
  for (const key of ["cpu","temperature","ram","disk","swap","network","gpu","gram","cores"]) {
    const [label,kind] = metrics[key];
    const panel = key === "cores" ? byId("core-panel") : node("section", undefined, "panel metric");
    panel.classList.add("metric");
    panel.dataset.metric = key;
    if (key==="gpu" || key==="gram") panel.hidden=true;
    const button = node("button", undefined, "metric-toggle");
    button.type = "button";
    button.setAttribute("aria-expanded","false");
    button.setAttribute("aria-controls","card-chart-" + key);
    const heading = node("span", undefined, "metric-heading");
    const badge = node("span", undefined, "badge");
    const arrow = node("span","⌄","chevron");
    arrow.setAttribute("aria-hidden","true");
    badge.append(icon(kind));
    heading.append(badge,node("span",label));
    const value = node("span","—","value");
    const detail = node("span","","meta");
    const limits = node("span","","metric-limits");
    const extremes = node("span",undefined,"metric-extrema");
    const meterSlot = node("span",undefined,"meter-slot");
    const meter = ["cpu","ram","disk","swap","gpu"].includes(key) ? limitMeter(label,0) : null;
    if (meter) meterSlot.append(meter);
    const note = node("p","","meta");
    const legend = node("p","","meta chart-legend");
    const box = node("div",undefined,"chart-box");
    box.id = "card-chart-" + key;
    box.hidden = true;
    const charts = key === "cores" ? corePlots() : chartPlot(label+" chart");
    box.append(note,charts.area);
    if (key !== "cores") box.append(legend);
    button.append(heading);
    if (key !== "cores") button.append(value,limits,extremes,detail,meterSlot);
    button.append(arrow);
    const bars = node("div",undefined,"core-list");
    panel.append(button);
    if (key === "cores") panel.append(bars);
    panel.append(box);
    if (key !== "cores") byId("cards").append(panel);
    cards.set(key,{panel,button,value,detail,limits,extremes,meter,box,note,charts,legend,bars});
    const fullPanel = key === "cpu" || key === "cores";
    (fullPanel ? panel : button).addEventListener("click",(event) => {
      if (event.target.closest(".plot-area")) return;
      if (opened.has(key)) opened.delete(key);
      else opened.add(key);
      const show = opened.has(key);
      panel.dataset.open = String(show);
      button.setAttribute("aria-expanded",String(show));
      box.hidden = !show;
      if (key === "cores") bars.hidden = show;
      archiveDue = 0;
      scheduleHistory();
      queueCharts();
    });
  }
}
buildCards();

function drawExtrema() {
  for (const key of ["cpu","temperature","ram","disk","swap","network"]) {
    const summary=cards.get(key).extremes;
    const series=key==="network"?[["download","↓ "],["upload","↑ "]]:[[key,""]];
    summary.title=extrema?.range==="all"?"All recorded data":extrema?.range||"";
    summary.replaceChildren(...series.flatMap(([field,prefix])=>{
      const bounds=extrema?.extrema?.[field];
      return bounds?[node("span",prefix+"Min "+fmt(field,bounds[0])+" · Max "+fmt(field,bounds[1]))]:[];
    }));
  }
}

async function loadExtrema() {
  if (current!=="monitor"||Date.now()<extremaDue) return;
  extremaDue=Date.now()+60000;
  const generation=epoch;
  try {
    const response=await request("history/extrema");
    if (!response.ok) {
      extremaDue=Date.now()+5000;
      return;
    }
    const data=await response.json();
    if (generation!==epoch) return;
    extrema=data;
    drawExtrema();
  } catch {
    if (generation===epoch) extremaDue=Date.now()+5000;
  }
}

function thresholdBadge(key,label,suffix) {
  const threshold=sample.alert_thresholds?.[key];
  if (!Number.isFinite(threshold)) return null;
  const value=suffix===undefined?(threshold===1?"On":"Off"):threshold+suffix;
  const badge=node("span",undefined,"threshold-badge");
  badge.dataset.delivery=sample.alert_delivery?"on":"off";
  badge.dataset.rule=key;
  badge.title=label+": "+value+(sample.alert_delivery?"":" · Notifications off");
  badge.setAttribute("role","img");
  badge.setAttribute("aria-label",badge.title);
  badge.append(icon("alerts"),node("span",value));
  return badge;
}

function metricValue(key,value,detail) {
  const card = cards.get(key);
  card.value.textContent = value;
  card.detail.textContent = detail;
  const rules=[thresholdBadge(key,key==="temperature"?"Warning threshold":"Alert threshold",key==="temperature"?" °C":"%")];
  if (key==="temperature") rules.push(thresholdBadge("critical","Critical threshold"," °C"));
  card.limits.replaceChildren(...rules.filter(Boolean));
  if (card.meter) {
    const reading = sample[key];
    card.meter.value = Number.isFinite(reading) ? reading : 0;
    card.meter.hidden = !Number.isFinite(reading);
  }
}

function renderCores() {
  const bars = cards.get("cores").bars;
  if (bars.children.length !== sample.cores.length) {
    bars.replaceChildren(...sample.cores.map((_,index) => {
      const core = node("div",undefined,"core");
      const meter = node("div",undefined,"core-meter");
      meter.setAttribute("role","meter");
      meter.setAttribute("aria-label","Core " + index);
      meter.setAttribute("aria-valuemin","0");
      meter.setAttribute("aria-valuemax","100");
      meter.append(...Array.from({length:12},()=>node("span")));
      core.append(node("strong","Core " + index),meter,node("span","—"));
      return core;
    }));
  }
  sample.cores.forEach((value,index) => {
    const [,meter,label] = bars.children[index].children;
    meter.setAttribute("aria-valuenow",String(value ?? 0));
    meter.setAttribute("aria-valuetext",pct(value));
    meter.dataset.load = value >= 85 ? "high" : value >= 65 ? "medium" : "low";
    const filled = Math.ceil((value ?? 0)*meter.children.length/100);
    [...meter.children].forEach((segment,i)=>segment.classList.toggle("lit",i<filled));
    label.textContent = pct(value);
  });
}

function serviceLabel(unit) {
  return unit.startsWith("user:") ? unit.slice(5)+" (user)" : unit;
}

function processName(name) {
  const button=node("button",name,"process-name");
  button.type="button";
  button.title=name;
  button.addEventListener("click",()=>{
    const tooltip=byId("process-name-tooltip");
    if (!tooltip.hidden&&tooltip.textContent===name) {tooltip.hidden=true;return;}
    if (button.scrollWidth<=button.clientWidth) return;
    tooltip.textContent=name;
    tooltip.hidden=false;
    const bounds=button.getBoundingClientRect();
    tooltip.style.left=Math.max(8,Math.min(bounds.left,innerWidth-tooltip.offsetWidth-8))+"px";
    tooltip.style.top=Math.max(8,Math.min(bounds.bottom+3,innerHeight-tooltip.offsetHeight-8))+"px";
  });
  return button;
}

document.addEventListener("click",event=>{
  if (!event.target.closest(".process-name")) byId("process-name-tooltip").hidden=true;
});
document.addEventListener("keydown",event=>{
  if (event.key==="Escape") byId("process-name-tooltip").hidden=true;
});
document.addEventListener("scroll",()=>{byId("process-name-tooltip").hidden=true;},true);

function taskRows(target,rows,top=false) {
  target.replaceChildren(...rows.map((entry) => {
    const row = node("tr");
    if (!top) row.dataset.process = entry.pid+":"+entry.started;
    const name=node("td");
    name.append(processName(entry.name));
    row.append(node("td",entry.pid),name,node("td",pct(entry.cpu)),
      node("td",top && entry.tid ? entry.tid : units(entry.rss)));
    if (!top) {
      const cell = node("td");
      if (entry.started) {
        const watching=!!entry.watched;
        const watch = node("button",undefined,"watch-process");
        watch.type = "button";
        const label=(watching?"Unwatch ":"Watch ")+serviceLabel(entry.watched||entry.service||entry.name)+" ("+entry.pid+")";
        watch.setAttribute("aria-pressed",String(watching));
        watch.setAttribute("aria-label",label);
        watch.title=label;
        watch.append(icon("glasses"));
        watch.addEventListener("click",()=>watchProcess(entry,watch));
        cell.append(watch);
      }
      row.append(cell);
    }
    return row;
  }));
}

function topProcesses() {
  if (!sample) return;
  const rank = byId("ranking");
  const threadOption = rank.querySelector('option[value="threads"]');
  threadOption.hidden = !sample.top.threads?.length;
  if (threadOption.hidden && rank.value === "threads") rank.value = "cpu";
  const rows = sample.top[rank.value] || [];
  taskRows(byId("tasks"),rows.slice(0,Number(byId("top-count").value)),true);
  byId("processes").hidden = !rows.length;
}

function indicator(state,label) {
  const badge = node("span",state === "ok" ? "✓" : state === "bad" ? "×" : "–","indicator");
  badge.dataset.state = state;
  badge.setAttribute("role","img");
  badge.setAttribute("aria-label",label);
  badge.title = label;
  return badge;
}

function firmwareFlag(value) {
  if (value === true) return indicator("bad","Detected");
  if (value === false) return indicator("ok","Clear");
  return indicator("unknown","Unavailable");
}

function updateReading(updates) {
  if (updates === undefined || updates?.state === "unsupported") return "APT unavailable";
  if (!updates) return "Checking local APT index…";
  if (updates.state !== "ready") return "Local APT index unavailable";
  const label=updates.count ? updates.count+" "+(updates.count===1 ? "newer package" : "newer packages") : "No updates found";
  const value=node("span",label,updates.count?"updates-available":undefined);
  value.title="Local APT index · checked "+new Date(updates.checked*1000).toLocaleString();
  return value;
}

function renderDetails() {
  const uptime = Math.max(0,sample.uptime);
  const duration = Math.floor(uptime/86400) + "d " + (Math.floor(uptime/3600)%24) + "h " + (Math.floor(uptime/60)%60) + "m";
  const rows = [
    ["Hardware",sample.model+" · "+sample.arch],["Uptime",duration],
    ["Available RAM",units(sample.memory.available)],["Cached RAM",units(sample.memory.cache)],
    ["Processes / threads",sample.processes+" / "+sample.threads],
    ["Undervoltage",firmwareFlag(sample.voltage),"voltage"],["Throttling",firmwareFlag(sample.throttle),"throttle"],
    ["Soft thermal limit",firmwareFlag(sample.limit)],["Package updates",updateReading(sample.package_updates)],
  ];
  byId("details").replaceChildren(...rows.map(([key,value,alert]) => {
    const row=node("div"), reading=node("dd");
    reading.append(value);
    if (alert) {
      const badge=thresholdBadge(alert,key+" alert threshold");
      if (badge) reading.append(badge);
    }
    const term=node("dt",key);
    if (key === "Package updates") {
      term.className="detail-label";
      term.prepend(icon("package"));
    }
    row.append(term,reading);
    return row;
  }));
  const failed=value=>value!=="active"&&value!=="unknown";
  const services = Object.entries(sample.services || {}).sort((a,b)=>Number(failed(b[1]))-Number(failed(a[1])));
  const scroller=byId("services");
  const scrollTop=scroller.scrollTop;
  byId("services").replaceChildren(...services.map(([key,value]) => {
    const row=node("div",undefined,"service-row");
    const state=indicator(value==="active"?"ok":value==="unknown"?"unknown":"bad",value);
    row.append(node("span",serviceLabel(key)),state);
    return row;
  }));
  if (!services.length) {
    const empty=node("p","No watched services. ","meta service-row");
    const link=node("a","Watch a process");
    link.href="/processes";
    link.dataset.view="processes";
    empty.append(link);
    scroller.append(empty);
  }
  scroller.scrollTop=scrollTop;
  const interfaces = sample.network || [];
  byId("network").hidden=!interfaces.length;
  byId("interfaces").replaceChildren(...interfaces.map((item) => {
    const row=node("div",undefined,"interface-row");
    const addresses=node("div");
    addresses.append(node("strong",item.name+" · "+(item.up?"Up":"Down")));
    const ips = item.addresses || [];
    for (const [family,list] of [["IPv4",ips.filter(ip=>!ip.includes(":"))],["IPv6",ips.filter(ip=>ip.includes(":"))]]) {
      if (!list.length) continue;
      const line=node("p",undefined,"meta");
      line.append(node("b",family+" "),list.join(" · "));
      addresses.append(line);
    }
    if (!ips.length) addresses.append(node("p","No IP address","meta"));
    addresses.append(node("p","↓ "+speed(item.download)+" · ↑ "+speed(item.upload),"meta"));
    row.append(addresses);
    return row;
  }));
}

function render(data) {
  sample = data;
  byId("hostname").textContent = data.host;
  byId("host").textContent = data.os;
  title();
  if (trail.at(-1)?.time !== data.time) {
    trail.push({time:data.time,cpu:data.cpu,temperature:data.temperature,ram:data.ram,
      disk:data.disk,swap:data.swap,download:data.download,upload:data.upload,cores:data.cores,gpu:data.gpu,gram:data.gram});
    if (trail.length>180) trail.shift();
  }
  if (current !== "monitor") return;
  metricValue("cpu",pct(data.cpu),data.mhz ? data.mhz+" MHz" : "Frequency unavailable");
  metricValue("temperature",degrees(data.temperature),"CPU sensor");
  metricValue("ram",pct(data.ram),units(data.memory.used)+" of "+units(data.memory.total));
  const storage=data.storage;
  metricValue("disk",pct(data.disk),storage.total>0?
    units(storage.used)+" used · "+units(storage.free)+" free of "+units(storage.total):
    "Storage capacity unavailable");
  metricValue("swap",data.swap_total ? pct(data.swap) : "Disabled",units(data.swap_used)+" used");
  metricValue("network","↓ "+speed(data.download)+"\n↑ "+speed(data.upload),"↓ Download · ↑ Upload");
  cards.get("gpu").panel.hidden=!data.show_gpu;
  cards.get("gram").panel.hidden=!data.show_gram;
  metricValue("gpu",pct(data.gpu),data.gpu==null?"GPU reading unavailable":"GPU utilization");
  metricValue("gram",units(data.gram),data.gram_total==null?"Graphics memory unavailable":"of "+units(data.gram_total));
  renderCores();
  renderDetails();
  topProcesses();
  queueCharts();
}


function chartSeries(key, mode) {
  function points(field) {
    if (mode === "live") return trail.map((p)=>[p.time,p[field]]);
    const col = archive?.fields?.indexOf(field) ?? -1;
    return col < 0 ? [] : archive.rows.map((r)=>[r[0],r[col+1]]);
  }
  return (key==="network"?["download","upload"]:[key]).map((k)=>({label:metrics[k]?.[0]||k,points:points(k)}));
}

function corePlots() {
  return {area:node("div",undefined,"core-charts"),items:[]};
}

function showCores(group,note,mode,label) {
  const rows = mode==="live" ? trail.map((point)=>[point.time,point.cores]) : archive?.cores || [];
  const count = Math.max(0,...rows.map((row)=>row[1]?.length||0));
  note.textContent=count ? (mode==="live"?"Live · "+liveInterval+" s":lastRecorded()) : emptyChartNote(mode);
  while (group.items.length>count) group.items.pop().section.remove();
  for (let i=group.items.length; i<count; i++) {
    const section=node("section",undefined,"core-chart");
    const title=node("h4","Core "+i);
    const summary=node("p","","meta");
    const {area,canvas}=chartPlot("");
    section.append(title,summary,area);
    group.area.append(section);
    group.items.push({section,summary,canvas});
  }
  group.items.forEach(({summary,canvas},index)=>{
    const core="Core "+index;
    canvas.setAttribute("aria-label",core+" "+label);
    const points=rows.map(([time,values])=>[time,values?.[index]]);
    showChart(canvas,summary,null,"cores",mode,[{label:core,points}],false);
  });
}

function chartPlot(label,large=false) {
  const area=node("div",undefined,"plot-area");
  const canvas=node("canvas",undefined,large?"large-chart":undefined);
  const badge=node("div",undefined,"chart-readout");
  badge.hidden=true;
  canvas.tabIndex=0;
  canvas.setAttribute("role","img");
  canvas.setAttribute("aria-label",label);
  canvas.setAttribute("aria-keyshortcuts","ArrowLeft ArrowRight");
  const readout={badge,points:[],index:-1,pointer:null};
  chartReadouts.set(canvas,readout);
  area.append(canvas,badge);
  const hide=()=>{
    badge.hidden=true;
    readout.index=-1;
    readout.pointer=null;
  };
  const pointAt=(event)=>{
    const rect=canvas.getBoundingClientRect();
    readout.pointer=[event.clientX-rect.left,event.clientY-rect.top];
    updateReadout(canvas);
  };
  canvas.addEventListener("pointermove",pointAt);
  canvas.addEventListener("pointerdown",pointAt);
  canvas.addEventListener("pointerleave",(event)=>{if(event.pointerType!=="touch") hide();});
  canvas.addEventListener("blur",hide);
  canvas.addEventListener("keydown",(event)=>{
    if (event.key==="Escape") {hide();return;}
    if (!["ArrowLeft","ArrowRight"].includes(event.key) || !readout.points.length) return;
    event.preventDefault();
    readout.pointer=null;
    const delta=event.key==="ArrowLeft"?-1:1;
    const start=delta<0?readout.points.length: -1;
    readout.index=Math.max(0,Math.min(readout.points.length-1,(readout.index<0?start:readout.index)+delta));
    updateReadout(canvas);
  });
  return {area,canvas};
}

function updateReadout(canvas) {
  const state=chartReadouts.get(canvas);
  if (state.pointer) {
    const [x,y]=state.pointer;
    let best=28*28;
    state.index=-1;
    state.points.forEach((point,index)=>{
      const distance=(point.x-x)**2+(point.y-y)**2;
      if (distance<best) {best=distance;state.index=index;}
    });
  }
  const point=state.points[state.index];
  state.badge.hidden=!point;
  if (!point) return;
  state.badge.replaceChildren(node("strong",point.label+" · "+fmt(state.key,point.value)),
    node("span",new Date(point.time*1000).toLocaleString()));
  const maxX=Math.max(0,canvas.clientWidth-state.badge.offsetWidth);
  state.badge.style.left=Math.max(0,Math.min(maxX,point.x-state.badge.offsetWidth/2))+"px";
  state.badge.style.top=Math.max(0,point.y-state.badge.offsetHeight-9)+"px";
}

function chartScale(key,min,max) {
  const temperature=key==="temperature";
  const frequency=key==="frequency";
  const bytes=["network","upload","download","gram","service-ram"].includes(key);
  const margin=frequency?Math.max(10,(max-min)*.05):.4;
  const offset=temperature||frequency;
  const spread=offset ? Math.max(temperature?2:50,max-min+2*margin) : Math.max(bytes?2:.2,max*1.05);
  const target=spread/2;
  const magnitude=10**Math.floor(Math.log10(target));
  const step=magnitude*[1,2,2.5,4,5,8,10].find((multiple)=>multiple>=target/magnitude);
  const low=offset ? Math.floor((min-margin)/step)*step : 0;
  const high=offset ? Math.ceil((max+margin)/step)*step :
    bytes ? step*2 : Math.min(100,step*2);
  return {low,high};
}

function paint(canvas,key,series,timing,min,max,throttle=[]) {
  const w=canvas.clientWidth,h=canvas.clientHeight,density=Math.min(devicePixelRatio||1,2);
  if (!w || !h) return;
  canvas.width=Math.round(w*density);
  canvas.height=Math.round(h*density);
  const ctx=canvas.getContext("2d");
  if (!ctx) return;
  ctx.scale(density,density);
  const styles=getComputedStyle(canvas);
  const ink=(token)=>styles.getPropertyValue(token).trim();
  const left=w<270?49:66,right=w-10,top=12,bottom=h-27;
  if (right<=left || bottom<=top) return;
  const {low,high}=chartScale(key,min,max);
  const xAt=(time)=>left+(right-left)*(time-timing.start)/Math.max(1,timing.end-timing.start);
  const xy=(point)=>[xAt(point[0]),
    bottom-(bottom-top)*(point[1]-low)/(high-low)];
  ctx.font="11px system-ui, sans-serif";
  ctx.fillStyle=ink("--muted");
  ctx.strokeStyle=ink("--border");
  for (let i=0;i<3;i++) {
    const ratio=i/2,y=top+(bottom-top)*ratio;
    ctx.beginPath();ctx.moveTo(left,y);ctx.lineTo(right,y);ctx.stroke();
    ctx.fillText(fmt(key,high-(high-low)*ratio),0,y+3,left-5);
  }
  const span=timing.end-timing.start;
  const clock=new Intl.DateTimeFormat(undefined,span>=86400?
    {month:"short",day:"numeric"}:{hour:"2-digit",minute:"2-digit",...(span<300?{second:"2-digit"}:{})});
  if (right-left>=145) ctx.fillText(clock.format(timing.start*1000),left,h-7);
  ctx.textAlign="right";
  ctx.fillText(clock.format(timing.end*1000),right,h-7);
  ctx.save();
  ctx.beginPath();ctx.rect(left-2,top-3,right-left+4,bottom-top+6);ctx.clip();
  ctx.fillStyle=ink("--warn-bg");
  ctx.strokeStyle=ink("--gold");
  ctx.lineWidth=1;
  ctx.setLineDash([3,3]);
  for (const interval of throttle) {
    const from=xAt(Math.max(timing.start,interval.start));
    const to=xAt(interval.end);
    ctx.fillRect(from,top,Math.max(1,to-from),bottom-top);
    for (const time of [interval.start,interval.stopped?interval.end:null]) {
      if (time==null||time<timing.start||time>timing.end) continue;
      const x=xAt(time);
      ctx.beginPath();ctx.moveTo(x,top);ctx.lineTo(x,bottom);ctx.stroke();
    }
  }
  ctx.setLineDash([]);
  const colors=["--accent","--teal","--gold","--plum"];
  const points=[];
  series.forEach((line,i) => {
    ctx.strokeStyle=ctx.fillStyle=i<colors.length ? ink(colors[i]) : "hsl("+((i*67)%360)+" 58% 53%)";
    ctx.lineWidth=i===0?2.15:1.6;
    ctx.lineJoin="round";ctx.lineCap="round";
    ctx.beginPath();
    let previous,last;
    const starts=[];
    for (const point of line.points) {
      if (!Number.isFinite(point[1])) { previous=undefined;continue; }
      if (point[0]<timing.start||point[0]>timing.end) continue;
      const [x,y]=xy(point);
      points.push({x,y,time:point[0],value:point[1],label:line.label});
      if (previous!==undefined && point[0]-previous <= timing.step*2.25) ctx.lineTo(x,y);
      else {ctx.moveTo(x,y);starts.push([x,y]);}
      previous=point[0];last=[x,y];
    }
    ctx.stroke();
    for (const [x,y] of starts) ctx.fillRect(x-1,y-1,2,2);
    if (last) {ctx.beginPath();ctx.arc(last[0],last[1],2.65,0,Math.PI*2);ctx.fill();}
  });
  ctx.restore();
  const state=chartReadouts.get(canvas);
  state.key=key;
  state.points=series.length>1 ? points.sort((a,b)=>a.time-b.time) : points;
  if (!state.badge.hidden || state.pointer) updateReadout(canvas);
}

function chartContext(mode) {
  if (mode==="live") {
    const end=trail.at(-1)?.time || Math.floor(Date.now()/1000);
    const elapsed=end-(trail[0]?.time ?? end);
    const span=Math.min(900,Math.max(119,liveInterval*50),Math.max(liveInterval*12,elapsed));
    return {start:end-span,end,step:liveInterval};
  }
  return archive && {start:archive.start,end:archive.end,step:Math.max(archive.bucket_seconds,archive.interval||60)};
}

function lastRecorded() {
  const t=Math.max(archive?.rows?.at(-1)?.[0] || 0,archive?.cores?.at(-1)?.[0] || 0);
  return t ? "Recorded " + new Date(t*1000).toLocaleTimeString() : "No recorded data";
}

function emptyChartNote(mode) {
  return mode==="live" ? "Waiting for live measurements…" :
    archive?.enabled===false ? "SQLite recording is off." : archive?.unavailable ? "History is temporarily unavailable." :
    archive ? "No recorded values for this metric and range." : "Loading history…";
}

function showChart(canvas,note,legend,key,mode,series=chartSeries(key,mode),includeTiming=true,throttle=[]) {
  const scope=chartContext(mode);
  let low=Infinity, high=-Infinity, latest;
  if (scope) for (const [index,line] of series.entries()) {
    for (const [time,value] of line.points) {
      if (time<scope.start || time>scope.end || !Number.isFinite(value)) continue;
      low=Math.min(low,value);
      high=Math.max(high,value);
      if (index===0) latest=value;
    }
  }
  const ready=Number.isFinite(high);
  canvas.parentElement.hidden=!ready;
  if (legend) {
    legend.replaceChildren(...(ready&&series.length>1 ? series.map((line,i)=>node("span",line.label,"legend-item legend-"+(i%4))) : []));
  }
  if (!ready) {
    note.textContent=emptyChartNote(mode);
    return;
  }
  const timing=includeTiming ? (mode==="live"?"Live · "+liveInterval+" s":lastRecorded())+" · " : "";
  note.textContent=timing+"Min "+fmt(key,low)+" · Max "+fmt(key,high)+
    (latest==null ? "" : " · Latest "+fmt(key,latest));
  paint(canvas,key,series,scope,low,high,throttle);
}

function throttleIntervals(events, scope) {
  const intervals=[];
  let start=null;
  for (const [time, active] of events) {
    if (active===true) {
      start??=time;
    } else if (start!==null) {
      if (time>=scope.start) intervals.push({start,end:time,stopped:active===false});
      start=null;
    }
  }
  if (start!==null) intervals.push({start,end:scope.end,ongoing:true});
  return intervals;
}

function drawPerformance(mode,range) {
  const section=byId("performance-history");
  const data=archive?.performance, scope=chartContext(mode);
  section.hidden=!data||!scope;
  if (section.hidden) return;
  if (!performancePlots) {
    const clockLabel=/^(arm|aarch)/i.test(sample?.arch||"")?"ARM clock":"CPU clock";
    performancePlots=[["frequency",clockLabel,"cpu"],["temperature","CPU temperature","temperature"]].map(([key,label,kind])=>{
      const panel=node("section",undefined,"core-chart"), title=node("h4",label), note=node("p","","meta");
      title.prepend(icon(kind));
      const plot=chartPlot(label);
      panel.append(title,note,plot.area);
      byId("performance-plots").append(panel);
      return {key,label,note,canvas:plot.canvas};
    });
  }
  const intervals=throttleIntervals(data.throttle,scope);
  for (const {key,label,note,canvas} of performancePlots) {
    const series=key==="frequency"?[{label,points:data.frequency}]:chartSeries(key,mode);
    canvas.setAttribute("aria-label",label+" over "+range);
    showChart(canvas,note,null,key,mode,series,false,intervals);
  }
  const legend=byId("performance-legend");
  if (intervals.length) {
    legend.replaceChildren(node("span","Throttling active","legend-item legend-2"),
      " · Dashed lines mark observed start and stop.");
  } else {
    legend.textContent=data.throttle.some(([,active])=>active===false)?
      "No throttling observed in this range.":"No throttling observations in this range.";
  }
  if (data.limited) legend.append(" Only the most recent observations are shown.");
  byId("performance-events").hidden=!intervals.length;
  byId("performance-event-list").replaceChildren(...intervals.slice(-8).reverse().map(({start,end,stopped,ongoing})=>{
    const from=start<scope.start?"Already active at the start":new Date(start*1000).toLocaleString();
    const until=stopped?new Date(end*1000).toLocaleString():ongoing?"active at last observation":"observation ended";
    return node("li",from+" → "+until);
  }));
}

function drawHistory() {
  const keys=[...(archive?.fields || [])];
  if (Array.isArray(archive?.cores)) keys.push("cores");
  if (keys.join("|")!==[...historyCards.keys()].join("|")) {
    historyCards.clear();
    byId("history-charts").replaceChildren(...keys.map(key=>{
      const label=metrics[key]?.[0] || key;
      const section=node("section",undefined,"history-card");
      const title=node("h3",label);
      title.prepend(icon(metrics[key]?.[1]||"history"));
      const note=node("p","","meta");
      const legend=node("p","","meta chart-legend");
      const charts=key==="cores"?corePlots():chartPlot(label+" history",true);
      section.dataset.metric=key;
      section.append(title,note,charts.area);
      if (key!=="cores") section.append(legend);
      historyCards.set(key,{charts,note,legend});
      return section;
    }));
  }
  const control=byId("history-range");
  const range=control.selectedOptions[0].textContent;
  drawPerformance(control.value,range);
  const status=byId("history-status");
  const message=archive?.enabled===false ? "SQLite recording is off." :
    archive?.unavailable ? "History is temporarily unavailable." : archive ? lastRecorded() : "Loading history…";
  if (status.textContent!==message) status.textContent=message;
  for (const [key,item] of historyCards) {
    if (key==="cores") showCores(item.charts,item.note,control.value,"history over "+range);
    else {
      item.charts.canvas.setAttribute("aria-label",(metrics[key]?.[0]||key)+" history over "+range);
      showChart(item.charts.canvas,item.note,item.legend,key,control.value);
    }
  }
  drawServiceHistory(control.value,range);
}

function drawServiceHistory(mode,range) {
  const units=Object.keys(archive?.services||{});
  const sections=byId("service-history-charts");
  const metrics=[
    ["service-cpu","CPU","cpu"],["service-ram","Memory","memory"],["gpu","GPU","gpu"],["gram","Graphics memory","memory"],
  ];
  for (const [unit,item] of serviceHistoryCards) {
    if (!units.includes(unit)) {
      item.section.remove();
      serviceHistoryCards.delete(unit);
    }
  }
  for (const unit of units) {
    const rows=archive.services[unit]||[];
    let item=serviceHistoryCards.get(unit);
    if (!item) {
      const section=node("section",undefined,"history-card service-history-card");
      const charts=node("div",undefined,"core-charts");
      const plots=metrics.map(([,label,kind])=>{
        const panel=node("section",undefined,"core-chart"), note=node("p","","meta");
        const chart=chartPlot("");
        const title=node("h4",label);
        title.prepend(icon(kind));
        panel.append(title,note,chart.area);
        charts.append(panel);
        return {panel,note,canvas:chart.canvas};
      });
      const title=node("h3",serviceLabel(unit));
      title.prepend(icon("services"));
      section.append(title,charts);
      sections.append(section);
      item={section,plots};
      serviceHistoryCards.set(unit,item);
    }
    item.plots.forEach(({panel,note,canvas},index)=>{
      const [key,label]=metrics[index];
      panel.hidden=index>1&&!archive.fields?.includes(key)&&!rows.some((row)=>Number.isFinite(row[index+1]));
      if (panel.hidden) return;
      canvas.setAttribute("aria-label",serviceLabel(unit)+" "+label+" history over "+range);
      showChart(canvas,note,null,key,mode,[{label,points:rows.map((row)=>[row[0],row[index+1]])}],false);
    });
  }
}

function drawCharts() {
  if (byId("dashboard").hidden) return;
  if (current==="monitor") {
    const mode=byId("card-range").value;
    for (const key of opened) {
      const item=cards.get(key);
      if (key==="cores") showCores(item.charts,item.note,mode,"chart");
      else showChart(item.charts.canvas,item.note,item.legend,key,mode);
    }
  } else if (current==="history") drawHistory();
}

function queueCharts() {
  cancelAnimationFrame(chartFrame);
  chartFrame=requestAnimationFrame(drawCharts);
}
window.addEventListener("resize",queueCharts);

function wantedArchive() {
  if (current==="history") return byId("history-range").value;
  if (current==="monitor"&&opened.size&&byId("card-range").value!=="live") return byId("card-range").value;
  return undefined;
}

async function scheduleHistory(force=false) {
  const range=wantedArchive();
  if (!range || document.hidden || byId("dashboard").hidden || (!force&&Date.now()<archiveDue)) return;
  const id=++archiveID, generation=epoch;
  clearTimeout(archiveRetry);
  if (archiveRange!==range) archive=undefined;
  archiveRange=range;
  archiveDue=Date.now()+Math.max(5000,liveInterval*1000);
  queueCharts();
  try {
    const cores=current==="history"||opened.has("cores");
    const path="history?range="+encodeURIComponent(range)+(cores?"&cores=1":"")+
      (current==="history"?"&services=1&performance=1":"");
    const headers=archive&&archiveTag&&archivePath===path?{"If-None-Match":archiveTag}:undefined;
    const response=await request(path,undefined,headers);
    if (generation!==epoch||id!==archiveID||range!==wantedArchive()) return;
    if (response.status===401) {loginView();return;}
    if (response.status===304) return;
    if (response.status===429) {
      archiveDue=Date.now()+350;
      archiveRetry=setTimeout(()=>scheduleHistory(),400);
      return;
    }
    if (!response.ok) throw Error();
    const data=await response.json();
    if (generation!==epoch||id!==archiveID||range!==wantedArchive()) return;
    archive=data;
    archivePath=path;
    archiveTag=response.headers.get("ETag");
    byId("history-controls").hidden=!data.enabled;
    if (!data.enabled) archiveDue=Date.now()+30000;
  } catch {
    if (generation===epoch&&id===archiveID&&!archive) archive={unavailable:true};
  }
  queueCharts();
}

async function loadProcesses(resetScroll=false) {
  if (current!=="processes"||document.hidden) return;
  const generation=epoch,id=++processID;
  processDue=Date.now()+Math.max(5000,liveInterval*1000);
  const query=new URLSearchParams({page:String(processPage),sort:byId("process-sort").value,q:byId("process-search").value});
  try {
    const response=await request("processes?"+query);
    if (generation!==epoch||id!==processID||current!=="processes") return;
    if (response.status===401) {loginView();return;}
    if (!response.ok) throw Error();
    const result=await response.json();
    if (generation!==epoch||id!==processID||current!=="processes") return;
    const pages=Math.max(1,Math.ceil(result.total/result.page_size));
    if (processPage>pages) {processPage=pages;loadProcesses(true);return;}
    const table=byId("process-table-scroll"), list=byId("process-list");
    const top=resetScroll?0:table.scrollTop;
    const active=document.activeElement;
    const focusedRow=list.contains(active)&&active.closest("tr");
    taskRows(list,result.rows);
    if (focusedRow&&!resetScroll) {
      const target=list.querySelector('tr[data-process="'+CSS.escape(focusedRow.dataset.process)+'"]');
      target?.querySelector(active.classList.contains("watch-process")?".watch-process":".process-name")?.focus({preventScroll:true});
    }
    table.scrollTop=top;
    byId("process-total").textContent=result.enabled ? result.total+" processes"+(result.limited?" · limited sample":"") : "Process monitoring is off.";
    byId("process-page").textContent=processPage+" / "+pages;
    byId("prev-page").disabled=processPage<=1;
    byId("next-page").disabled=processPage>=pages;
  } catch {
    if (generation===epoch&&id===processID) byId("process-total").textContent="Process list is unavailable.";
  }
}

function resetProcesses() {processPage=1;loadProcesses(true);}

async function watchProcess(entry,button) {
  if (serviceBusy) return;
  serviceBusy=true;
  button.disabled=true;
  const status=byId("watch-status"), generation=epoch;
  status.textContent="Checking systemd service...";
  try {
    const query=new URLSearchParams({pid:entry.pid,start:entry.started});
    const lookup=await request("services/process?"+query);
    if (generation!==epoch) return;
    if (lookup.status===401) {loginView();return;}
    if (lookup.status===409) {
      loadProcesses();
      throw Error("This process changed. Try again on the refreshed list.");
    }
    if (!lookup.ok) throw Error("Could not identify the systemd service. You can enter a unit in Settings.");
    const {unit,watched}=await lookup.json();
    if (generation!==epoch) return;
    if (!unit) throw Error("No systemd service found for this process. You can enter a unit in Settings.");
    const response=await request("services/watch",{unit,action:watched?"unwatch":"watch"});
    if (generation!==epoch) return;
    if (response.status===401) {loginView();return;}
    if (response.status===409) throw Error("Up to 16 services can be watched. Remove a service first.");
    if (!response.ok) throw Error("Could not save the watched service.");
    const {services}=await response.json();
    if (generation!==epoch) return;
    if (config) config.services=services;
    status.textContent=watched?"Stopped watching "+serviceLabel(unit)+".":"Watching "+serviceLabel(unit)+".";
    await loadProcesses();
  } catch (error) {
    if (generation===epoch) status.textContent=error instanceof Error && error.name==="Error" ?
      error.message : "Could not reach service monitoring.";
  } finally {
    serviceBusy=false;
    button.disabled=false;
  }
}

byId("prev-page").addEventListener("click",()=>{processPage=Math.max(1,processPage-1);loadProcesses(true);});
byId("next-page").addEventListener("click",()=>{processPage++;loadProcesses(true);});
byId("process-sort").addEventListener("change",resetProcesses);
byId("process-search").addEventListener("input",()=>{
  clearTimeout(searchTimer);
  searchTimer=setTimeout(resetProcesses,250);
});


function setField(form,name,value) {
  const field=form.elements[name];
  if (!field) return;
  if (field.type==="checkbox") field.checked=!!value;
  else if (field.tagName==="SELECT"&&!Array.from(field.options).some((option)=>Number(option.value)===value)) {
    const option=node("option",value+" seconds");option.value=value;field.append(option);field.value=value;
  } else field.value=value;
}

function populateSettings() {
  const monitor=byId("monitor-settings"),alerts=byId("alert-settings");
  for (const name of ["interval","history_enabled","history_interval","retention","record_cores","show_gpu","show_gram"]) setField(monitor,name,config[name]);
  setField(monitor,"extrema_range",config.extrema_range||"all");
  setField(monitor,"services",(config.services||[]).join("\n"));
  byId("recorded-fields").replaceChildren(...["cpu","temperature","ram","swap","disk","download","upload","gpu","gram"].map((key)=>{
    const label=node("label",undefined,"check");
    const check=node("input");check.type="checkbox";check.name="metric-"+key;check.checked=(config.history_fields||[]).includes(key);
    label.append(check,node("span",metrics[key][0]));return label;
  }));
  for (const key of ["automatic","recovery"]) setField(alerts,key,config[key]);
  byId("alert-rules").replaceChildren(...Object.entries(ruleDefaults).map(([key,[name,threshold,duration,unit]])=>{
    const row=node("div",undefined,"rule");
    const header=node("div",undefined,"rule-header");
    const saved=config.rules?.[key];
    const enabled=node("label",undefined,"check"), check=node("input");
    check.type="checkbox";check.name=key+"-enabled";check.checked=saved?.Enabled ?? saved?.enabled ?? true;
    enabled.append(check,node("strong",name));
    const reset=node("button","Reset to default","rule-reset");
    reset.type="button";
    reset.setAttribute("aria-label","Reset "+name+" to default");
    header.append(enabled,reset);
    row.append(header);
    const binary=unit==="flag", ceiling=binary?1:unit==="°C"?150:100;
    const entries=[["Threshold",threshold,1,ceiling,unit],["Duration",duration,0,86400,"s"],
      ["Hysteresis",binary?0:3,0,ceiling-1,unit],["Cooldown",900,0,604800,"s"]];
    const defaults=[];
    for (const [prop,initial,min,max,suffix] of entries) {
      const item=node("label",prop), field=node("input"), control=node("span",undefined,"rule-input");
      field.type="number";field.name=key+"-"+prop;
      field.required=true;field.min=min;field.max=max;field.value=saved?.[prop] ?? saved?.[prop.toLowerCase()] ?? initial;
      const unitLabel=node("span",suffix,"rule-unit");
      if (suffix==="flag") unitLabel.title="1 = detected, 0 = clear";
      control.append(field,unitLabel);
      item.append(control);
      row.append(item);
      defaults.push([field,initial]);
    }
    reset.addEventListener("click",()=>{
      check.checked=true;
      for (const [field,initial] of defaults) field.value=initial;
      byId("alerts-status").textContent=name+" defaults restored. Save rules to apply.";
    });
    return row;
  }));
}

async function loadSettings() {
  const generation=epoch;
  byId("monitor-fields").disabled=byId("alert-fields").disabled=true;
  try {
    const response=await request("settings");
    if (generation!==epoch) return;
    if (response.status===401) {loginView();return;}
    if (!response.ok) throw Error();
    const payload=await response.json();
    if (generation!==epoch) return;
    config=payload.settings;
    populateSettings();
    byId("monitor-fields").disabled=byId("alert-fields").disabled=false;
    byId("settings-unavailable").textContent="";
  } catch {
    if (generation!==epoch) return;
    byId("settings-unavailable").textContent=byId("alerts-status").textContent="These controls require the Go backend.";
  }
}

async function saveSettings(event,isAlert) {
  event.preventDefault();
  if (!config) return;
  const form=event.currentTarget, values=new FormData(form);
  const status=byId(isAlert?"alerts-status":"settings-status");
  const button=form.querySelector('button[type="submit"]');
  const update={...config};
  if (isAlert) {
    update.automatic=values.has("automatic");
    update.recovery=values.has("recovery");
    update.rules={};
    for (const key of Object.keys(ruleDefaults)) {
      const rule={Enabled:values.has(key+"-enabled")};
      for (const prop of ["Threshold","Duration","Hysteresis","Cooldown"]) rule[prop]=Number(values.get(key+"-"+prop));
      update.rules[key]=rule;
    }
  } else {
    update.extrema_range=values.get("extrema_range");
    for (const name of ["interval","history_interval","retention"]) update[name]=Number(values.get(name));
    for (const name of ["history_enabled","record_cores","show_gpu","show_gram"]) update[name]=values.has(name);
    update.history_fields=[...values.keys()].filter((name)=>name.startsWith("metric-")).map((name)=>name.slice(7));
    update.services=String(values.get("services")).split(/[\n,]+/).map((text)=>text.trim()).filter(Boolean);
  }
  button.disabled=true;
  try {
    const response=await request("settings",update);
    if (response.status===401) {loginView();return;}
    if (!response.ok) {status.textContent="Check the intervals, unit names or rule limits.";return;}
    config=update;
    extremaDue=0;
    const saved=await response.json();
    status.textContent=isAlert?"Alert rules saved.":saved.restart_required?
      "Settings saved. Restart PiTakt to apply recording changes.":"Settings saved.";
  } catch {
    status.textContent="Could not save settings.";
  } finally {button.disabled=false;}
}

function selectDelivery(provider,focus=false) {
  for (const key of Object.keys(deliveryNames)) {
    const active=key===provider, tab=byId(key+"-tab");
    tab.setAttribute("aria-selected",String(active));
    tab.tabIndex=active?0:-1;
    byId(key+"-destination").hidden=!active;
    if (active&&focus) tab.focus();
  }
}

function populateDeliverySettings(provider,{connection,has_token}) {
  const form=byId(provider+"-settings");
  for (const [key,value] of Object.entries(connection)) setField(form,key,value);
  setField(form,"token","");
  setField(form,"clear_token",false);
  form.elements.clear_token.disabled=!has_token;
  byId(provider+"-token-status").textContent=has_token ?
    (provider==="ntfy"?"Token saved. Leave the field blank to keep it.":"Token saved. Enter it again if you change the endpoint URL.") :
    (provider==="ntfy"?"Optional for topics that allow anonymous publishing.":"Optional if the endpoint accepts unauthenticated requests.");
  if (!connection.enabled) renderNotification(provider,"disabled");
  else if (byId(provider+"-panel").hidden) renderNotification(provider,"idle");
}

async function loadDeliverySettings(provider) {
  const generation=epoch, feedback=byId(provider+"-config-status");
  byId(provider+"-fields").disabled=true;
  feedback.textContent="";
  try {
    const response=await request(provider+"/settings");
    if (generation!==epoch) return;
    if (response.status===401) {loginView();return;}
    if (!response.ok) throw Error();
    const payload=await response.json();
    if (generation!==epoch) return;
    populateDeliverySettings(provider,payload);
    byId(provider+"-fields").disabled=false;
  } catch {
    if (generation===epoch) feedback.textContent="Could not load settings for "+deliveryNames[provider]+".";
  }
}

async function saveDeliverySettings(event,provider) {
  event.preventDefault();
  const generation=epoch, form=event.currentTarget, values=new FormData(form);
  const feedback=byId(provider+"-config-status"), fields=byId(provider+"-fields");
  const data=Object.fromEntries(values);
  data.enabled=String(values.has("enabled"));
  data.clear_token=String(values.has("clear_token"));
  fields.disabled=true;
  try {
    const response=await request(provider+"/settings",data);
    if (generation!==epoch) return;
    if (response.status===401) {loginView();return;}
    if (response.status===400) {
      feedback.textContent=provider==="ntfy"?"Check the HTTPS server URL, topic, priority, retries and token.":
        "Check the endpoint URL, method, retries and token. Tokens require HTTPS.";
      return;
    }
    if (!response.ok) throw Error();
    const payload=await response.json();
    if (generation!==epoch) return;
    populateDeliverySettings(provider,payload);
    feedback.textContent=provider==="ntfy"?(payload.connection.enabled?"ntfy connection saved.":"ntfy disabled."):
      (payload.connection.enabled?"Custom API connection saved.":"Custom API disabled.");
  } catch {
    if (generation===epoch) feedback.textContent="Could not save settings for "+deliveryNames[provider]+".";
  } finally {
    if (generation===epoch) fields.disabled=false;
  }
}

function renderNotification(provider,state,batch) {
  const name=deliveryNames[provider];
  byId(provider+"-panel").hidden=state==="disabled"||!state;
  byId(provider+"-test").disabled=byId(provider+"-test-alerts").disabled=sendingTests.has(provider)||state==="pending";
  const status=byId(provider+"-status");
  if (batch?.total) {
    const count=batch.sent+" of "+batch.total+" test alerts";
    const accepted=count+" accepted by "+name;
    status.textContent=batch.state==="pending"?"Sending test alerts · "+accepted+"…":
      batch.state==="sent"?accepted+".":accepted+". Check the destination settings.";
    return;
  }
  status.textContent={idle:"Check delivery to "+name+".",pending:"Sending…",
    sent:"Test notification sent.",failed:"Delivery failed. Check the destination settings."}[state]||"";
}

async function sendTest(provider,batch=false) {
  if (sendingTests.has(provider)) return;
  const generation=epoch;
  const feedback=byId(provider+"-feedback");
  sendingTests.add(provider);
  byId(provider+"-test").disabled=byId(provider+"-test-alerts").disabled=true;
  feedback.textContent="";
  let queued=false;
  try {
    const result=await request(provider+(batch?"/test-alerts":"/test"),{});
    if (generation!==epoch) return;
    if (result.status===401) loginView();
    else if (result.status===202) {
      queued=true;
      const {total}=await result.json();
      if (generation===epoch) renderNotification(provider,"pending",batch?{state:"pending",sent:0,total}:null);
    }
    else if (result.status===429) feedback.textContent="Wait 30 seconds between tests.";
    else if (result.status===422) feedback.textContent="Enable at least one alert and save the rules first.";
    else feedback.textContent="Could not queue a test notification.";
  } catch {
    if (generation===epoch) feedback.textContent="Could not reach PiTakt.";
  } finally {
    sendingTests.delete(provider);
    if (!queued && generation===epoch) byId(provider+"-test").disabled=byId(provider+"-test-alerts").disabled=false;
  }
}

async function poll() {
  if (document.hidden||polling) return;
  polling=true;
  const generation=epoch;
  try {
    const result=await request("live");
    if (generation!==epoch) return;
    if (result.status===401) {loginView();return;}
    if (result.status===403) {
      loginView();
      const denial=await result.json().catch(()=>({}));
      byId("login-status").textContent=denial.message||"This connection was denied.";
      return;
    }
    dashboardView();
    if (!result.ok) throw Error();
    const data=await result.json();
    if (generation!==epoch) return;
    liveInterval=data.interval;
    byId("brand-version").textContent=data.version||"vXX.XX";
    render({...data.data,alert_thresholds:data.alert_thresholds,alert_delivery:data.alert_delivery,package_updates:data.package_updates});
    byId("ntfy-test-alerts").hidden=data.ntfy_alert_test===undefined;
    renderNotification("ntfy",data.ntfy_test,data.ntfy_alert_test);
    renderNotification("webhook",data.webhook_test?.state,data.webhook_test);
    const age=Date.now()/1000-data.data.time;
    const status=byId("status");
    status.dataset.state=age>Math.max(10,liveInterval*3)?"stale":"live";
    status.textContent=(status.dataset.state==="stale"?"Stale · ":"Updated · ")+new Date(data.data.time*1000).toLocaleTimeString();
    scheduleHistory();
    if (data.version) loadExtrema();
    if (current==="processes"&&Date.now()>=processDue) loadProcesses();
  } catch {
    if (generation!==epoch) return;
    dashboardView();
    byId("status").dataset.state="stale";
    byId("status").textContent="Waiting for a system sample";
  } finally {
    polling=false;
    if (generation===epoch&&!document.hidden&&byId("signin").hidden) liveTimer=setTimeout(poll,Math.max(1000,liveInterval*1000));
  }
}

async function submit(event,path,id,done) {
  event.preventDefault();
  const form=event.currentTarget, button=form.querySelector("button"), feedback=byId(id);
  button.disabled=true;
  feedback.textContent="";
  try {
    const data=Object.fromEntries(new FormData(form));
    if (path==="password"&&!data.username&&!data.password) {
      feedback.textContent="Enter a new username or password.";
      return;
    }
    if (path==="password"&&data.password&&new TextEncoder().encode(data.password).length<12) {
      feedback.textContent="Use at least 12 bytes for the new password.";
      return;
    }
    const reply=await request(path,data);
    if (reply.ok) {
      if (path!=="login") form.reset();
      done();
    }
    else feedback.textContent=reply.status===429?"Try again in a few seconds.":"Check the credentials and try again.";
  } catch { feedback.textContent="Could not reach PiTakt."; }
  finally {button.disabled=false;}
}

byId("clear-history").addEventListener("click",async(event)=>{
  if (!confirm("Permanently delete all recorded measurements?")) return;
  const button=event.currentTarget, status=byId("clear-history-status");
  button.disabled=true;
  try {
    const response=await request("history/clear",{confirm:"delete-all"});
    if (response.status===401) {loginView();return;}
    if (!response.ok) {
      status.textContent=response.status===429?"History is busy. Try again in a moment.":"Could not delete the recorded measurements.";
      return;
    }
    archiveID++;
    archive=extrema=undefined;
    archiveRange=undefined;
    archiveTag=archivePath=undefined;
    archiveDue=extremaDue=0;
    drawExtrema();
    status.textContent="Recorded measurements deleted.";
  } catch {
    status.textContent="Could not reach PiTakt.";
  } finally {button.disabled=false;}
});

byId("login").addEventListener("submit",(event)=>submit(event,"login","login-status",()=>location.reload()));
byId("password").addEventListener("submit",(event)=>submit(event,"password","password-status",loginView));
byId("logout").addEventListener("click",async()=>{
  try {
    const result=await request("logout",{});
    if (result.ok||result.status===401) {loginView();return;}
  } catch {}
  byId("status").textContent="Sign out failed. Try again.";
});
byId("ranking").addEventListener("change",topProcesses);
byId("top-count").value=localStorage.getItem("pitakt-top-count")==="10"?"10":"5";
byId("top-count").addEventListener("change",(event)=>{localStorage.setItem("pitakt-top-count",event.target.value);topProcesses();});
byId("history-refresh").addEventListener("click",()=>scheduleHistory(true));
byId("history-range").addEventListener("change",()=>scheduleHistory(true));
byId("card-range").addEventListener("change",()=>{scheduleHistory(true);queueCharts();});
for (const provider of Object.keys(deliveryNames)) {
  const tab=byId(provider+"-tab");
  tab.addEventListener("click",()=>selectDelivery(provider));
  tab.addEventListener("keydown",event=>{
    if (!["ArrowLeft","ArrowRight","Home","End"].includes(event.key)) return;
    event.preventDefault();
    const destination=event.key==="Home"?"ntfy":event.key==="End"?"webhook":provider==="ntfy"?"webhook":"ntfy";
    selectDelivery(destination,true);
  });
  byId(provider+"-test").addEventListener("click",()=>sendTest(provider));
  byId(provider+"-test-alerts").addEventListener("click",()=>sendTest(provider,true));
  byId(provider+"-settings").addEventListener("submit",event=>saveDeliverySettings(event,provider));
}
const android=/Android/i.test(navigator.userAgent);
const appleMobile=/iPad|iPhone|iPod/i.test(navigator.userAgent)||
  (navigator.platform==="MacIntel"&&navigator.maxTouchPoints>1);
byId("store-google").hidden=appleMobile;
byId("store-apple").hidden=android;
byId("monitor-settings").addEventListener("submit",(event)=>saveSettings(event,false));
byId("alert-settings").addEventListener("submit",(event)=>saveSettings(event,true));
document.addEventListener("visibilitychange",()=>{
  clearTimeout(liveTimer);
  if (!document.hidden&&byId("signin").hidden) {archiveDue=processDue=0;poll();}
});
poll();
