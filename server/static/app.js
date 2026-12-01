"use strict";
// Private dashboard for the EarthRover Mini+ — video (WebCodecs H.264 / JPEG), map, driving, telemetry.

const $ = (s, el = document) => el.querySelector(s);
const $$ = (s, el = document) => [...el.querySelectorAll(s)];
const CAMS = ["front", "rear"];
const PRESETS = {
  eco: { w: 320, h: 180, fps: 5, kbps: 120 },
  std: { w: 640, h: 360, fps: 10, kbps: 350 },
  good: { w: 1024, h: 576, fps: 15, kbps: 800 },
  hd: { w: 1280, h: 720, fps: 20, kbps: 1500 },
};

let ws = null, roverId = null, online = false, lastTel = null;
const INSECURE = !window.isSecureContext;
if (INSECURE) setTimeout(() => {
  const d = document.createElement("div");
  d.style.cssText = "position:fixed;left:0;right:0;top:0;z-index:2000;background:#e0a83b;color:#1a1200;padding:8px 14px;font-weight:600;text-align:center";
  d.textContent = "The page is not served over HTTPS — the browser will not allow video and microphone. Open https://" + location.hostname.replace(/:\d+$/, "") + " (or via https with a domain).";
  document.body.appendChild(d);
}, 300);

function toast(msg) {
  const t = $("#toast"); t.textContent = msg; t.classList.add("show");
  clearTimeout(toast._t); toast._t = setTimeout(() => t.classList.remove("show"), 2500);
}
function send(o) { if (ws && ws.readyState === 1) ws.send(JSON.stringify(o)); }
const fmtB = (b) => b > 1e9 ? (b / 1e9).toFixed(2) + " GB" : b > 1e6 ? (b / 1e6).toFixed(1) + " MB" : (b / 1e3).toFixed(0) + " kB";

// ------------------------------------------------------------------ map
const map = L.map("map", { zoomControl: true, attributionControl: true, maxZoom: 22 }).setView([48.1486, 17.1077], 15);
const store = {
  get(k) { try { return localStorage.getItem(k); } catch { return null; } },
  set(k, v) { try { localStorage.setItem(k, v); } catch { /* storage unavailable */ } },
};
const baseLayers = {
  "OpenStreetMap": L.tileLayer("https://tile.openstreetmap.org/{z}/{x}/{y}.png", {
    maxZoom: 22, maxNativeZoom: 19, attribution: "© OpenStreetMap contributors",
  }),
};
let CONFIG = { mapy_key: "", rtk: false };
function setupMaps(cfg) {
  if (cfg.mapy_key) {
    const attribution = '<a href="https://api.mapy.com/copyright" target="_blank" rel="noopener">&copy; Seznam.cz a.s. and others</a>';
    const mk = (set) => L.tileLayer(`https://api.mapy.com/v1/maptiles/${set}/256/{z}/{x}/{y}?apikey=${encodeURIComponent(cfg.mapy_key)}`,
      { maxZoom: 22, maxNativeZoom: 19, attribution });
    baseLayers["Mapy.com – aerial"] = L.layerGroup([mk("aerial"), mk("names-overlay")]);
    baseLayers["Mapy.com – basic"] = mk("basic");
    baseLayers["Mapy.com – outdoor"] = mk("outdoor");
    const Logo = L.Control.extend({
      options: { position: "bottomleft" },
      onAdd() {
        const d = L.DomUtil.create("div", "mapylogo");
        d.innerHTML = '<a href="https://mapy.com/" target="_blank" rel="noopener"><img src="https://api.mapy.com/img/api/logo.svg" alt="Mapy.com"></a>';
        return d;
      },
    });
    new Logo().addTo(map);
  }
  const saved = store.get("rover.baselayer");
  const def = cfg.mapy_key ? "Mapy.com – aerial" : "OpenStreetMap";
  (baseLayers[saved] || baseLayers[def]).addTo(map);
  L.control.layers(baseLayers, null, { position: "topright" }).addTo(map);
  map.on("baselayerchange", (e) => store.set("rover.baselayer", e.name));
}
fetch("/api/config").then((r) => r.json()).then((cfg) => { CONFIG = cfg; setupMaps(cfg); Rtk.setup(cfg); })
  .catch(() => setupMaps(CONFIG));
const FIX_NAMES = { 1: "GPS", 2: "SBAS", 4: "RTK fix", 5: "RTK float" };
const FIX_COLORS = { 1: "#e05a4f", 2: "#4a9fe0", 4: "#3fb68b", 5: "#e0a83b" };
const accCircle = L.circle([0, 0], { radius: 1, weight: 1, fillOpacity: 0.15, interactive: false });
const arrowSvg = (deg) => `<svg viewBox="0 0 26 26" style="transform:rotate(${deg}deg)"><circle cx="13" cy="13" r="11" fill="#3fb68b" stroke="#fff" stroke-width="2"/><path d="M13 3 L17.5 19 L13 16 L8.5 19 Z" fill="#fff"/></svg>`;
const marker = L.marker([0, 0], { icon: L.divIcon({ className: "rovermark", html: arrowSvg(0), iconSize: [26, 26] }) });
const track = L.polyline([], { color: "#3fb68b", weight: 3, opacity: .8 }).addTo(map);
let haveFix = false;
$("#clearTrack").onclick = () => track.setLatLngs([]);
$("#trackDel").onclick = () => {
  if (confirm("Permanently delete this rover's entire stored motion history?")) send({ t: "clear_track" });
};

function updateMap(gps, heading) {
  if (!gps || gps.fix <= 0 || gps.age < 0 || gps.age > 10) return;
  const ll = [gps.lat, gps.lon];
  if (!haveFix) { accCircle.addTo(map); marker.addTo(map); map.setView(ll, 19); haveFix = true; }
  marker.setLatLng(ll);
  const col = FIX_COLORS[gps.fix] || "#8b959c";
  accCircle.setLatLng(ll).setRadius(Math.max(gps.acc || 0, 0.05)).setStyle({ color: col, fillColor: col });
  const deg = heading != null ? heading : gps.course;
  marker.setIcon(L.divIcon({ className: "rovermark", html: arrowSvg(deg || 0), iconSize: [26, 26] }));
  const pts = track.getLatLngs();
  const last = pts[pts.length - 1];
  const step = gps.acc > 0 && gps.acc < 0.3 ? 0.25 : 1.5;
  if (!last || map.distance(last, ll) > step) track.addLatLng(ll);
  if ($("#follow").checked) map.panTo(ll, { animate: true });
}

// ------------------------------------------------------------------ video
class CamView {
  constructor(name, el) {
    this.name = name; this.idx = CAMS.indexOf(name); this.el = el;
    this.canvas = $("canvas", el); this.ctx = this.canvas.getContext("2d");
    this.overlay = $(".overlay", el);
    this.dec = null; this.waitKey = true; this.codec = null;
    this.bytes = 0; this.frames = 0; this.total = 0; this.lastStat = performance.now();
    this.toggle = $(".toggle", el); this.preset = $(".preset", el);
    this.toggle.onchange = () => this.apply();
    this.preset.onchange = () => { if (this.toggle.checked) this.apply(); };
    this.snapBtn = $(".snap", el);
    this.snapBtn.onclick = () => {
      send({ t: "snap", cam: name, w: 1280, h: 720, q: 80 });
      this.snapBtn.classList.add("snapping"); toast("Snapshot requested…");
      clearTimeout(this._snapT); this._snapT = setTimeout(() => this.snapBtn.classList.remove("snapping"), 15000);
    };
    this.still = $(".still", el);
    $(".stillclose", el).onclick = () => this.hideStill();
    setInterval(() => this.stat(), 1000);
  }
  apply() {
    const on = this.toggle.checked;
    const p = PRESETS[this.preset.value];
    send({ t: "cam", cam: this.name, on, ...p });
    this.resetDecoder();
    this.overlay.textContent = on ? "Waiting for video…" : "Camera off";
    this.overlay.style.display = "";
  }
  resetDecoder() {
    try { this.dec && this.dec.state !== "closed" && this.dec.close(); } catch (e) {}
    this.dec = null; this.waitKey = true; this.codec = null;
  }
  spsSig(data) {
    for (let i = 0; i + 4 < data.length && i < 200; i++) {
      if (data[i] === 0 && data[i + 1] === 0 && data[i + 2] === 1 && (data[i + 3] & 0x1f) === 7) {
        return Array.from(data.subarray(i + 3, Math.min(data.length, i + 27))).join(",");
      }
    }
    return null;
  }
  codecFromSPS(data) {
    // find the SPS (NAL 7) and build "avc1.PPCCLL"
    for (let i = 0; i + 7 < data.length; i++) {
      if (data[i] === 0 && data[i + 1] === 0 && data[i + 2] === 1 && (data[i + 3] & 0x1f) === 7) {
        const h = (x) => x.toString(16).padStart(2, "0");
        return "avc1." + h(data[i + 4]) + h(data[i + 5]) + h(data[i + 6]);
      }
    }
    return null;
  }
  ensureDecoder(data) {
    if (this.dec && this.dec.state === "configured") return true;
    if (!("VideoDecoder" in window)) { this.overlay.textContent = INSECURE ? "Video requires HTTPS – open the dashboard via https://" : "Browser does not support WebCodecs (use Chrome/Edge)"; return false; }
    const codec = this.codecFromSPS(data) || "avc1.42E01F";
    this.dec = new VideoDecoder({
      output: (frame) => {
        if (this.canvas.width !== frame.displayWidth) { this.canvas.width = frame.displayWidth; this.canvas.height = frame.displayHeight; }
        this.ctx.drawImage(frame, 0, 0); frame.close(); this.frames++;
        this.overlay.style.display = "none";
      },
      error: (e) => {
        console.warn(this.name, e); this.decErrs = (this.decErrs || 0) + 1;
        toast(`${this.name}: decoder error (${e.message || e})`);
        this.resetDecoder(); send({ t: "idr", cam: this.name });
      },
    });
    try { this.dec.configure({ codec, optimizeForLatency: true }); }
    catch (e) { toast(`${this.name}: unsupported codec ${codec}`); this.resetDecoder(); return false; }
    console.log(this.name, "decoder", codec);
    this.codec = codec;
    return true;
  }
  onPacket(flags, pts, data) {
    this.bytes += data.length + 8; this.total += data.length + 8;
    if (flags & 2) { this.showStill(data); return; } // JPEG snapshot
    const key = !!(flags & 1);
    if (this.waitKey && !key) return;
    if (key) { // resolution/encoder change (new SPS) -> clean decoder, no leftovers of the old image
      const sps = this.spsSig(data);
      if (sps && this.lastSps && sps !== this.lastSps && this.dec) {
        this.resetDecoder(); this.ctx.clearRect(0, 0, this.canvas.width, this.canvas.height);
      }
      if (sps) this.lastSps = sps;
    }
    if (!this.ensureDecoder(data)) return;
    this.waitKey = false;
    try {
      if (this.dec.decodeQueueSize > 10) { this.resetDecoder(); return; } // saturated - skip to the next keyframe
      this.dec.decode(new EncodedVideoChunk({ type: key ? "key" : "delta", timestamp: pts * 1000, data }));
    } catch (e) { console.warn(e); this.resetDecoder(); }
  }
  showStill(data) {
    const url = URL.createObjectURL(new Blob([data], { type: "image/jpeg" }));
    if (this._stillUrl) URL.revokeObjectURL(this._stillUrl);
    this._stillUrl = url;
    const img = $("img", this.still);
    img.src = url;
    img.onload = () => { $(".stilltime", this.still).textContent = `📷 ${new Date().toLocaleTimeString("en")} · ${img.naturalWidth}×${img.naturalHeight} · ${fmtB(data.length)}`; };
    const a = $(".stilldl", this.still);
    a.href = url; a.download = `${this.name}_${new Date().toISOString().replace(/[:.]/g, "-")}.jpg`;
    this.still.hidden = false;
    this.snapBtn.classList.remove("snapping");
    toast("Snapshot received and saved on the server");
  }
  hideStill() { this.still.hidden = true; }
  stat() {
    const dt = (performance.now() - this.lastStat) / 1000;
    $(".rate", this.el).textContent = Math.round(this.bytes * 8 / 1000 / dt) + " kb/s";
    $(".fps", this.el).textContent = Math.round(this.frames / dt) + " fps" + (this.canvas.width > 300 ? ` · ${this.canvas.width}×${this.canvas.height}` : "") + (this.codec ? ` · ${this.codec}` : "") + (this.decErrs ? ` · errors ${this.decErrs}` : "");
    $(".tot", this.el).textContent = fmtB(this.total);
    this.bytes = 0; this.frames = 0; this.lastStat = performance.now();
  }
  syncFromTel(st) {
    if (!st) return;
    if (!st.on && this.toggle.checked && !this._pending) { // the rover turned the camera off (auto-off / drop-out)
      this.toggle.checked = false; this.overlay.textContent = "Camera off"; this.overlay.style.display = "";
    }
    const d = $(".drops", this.el);
    d.textContent = st.drops ? `dropped: ${st.drops}` : "";
  }
}
const camViews = {};
$$(".cam").forEach((el) => (camViews[el.dataset.cam] = new CamView(el.dataset.cam, el)));
// after turning on, briefly ignore "off" from telemetry (while the camera is starting)
$$(".toggle").forEach((t) => t.addEventListener("change", () => {
  const v = camViews[t.closest(".cam").dataset.cam]; v._pending = true; setTimeout(() => (v._pending = false), 4000);
}));

// ------------------------------------------------------------------ driving
const joy = $("#joy"), knob = $("#knob");
let joyVec = { x: 0, y: 0 }, joyActive = false;
const keys = new Set();
function joyMove(e) {
  const r = joy.getBoundingClientRect();
  const cx = r.left + r.width / 2, cy = r.top + r.height / 2, R = r.width / 2 - 32;
  let dx = e.clientX - cx, dy = e.clientY - cy;
  const d = Math.hypot(dx, dy);
  if (d > R) { dx *= R / d; dy *= R / d; }
  knob.style.transform = `translate(${dx}px,${dy}px)`;
  joyVec = { x: dx / R, y: dy / R };
}
joy.addEventListener("pointerdown", (e) => { joyActive = true; joy.classList.add("active"); joy.setPointerCapture(e.pointerId); joyMove(e); });
joy.addEventListener("pointermove", (e) => joyActive && joyMove(e));
const joyEnd = () => { joyActive = false; joy.classList.remove("active"); knob.style.transform = ""; joyVec = { x: 0, y: 0 }; send({ t: "stop" }); };
joy.addEventListener("pointerup", joyEnd); joy.addEventListener("pointercancel", joyEnd);

const KEYMAP = { KeyW: "f", ArrowUp: "f", KeyS: "b", ArrowDown: "b", KeyA: "l", ArrowLeft: "l", KeyD: "r", ArrowRight: "r" };
addEventListener("keydown", (e) => {
  const tg = e.target;
  if (tg.tagName === "SELECT" || (tg.tagName === "INPUT" && !["checkbox", "button"].includes(tg.type))) return;
  if (tg.tagName === "INPUT") tg.blur();
  if (e.code === "Space") { e.preventDefault(); estop(); return; }
  if (KEYMAP[e.code]) { keys.add(KEYMAP[e.code]); e.preventDefault(); }
});
addEventListener("keyup", (e) => {
  if (KEYMAP[e.code]) { keys.delete(KEYMAP[e.code]); if (!keys.size) send({ t: "stop" }); }
});
addEventListener("blur", () => { keys.clear(); joyEnd(); });

function estop() { keys.clear(); joyActive = false; send({ t: "estop" }); toast("STOP"); }
$("#estop").onclick = estop;

// ------------------------------------------------------------------ gamepad (Stadia / standard HID over BT)
// The controller is paired with the COMPUTER (not the rover); the browser reads it via the Gamepad API
// and sends the same `drive` commands as the on-screen joystick. Left stick: X = axis 0, Y = axis 1
// (forward = up).
const Pad = {
  idx: null, id: "", dead: 0.12,
  axAng: 2, axLin: 1, invLin: true, invAng: true, // left stick Y (axis 1) = forward/back, right stick X (axis 2) = turning
  btnStop: 1,    // B / lower-right face button = STOP (verify against the readout)
  btnLight: 0,   // A (blue) = toggle lights
  btnSpdUp: 12,  // D-pad up (green) = +speed
  btnSpdDn: 13,  // D-pad down (red) = -speed
  spdStep: 10,   // change of max speed per press [%]
  prevStop: false, prevLight: false, prevUp: false, prevDn: false, wasActive: false,
  // rising edge: true only on the first tick of a press (otherwise it would repeat 10x/s)
  edge(gp, i, key) { const b = gp.buttons[i]; const now = !!(b && b.pressed); const was = this[key]; this[key] = now; return now && !was; },
  dz(v) { v = v || 0; return Math.abs(v) < this.dead ? 0 : (v - Math.sign(v) * this.dead) / (1 - this.dead); },
  get() { return this.idx != null ? (navigator.getGamepads()[this.idx] || null) : null; },
  read() {
    const gp = this.get();
    if (!gp) return null;
    const cl = (x) => Math.max(-1, Math.min(1, x));
    return {
      lin: cl(this.dz(gp.axes[this.axLin]) * (this.invLin ? -1 : 1)),
      ang: cl(this.dz(gp.axes[this.axAng]) * (this.invAng ? -1 : 1)),
      gp,
    };
  },
};
addEventListener("gamepadconnected", (e) => {
  Pad.idx = e.gamepad.index; Pad.id = e.gamepad.id;
  $("#pPad").hidden = false; $("#padInfo").hidden = false;
  toast("Gamepad connected: " + e.gamepad.id.slice(0, 40));
});
addEventListener("gamepaddisconnected", (e) => {
  if (e.gamepad.index !== Pad.idx) return;
  Pad.idx = null; $("#pPad").hidden = true; $("#padInfo").hidden = true;
  if (Pad.wasActive) { send({ t: "stop" }); Pad.wasActive = false; }
  toast("Gamepad disconnected");
});

// 10 Hz commands while driving (the rover has a 500 ms watchdog). Priority: gamepad > joystick > keyboard.
setInterval(() => {
  let lin = 0, ang = 0, active = false, padSrc = false;
  const p = Pad.read();
  if (p) {
    const b = p.gp.buttons[Pad.btnStop];
    const stop = !!(b && b.pressed);
    if (stop && !Pad.prevStop) estop();
    Pad.prevStop = stop;
    // lights (blue/A) and speed levels (green +, red -)
    if (Pad.edge(p.gp, Pad.btnLight, "prevLight")) toggleLamp();
    if (Pad.edge(p.gp, Pad.btnSpdUp, "prevUp")) nudgeSpeed(+Pad.spdStep);
    if (Pad.edge(p.gp, Pad.btnSpdDn, "prevDn")) nudgeSpeed(-Pad.spdStep);
    // live readout of axes/buttons - to verify and tune the mapping
    const ax = p.gp.axes.map((a, i) => `a${i}:${a.toFixed(2)}`).join(" ");
    const btns = p.gp.buttons.map((bb, i) => bb.pressed ? i : -1).filter((i) => i >= 0).join(",");
    $("#padInfo").textContent = `🎮 ${Pad.id.slice(0, 26)} · ${ax}${btns ? " · btn " + btns : ""}`;
    if (Math.abs(p.lin) > 0 || Math.abs(p.ang) > 0) { lin = p.lin; ang = p.ang; active = true; padSrc = true; }
  }
  if (!active && joyActive) { lin = -joyVec.y; ang = -joyVec.x; active = true; }
  else if (!active && keys.size) {
    lin = (keys.has("f") ? 1 : 0) - (keys.has("b") ? 1 : 0);
    ang = (keys.has("l") ? 1 : 0) - (keys.has("r") ? 1 : 0);
    if (lin && ang) ang *= 0.6;
    active = true;
  }
  if (active) { send({ t: "drive", lin: +lin.toFixed(2), ang: +ang.toFixed(2) }); Pad.wasActive = padSrc; }
  else if (Pad.wasActive) { send({ t: "stop" }); Pad.wasActive = false; } // stick back to center -> stop
}, 100);

$("#spd").oninput = (e) => { $("#spdV").textContent = e.target.value + " %"; };
$("#spd").onchange = (e) => { send({ t: "maxspeed", v: e.target.value / 100 }); Cockpit.setLevel(e.target.value / 100); };
$("#lamp").onchange = (e) => { send({ t: "lamp", on: e.target.checked }); Cockpit.setLamp(e.target.checked); };

// Change max speed by one step (gamepad green/red). Snaps to the slider step and clamps to range.
function nudgeSpeed(delta) {
  const el = $("#spd"), lo = +el.min, hi = +el.max;
  const v = Math.max(lo, Math.min(hi, Math.round((+el.value + delta) / 5) * 5));
  if (v === +el.value) { toast(delta > 0 ? "Speed at max (" + hi + " %)" : "Speed at min (" + lo + " %)"); return; }
  el.value = v; $("#spdV").textContent = v + " %";
  send({ t: "maxspeed", v: v / 100 });
  toast("Speed " + v + " %");
  Cockpit.setLevel(v / 100);
}
// Toggle lights (gamepad blue/A or from code).
function toggleLamp() {
  const el = $("#lamp");
  el.checked = !el.checked;
  send({ t: "lamp", on: el.checked });
  toast(el.checked ? "Lights on 💡" : "Lights off");
  Cockpit.setLamp(el.checked);
}
$("#telHz").onchange = (e) => send({ t: "tel", hz: +e.target.value });
$$("[data-sys]").forEach((b) => (b.onclick = () => {
  const s = b.dataset.sys;
  if (s === "imucal-mag") return send({ t: "imucal", type: 1, start: true });
  if (s === "imucal-mag-end") return send({ t: "imucal", type: 1, start: false });
  if (s === "reboot" && !confirm("Really reboot the rover?")) return;
  send({ t: "sys", cmd: s });
}));

// ------------------------------------------------------------------ telemetry
const fmtAcc = (a) => a == null || a <= 0 ? "?" : a < 0.1 ? `${Math.round(a * 100)} cm` : a < 10 ? `${a.toFixed(1)} m` : `${Math.round(a)} m`;
function rtkText(g, rk) {
  if (!rk || !rk.avail) return "not configured";
  if (!rk.on) return "off";
  const st = { idle: "idle", connecting: "connecting", connected: "connected", receiving: "receiving" }[rk.state] || rk.state;
  const age = g.rtcm_age >= 0 ? ` · ${g.rtcm_age} s ago` : "";
  return `${st} · ${fmtB(rk.bytes || 0)}${age}`;
}
function kv(label, val) { return `<div class="kv"><span>${label}</span><b>${val}</b></div>`; }
function renderTel(t) {
  lastTel = t;
  const m = t.mcu || {}, r = m.rep || {}, g = t.gps || {}, l = t.lte || {}, s = t.sys || {}, srv = t.srv || {};
  $("#pBat b").textContent = r.bat != null ? `${r.bat} % · ${r.volt?.toFixed(1)} V` : "–";
  $("#pChg").hidden = !r.charging;
  $("#pBat").classList.toggle("charging", !!r.charging);
  $("#pLte b").textContent = l.mode ? `${l.mode} ${"▂▄▆█".slice(0, l.lvl || 0) || "·"} ${l.rsrp || ""} dBm` : "–";
  $("#pGps b").textContent = g.fix > 0 ? `${FIX_NAMES[g.fix] || "fix " + g.fix} ±${fmtAcc(g.acc)} · ${g.sats} sat` : `no fix (${g.sats || 0})`;
  $("#pGps").style.color = g.fix > 0 ? (FIX_COLORS[g.fix] || "") : "";
  const nv = t.nav || {};
  const today = Object.values(srv.today || {}).reduce((a, b) => a + b, 0);
  $("#pData b").textContent = `${fmtB(today)} / ${fmtB(srv.month || 0)}`;
  $("#tele").innerHTML = [
    kv("MCU", m.online ? "online" : "<span style=color:var(--bad)>offline</span>"),
    kv("Battery", r.bat != null ? `${r.bat} %` : "–"),
    kv("Voltage / current", r.volt != null ? `${r.volt.toFixed(1)} V · ${r.cur?.toFixed(2)} A` : "–"),
    kv("Command speed/turn", `${m.cmd_speed ?? 0} / ${m.cmd_ang ?? 0}`),
    kv("RPM (4 wheels)", (r.rpm || []).join(" · ") || "–"),
    kv("Heading (compass)", nv.comp_head >= 0 ? `${nv.comp_head}° (calibrated)` : (r.head != null ? `${r.head}° (uncalibrated)` : "–")),
    kv("Heading (fused)", nv.hsrc ? `${nv.head}° · ${nv.hsrc}` : "–"),
    kv("Compass calibration", nv.comp_cal === "cal" ? `in progress… ${nv.comp_n} samples` : (nv.comp_cal === "ok" ? "done" : "none")),
    kv("Gyroscope", { none: "no data", learning: "learning…", ok: "in use" }[nv.gyro] || "–"),
    kv("GPS", g.fix > 0 ? `${g.lat.toFixed(7)}, ${g.lon.toFixed(7)}` : "–"),
    kv("GPS fix / accuracy", g.fix > 0 ? `${FIX_NAMES[g.fix] || g.fix} · ±${fmtAcc(g.acc)}${g.acc_src === "est" ? " (estimate)" : ""}` : "–"),
    kv("GPS module", g.variant ? `LC29H(${g.variant}) · RTK ${g.rtk_capable ? "yes" : "no"}` : (g.ver || "–")),
    kv("RTK corrections", rtkText(g, srv.rtk)),
    kv("GPS speed / HDOP", g.fix > 0 ? `${g.kmh.toFixed(1)} km/h · ${g.hdop}` : "–"),
    kv("LTE operator", l.op || "–"),
    kv("RSRP / RSRQ / SINR", l.mode ? `${l.rsrp} / ${l.rsrq} / ${l.sinr}` : "–"),
    kv("wwan0 RX / TX", l.rx || l.tx ? `${fmtB(l.rx)} / ${fmtB(l.tx)}` : "–"),
    kv("WS link TX/RX", t.ws ? `${fmtB(t.ws.tx)} / ${fmtB(t.ws.rx)}` : "–"),
    kv("CPU temp / load", `${s.temp ? s.temp.toFixed(0) + " °C" : "–"} · ${s.load ?? "–"}`),
    kv("Agent uptime", t.up != null ? `${Math.floor(t.up / 60)} min` : "–"),
    kv("Viewers", srv.viewers ?? "–"),
  ].join("");
  if (m.lamp !== undefined && document.activeElement !== $("#lamp")) $("#lamp").checked = m.lamp;
  if (m.max_speed !== undefined && document.activeElement !== $("#spd")) { // sync slider with the value confirmed by the rover
    const pct = Math.max(10, Math.min(100, Math.round(m.max_speed * 100 / 5) * 5));
    if (+$("#spd").value !== pct) { $("#spd").value = pct; $("#spdV").textContent = pct + " %"; }
  }
  for (const c of CAMS) camViews[c].syncFromTel(t.cams && t.cams[c]);
  Audio2.syncFromTel(t.audio);
  Nav.syncFromTel(t.nav);
  Eco.sync(!!t.eco);
  // while the rover is clearly moving, the arrow = actual GPS course; when standing still, fused/compass
  updateMap(g, g.fix > 0 && g.kmh > 1.5 ? g.course : (nv.hsrc ? nv.head : r.head));
  Rtk.sync(srv.rtk, g);
  Cockpit.update(t);
}

function setOnline(on) {
  online = on;
  $("#pLink").classList.toggle("on", on);
  $("#pLink b").textContent = on ? "online" : "offline";
}

// ------------------------------------------------------------------ WebSocket
function connect() {
  const proto = location.protocol === "https:" ? "wss" : "ws";
  ws = new WebSocket(`${proto}://${location.host}/ws/ui${roverId ? "?rover=" + encodeURIComponent(roverId) : ""}`);
  ws.binaryType = "arraybuffer";
  ws.onopen = () => send({ t: "sub", cams: [...CAMS, "audio"] });
  ws.onclose = (e) => {
    setOnline(false);
    if (e.code === 4401) { location.href = "/login"; return; }
    setTimeout(connect, 2000);
  };
  ws.onmessage = (ev) => {
    if (typeof ev.data !== "string") {
      const b = new Uint8Array(ev.data);
      if (b[0] === 2) { Audio2.onPacket(b.subarray(8)); return; } // audio from the rover microphone
      const cam = CAMS[b[0]];
      const pts = ((b[4] << 24) | (b[5] << 16) | (b[6] << 8) | b[7]) >>> 0;
      if (cam) camViews[cam].onPacket(b[1], pts, b.subarray(8));
      return;
    }
    const o = JSON.parse(ev.data);
    switch (o.t) {
      case "hello": {
        roverId = o.rover;
        const sel = $("#roverSel");
        sel.innerHTML = (o.rovers.length ? o.rovers : [o.rover || "—"]).map((r) => `<option ${r === o.rover ? "selected" : ""}>${r}</option>`).join("");
        setOnline(o.online);
        track.setLatLngs((o.track || []).map((p) => [p[0], p[1]]));
        if (o.track && o.track.length) map.fitBounds(track.getBounds(), { maxZoom: 18 });
        if (o.tel) renderTel(o.tel);
        break;
      }
      case "rover":
        if (o.id === roverId) { setOnline(o.online); if (!o.online) toast("Rover disconnected"); }
        else if (o.online && !roverId) { send({ t: "select", rover: o.id }); }
        break;
      case "tel": setOnline(true); renderTel(o); break;
      case "err": toast(o.msg); break;
      case "track_cleared": track.setLatLngs([]); toast("Motion history cleared"); break;
    }
  };
}
$("#gallery").onclick = async (e) => {
  e.preventDefault();
  const list = await (await fetch("/api/snaps")).json();
  let box = $("#galleryBox");
  if (!box) { box = document.createElement("div"); box.id = "galleryBox"; document.body.appendChild(box); }
  box.innerHTML = `<div class="gh"><b>Saved snapshots (${list.length})</b><button id="gclose">✕ close</button></div>` +
    `<div class="gg">${list.map((f) => `<figure><a href="/snaps/${f}" target="_blank"><img loading="lazy" src="/snaps/${f}"></a><figcaption>${f}</figcaption></figure>`).join("") || "No snapshots yet."}</div>`;
  box.hidden = false;
  $("#gclose").onclick = () => (box.hidden = true);
};
$("#roverSel").onchange = (e) => { roverId = e.target.value; send({ t: "select", rover: roverId }); send({ t: "sub", cams: [...CAMS, "audio"] }); };
connect();


// ------------------------------------------------------------------ audio (Opus 16 kHz mono via WebCodecs)
const WORKLET = `
class RoverPlayer extends AudioWorkletProcessor {
  constructor() { super(); this.L = 32000; this.buf = new Float32Array(this.L); this.r = 0; this.w = 0; this.n = 0; this.primed = false;
    this.port.onmessage = (e) => { const d = e.data;
      if (this.n + d.length > 8000) { const drop = this.n + d.length - 4000; this.r = (this.r + drop) % this.L; this.n -= drop; }
      for (let i = 0; i < d.length; i++) { this.buf[this.w] = d[i]; this.w = (this.w + 1) % this.L; }
      this.n += d.length; }; }
  process(_, outs) { const o = outs[0][0];
    if (!this.primed && this.n < 1600) { o.fill(0); return true; }
    this.primed = true;
    for (let i = 0; i < o.length; i++) { if (this.n > 0) { o[i] = this.buf[this.r]; this.r = (this.r + 1) % this.L; this.n--; } else { o[i] = 0; this.primed = false; } }
    return true; } }
registerProcessor("rover-player", RoverPlayer);
class RoverCap extends AudioWorkletProcessor {
  constructor() { super(); this.acc = new Float32Array(320); this.k = 0; }
  process(ins) { const i = ins[0] && ins[0][0];
    if (i) for (let j = 0; j < i.length; j++) { this.acc[this.k++] = i[j]; if (this.k === 320) { this.port.postMessage(this.acc.slice(0)); this.k = 0; } }
    return true; } }
registerProcessor("rover-cap", RoverCap);
`;

const Audio2 = {
  ctx: null, player: null, dec: null, enc: null, stream: null, cap: null, talking: false,
  up: 0, down: 0, ts: 0, releaseT: null, pending: {},
  async ensureCtx() {
    if (!("AudioDecoder" in window) || !("AudioEncoder" in window)) { toast(INSECURE ? "Audio requires HTTPS – open the dashboard via https://" : "Browser does not support WebCodecs audio (use Chrome/Edge)"); throw new Error("no webcodecs"); }
    if (!this.ctx) {
      this.ctx = new AudioContext({ sampleRate: 16000, latencyHint: "interactive" });
      await this.ctx.audioWorklet.addModule(URL.createObjectURL(new Blob([WORKLET], { type: "text/javascript" })));
      this.player = new AudioWorkletNode(this.ctx, "rover-player");
      this.player.connect(this.ctx.destination);
    }
    if (this.ctx.state === "suspended") await this.ctx.resume();
  },
  ensureDecoder() {
    if (this.dec && this.dec.state === "configured") return;
    this.dec = new AudioDecoder({
      output: (ad) => {
        const n = ad.numberOfFrames, f = new Float32Array(n);
        ad.copyTo(f, { planeIndex: 0, format: "f32-planar" });
        const sr = ad.sampleRate; ad.close();
        let out = f;
        if (sr !== 16000) { // resampling (e.g. 48 kHz -> 16 kHz)
          const m = Math.floor(n * 16000 / sr); out = new Float32Array(m);
          for (let i = 0; i < m; i++) out[i] = f[Math.min(n - 1, Math.floor(i * sr / 16000))];
        }
        this.player && this.player.port.postMessage(out, [out.buffer]);
      },
      error: (e) => { console.warn("audio dec", e); this.dec = null; },
    });
    this.dec.configure({ codec: "opus", sampleRate: 16000, numberOfChannels: 1 });
  },
  onPacket(data) {
    this.down += data.length + 8;
    if (!this.ctx || !$("#mic").checked) return;
    try { this.ensureDecoder(); this.dec.decode(new EncodedAudioChunk({ type: "key", timestamp: (this.ts += 20000), data })); }
    catch (e) { console.warn(e); this.dec = null; }
  },
  async startTalk() {
    if (this.talking) return;
    try { await this.ensureCtx(); } catch (e) { return; }
    if (!$("#spk").checked) { $("#spk").checked = true; this.setSpk(); } // talking turns the speaker on
    clearTimeout(this.releaseT);
    if (!this.stream) {
      try {
        this.stream = await navigator.mediaDevices.getUserMedia({ audio: { echoCancellation: true, noiseSuppression: true, autoGainControl: true, channelCount: 1 } });
      } catch (e) { toast("Microphone not available: " + e.message + " (needs HTTPS and permission)"); return; }
      const src = this.ctx.createMediaStreamSource(this.stream);
      this.cap = new AudioWorkletNode(this.ctx, "rover-cap");
      const mute = this.ctx.createGain(); mute.gain.value = 0;
      src.connect(this.cap); this.cap.connect(mute); mute.connect(this.ctx.destination);
      this.cap.port.onmessage = (e) => this.onCapture(e.data);
    }
    if (!this.enc || this.enc.state !== "configured") {
      this.enc = new AudioEncoder({
        output: (chunk) => {
          const b = new Uint8Array(8 + chunk.byteLength); b[0] = 0x10; chunk.copyTo(b.subarray(8));
          if (ws && ws.readyState === 1) { ws.send(b); this.up += b.length; }
        },
        error: (e) => { console.warn("audio enc", e); this.enc = null; },
      });
      this.enc.configure({ codec: "opus", sampleRate: 16000, numberOfChannels: 1, bitrate: 24000 });
    }
    this.talking = true; $("#talk").classList.add("on");
  },
  onCapture(f32) {
    if (!this.talking || !this.enc || this.enc.state !== "configured") return;
    this.enc.encode(new AudioData({ format: "f32-planar", sampleRate: 16000, numberOfFrames: f32.length, numberOfChannels: 1, timestamp: performance.now() * 1000, data: f32 }));
  },
  stopTalk() {
    if (!this.talking) return;
    this.talking = false; $("#talk").classList.remove("on");
    // release the browser microphone after 20 s of inactivity (turns off the recording indicator)
    this.releaseT = setTimeout(() => { if (this.stream) { this.stream.getTracks().forEach((t) => t.stop()); this.stream = null; this.cap = null; } }, 20000);
  },
  setSpk() {
    const on = $("#spk").checked;
    this.pending.spk = Date.now();
    send({ t: "spk", on, v: +$("#spkVol").value });
  },
  async setMic() {
    const on = $("#mic").checked;
    if (on) { try { await this.ensureCtx(); } catch (e) { $("#mic").checked = false; return; } }
    this.pending.mic = Date.now();
    send({ t: "mic", on, v: +$("#micVol").value });
  },
  syncFromTel(a) {
    if (!a) return;
    const now = Date.now();
    if (!this.pending.spk || now - this.pending.spk > 4000) $("#spk").checked = !!a.spk;
    if (!this.pending.mic || now - this.pending.mic > 4000) $("#mic").checked = !!a.mic;
  },
};
$("#spk").onchange = () => Audio2.setSpk();
$("#mic").onchange = () => Audio2.setMic();
$("#spkVol").onchange = () => { if ($("#spk").checked) Audio2.setSpk(); };
$("#micVol").onchange = () => { if ($("#mic").checked) send({ t: "mic", on: true, v: +$("#micVol").value }); };
const talkBtn = $("#talk");
talkBtn.addEventListener("pointerdown", (e) => {
  e.preventDefault();
  if ($("#talkLatch").checked) { Audio2.talking ? Audio2.stopTalk() : Audio2.startTalk(); }
  else Audio2.startTalk();
});
const talkUp = () => { if (!$("#talkLatch").checked) Audio2.stopTalk(); };
talkBtn.addEventListener("pointerup", talkUp); talkBtn.addEventListener("pointerleave", talkUp);
addEventListener("keydown", (e) => {
  if (e.code !== "KeyT" || e.repeat) return;
  const tg = e.target; if (tg.tagName === "SELECT" || (tg.tagName === "INPUT" && !["checkbox", "button", "range"].includes(tg.type))) return;
  Audio2.startTalk();
});
addEventListener("keyup", (e) => { if (e.code === "KeyT" && !$("#talkLatch").checked) Audio2.stopTalk(); });
setInterval(() => {
  $("#audStat").textContent = `↑ ${Math.round(Audio2.up * 8 / 1000)} kb/s · ↓ ${Math.round(Audio2.down * 8 / 1000)} kb/s`;
  Audio2.up = 0; Audio2.down = 0;
}, 1000);


// ------------------------------------------------------------------ waypoint navigation
const Nav = {
  pts: [], markers: [], planning: false, state: "idle", idx: 0,
  line: L.polyline([], { color: "#e0a83b", weight: 3, dashArray: "6 6" }).addTo(map),
  load() { try { this.pts = JSON.parse(localStorage.getItem("rover_route") || "[]"); } catch (e) { this.pts = []; } this.redraw(); },
  save() { try { localStorage.setItem("rover_route", JSON.stringify(this.pts)); } catch (e) {} },
  redraw() {
    this.markers.forEach((m) => m.remove()); this.markers = [];
    this.pts.forEach((p, i) => {
      const cls = this.state !== "idle" && i < this.idx ? "done" : (this.state === "running" || this.state === "paused") && i === this.idx ? "cur" : "";
      const m = L.marker(p, { draggable: this.state === "idle" || this.state === "done", icon: L.divIcon({ className: "wpicon " + cls, html: String(i + 1), iconSize: [22, 22] }) }).addTo(map);
      m.on("dragend", () => { const ll = m.getLatLng(); this.pts[i] = [ll.lat, ll.lng]; this.save(); this.redraw(); });
      m.on("contextmenu", () => { if (this.state === "running") return; this.pts.splice(i, 1); this.save(); this.redraw(); });
      m.bindTooltip(`Point ${i + 1} — drag to move, right click = delete`);
      this.markers.push(m);
    });
    const start = haveFix ? [marker.getLatLng()] : [];
    const rest = this.state === "running" || this.state === "paused" ? this.pts.slice(this.idx) : this.pts;
    this.line.setLatLngs([...start, ...rest]);
    $("#navCount").textContent = `${this.pts.length} ${this.pts.length === 1 ? "point" : "points"}`;
  },
  setPlanning(on) {
    this.planning = on;
    $("#navPlan").classList.toggle("active", on);
    $("#map").classList.toggle("planning", on);
    if (on) { $("#follow").checked = false; toast("Click on the map – each click adds a route point"); }
    $("#navPlan").textContent = on ? "✔ Done" : "✏ Plan route";
  },
  start() {
    if (!this.pts.length) return toast("Plan a route first (✏ Plan route)");
    if (!online) return toast("Rover is offline");
    this.setPlanning(false);
    send({ t: "nav", cmd: "start", wps: this.pts, speed: +$("#navSpd").value / 100, radius: +$("#navRad").value });
    toast(`Route sent: ${this.pts.length} points`);
  },
  syncFromTel(n) {
    if (!n) return;
    const changed = n.state !== this.state || n.idx !== this.idx;
    this.state = n.state; this.idx = n.idx;
    const pause = $("#navPause");
    pause.textContent = n.state === "paused" ? "▶ Resume" : "⏸ Pause";
    const names = { idle: "inactive", running: "running", paused: "paused", done: "done" };
    let txt = `Route: ${names[n.state] || n.state}`;
    if (n.state === "running" || n.state === "paused") {
      txt += ` · point ${n.idx + 1}/${n.n} · ${n.dist.toFixed(1)} m`;
      if (n.hsrc) txt += ` · error ${n.herr > 0 ? "+" : ""}${n.herr}°`;
      if (n.xte) txt += ` · off-line ${n.xte > 0 ? "+" : ""}${n.xte} m`;
    }
    if (n.msg) txt += ` · ${n.msg}`;
    $("#navStat").textContent = txt;
    if (changed) this.redraw(); else if (haveFix) this.line.setLatLngs([marker.getLatLng(), ...(n.state === "running" || n.state === "paused" ? this.pts.slice(this.idx) : this.pts)]);
  },
};
map.on("click", (e) => {
  if (!Nav.planning) return;
  Nav.pts.push([+e.latlng.lat.toFixed(7), +e.latlng.lng.toFixed(7)]); Nav.save(); Nav.redraw();
});
$("#navPlan").onclick = () => Nav.setPlanning(!Nav.planning);
$("#navClear").onclick = () => { if (Nav.state === "running") return toast("Cancel the running route first"); Nav.pts = []; Nav.save(); Nav.redraw(); };
$("#navStart").onclick = () => Nav.start();
$("#navPause").onclick = () => send({ t: "nav", cmd: Nav.state === "paused" ? "resume" : "pause" });
$("#navAbort").onclick = () => send({ t: "nav", cmd: "abort" });
$("#navSpd").oninput = (e) => { $("#navSpdV").textContent = e.target.value + " %"; };
Nav.load();


// ------------------------------------------------------------------ power saving
const Eco = {
  on: false, pendingT: 0,
  sync(on) {
    if (Date.now() - this.pendingT < 5000 && on !== $("#eco").checked) return; // wait for the rover to confirm
    this.apply(on);
  },
  apply(on) {
    this.on = on;
    $("#eco").checked = on;
    $("#pEco").hidden = !on;
    $("#ecoNote").hidden = !on;
    document.body.classList.toggle("eco", on);
    if (on) {
      $$(".preset").forEach((s) => (s.value = "eco"));
      if (Audio2.talking) Audio2.stopTalk();
      $("#telHz").value = "eco";
    } else if ($("#telHz").value === "eco") $("#telHz").value = "1";
  },
};
$("#eco").onchange = (e) => {
  const on = e.target.checked;
  if (on && !confirm("Enable power saving?\n\n• telemetry 1×/minute\n• speed halved\n• cameras only 320×180 / 5 fps\n• audio unavailable")) { e.target.checked = false; return; }
  Eco.pendingT = Date.now();
  Eco.apply(on);
  send({ t: "eco", on });
  if (!on) send({ t: "tel", hz: +$("#telHz").value || 1 });
};

// ------------------------------------------------------------------ RTK corrections
const Rtk = {
  pendingT: 0,
  setup(cfg) {
    $("#rtkRow").hidden = !cfg.rtk;
    $("#rtk").onchange = (e) => { this.pendingT = Date.now(); send({ t: "rtk", on: e.target.checked }); };
  },
  sync(rk, g) {
    if (!rk || !rk.avail) return;
    $("#rtkRow").hidden = false;
    if (Date.now() - this.pendingT > 4000) $("#rtk").checked = !!rk.on;
    const note = $("#rtkNote");
    let msg = "";
    if (g && g.variant && !g.rtk_capable) msg = `GPS module LC29H(${g.variant}) does not support RTK – corrections have no effect.`;
    else if (rk.on && g && g.fix !== 4 && g.fix !== 5 && rk.state === "receiving") msg = "Corrections are arriving – RTK float/fix needs open sky and may take a minute.";
    else if (rk.on && /^error/.test(rk.state)) msg = "Correction source: " + rk.state;
    note.textContent = msg; note.hidden = !msg;
  },
};

// ------------------------------------------------------------------ Cockpit (HUD)
// Full-viewport overlay: front camera fills the view, rear camera as a mirrored rear-view mirror,
// circular speedometer (bottom-right) with an inner speed-level ring, circular map (bottom-left).
// Reuses the existing camera canvases and map node (moved in, restored on close) - no extra decoders.
const Cockpit = {
  open: false, orig: {}, autoCam: [], t0: 0, tick: null, MAX: 4,
  init() {
    this.el = $("#cockpit-view");
    this.buildGauge();
    $("#cockpit").onclick = () => this.toggle();
    $("#ckptClose").onclick = () => this.close();
    $("#ckptFs").onclick = () => this.fullscreen();
    document.addEventListener("keydown", (e) => { if (e.key === "Escape" && this.open && !document.fullscreenElement) this.close(); });
  },
  toggle() { this.open ? this.close() : this.openView(); },
  buildGauge() {
    const M = this.MAX;
    $("#ckptGauge").innerHTML = `<svg viewBox="0 0 200 200">
      <circle class="g-track" cx="100" cy="100" r="80" transform="rotate(135 100 100)"/>
      <circle class="g-arc" id="gArc" cx="100" cy="100" r="80" transform="rotate(135 100 100)"/>
      <circle class="g-lvl-track" cx="100" cy="100" r="66" transform="rotate(135 100 100)"/>
      <circle class="g-lvl-arc" id="gLvl" cx="100" cy="100" r="66" transform="rotate(135 100 100)"/>
      <text class="g-tick" x="30" y="178" text-anchor="middle">0</text>
      <text class="g-tick" x="100" y="26" text-anchor="middle">${M / 2}</text>
      <text class="g-tick" x="170" y="178" text-anchor="middle">${M}</text>
      <text class="g-num" id="gNum" x="100" y="98" text-anchor="middle">0.00</text>
      <text class="g-unit" x="100" y="118" text-anchor="middle">KM/H</text>
    </svg><div class="g-sub" id="gSub">
      <span id="ckptBat">🔋 –</span><span id="ckptSig">📶 ·</span>
      <span id="ckptLvl">⚡ –</span><span id="ckptLamp">💡</span>
    </div>`;
  },
  openView() {
    this.open = true;
    this.autoCam = [];
    for (const c of CAMS) { // enable cameras if off (restored on close)
      const v = camViews[c];
      if (!v.toggle.checked) { v.toggle.checked = true; v.apply(); this.autoCam.push(c); }
    }
    const mapEl = $("#map");
    this.orig.front = camViews.front.canvas.parentNode;
    this.orig.rear = camViews.rear.canvas.parentNode;
    this.orig.map = mapEl.parentNode;
    $("#ckptFront").appendChild(camViews.front.canvas);
    $("#ckptMirror").appendChild(camViews.rear.canvas);
    $("#ckptMap").appendChild(mapEl);
    $("#follow").checked = true; // HUD follows the rover
    this.el.hidden = false;
    document.body.classList.add("cockpit-open");
    this.t0 = Date.now(); this.updateClock();
    this.tick = setInterval(() => this.updateClock(), 1000);
    setTimeout(() => map.invalidateSize(), 80);
    this.setLevel(+$("#spd").value / 100); // pre-fill from controls until telemetry arrives
    this.setLamp($("#lamp").checked);
    if (lastTel) this.update(lastTel);
  },
  restore(node, parent) { if (node && parent) parent.insertBefore(node, parent.firstChild); },
  close() {
    if (!this.open) return;
    this.open = false;
    clearInterval(this.tick);
    if (document.fullscreenElement) document.exitFullscreen().catch(() => {});
    this.restore(camViews.front.canvas, this.orig.front);
    this.restore(camViews.rear.canvas, this.orig.rear);
    this.restore($("#map"), this.orig.map);
    this.el.hidden = true;
    document.body.classList.remove("cockpit-open");
    setTimeout(() => map.invalidateSize(), 80);
    for (const c of this.autoCam) { const v = camViews[c]; v.toggle.checked = false; v.apply(); }
    this.autoCam = [];
  },
  fullscreen() {
    if (document.fullscreenElement) document.exitFullscreen().catch(() => {});
    else if (this.el.requestFullscreen) this.el.requestFullscreen().catch(() => {});
  },
  updateClock() {
    const s = Math.max(0, Math.floor((Date.now() - this.t0) / 1000));
    $("#ckptClock").textContent = `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
  },
  update(t) {
    if (!this.open) return;
    const m = t.mcu || {}, g = t.gps || {}, r = m.rep || {}, l = t.lte || {};
    const kmh = g.fix > 0 ? Math.max(0, g.kmh || 0) : 0;
    const f = Math.min(1, kmh / this.MAX);
    const arc = $("#gArc"); if (arc) arc.style.strokeDasharray = (f * 376.99).toFixed(1) + " 502.65";
    const num = $("#gNum"); if (num) num.textContent = kmh.toFixed(2);
    const bat = $("#ckptBat"); if (bat) bat.textContent = "🔋 " + (r.bat != null ? r.bat + "%" : "–");
    const bars = l.mode ? ("▂▄▆█".slice(0, l.lvl || 0) || "·") : "·";
    const sig = $("#ckptSig"); if (sig) sig.textContent = "📶 " + bars;
    this.setLevel(m.max_speed);   // speed level (limiter) confirmed by the rover
    this.setLamp(m.lamp);         // actual lights state from telemetry
  },
  // Speed level: the inner ring mirrors the speedometer shape and fills according to max speed.
  setLevel(ms) {
    if (ms == null) return;
    this.level = ms;
    const fl = Math.max(0, Math.min(1, ms));
    const a = $("#gLvl"); if (a) a.style.strokeDasharray = (fl * 311.0).toFixed(1) + " 414.69";
    const n = $("#ckptLvl"); if (n) n.textContent = "⚡ " + Math.round(ms * 100) + "%";
  },
  setLamp(on) {
    if (on == null) return;
    this.lamp = !!on;
    const el = $("#ckptLamp"); if (el) el.classList.toggle("on", this.lamp);
  },
};
Cockpit.init();
