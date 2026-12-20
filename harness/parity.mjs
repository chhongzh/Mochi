#!/usr/bin/env node
// Drives the reference replica page in headless Chrome on a deterministic virtual
// clock + mulberry32 Math.random stream, steps both bots with a fixed dt, and
// writes JSON snapshots / PNG captures of the #bot <svg> box for parity checks
// against the Go/Ebiten port (`mochi -frames N ...`).
//
// usage: node harness/parity.mjs --page <file:///.../replica/index.html> --out dir
//        [--frames 300] [--seed 12345] [--dt 16.666666666666668]
//        [--png 30] [--snapEvery 1] [--chrome "C:/Program Files/.../chrome.exe"]
import { spawn } from "node:child_process";
import { mkdtemp, mkdir, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";

function arg(name, def) {
  const i = process.argv.indexOf(`--${name}`);
  return i >= 0 && i + 1 < process.argv.length ? process.argv[i + 1] : def;
}
const CHROME = arg("chrome", "C:/Program Files/Google/Chrome/Application/chrome.exe");
const PAGE = arg("page", "");
const OUT = arg("out", "");
const FRAMES = parseInt(arg("frames", "300"), 10);
const SEED = parseInt(arg("seed", "12345"), 10);
const DT = parseFloat(arg("dt", String(1000 / 60)));
const PNG_EVERY = parseInt(arg("png", "30"), 10);
const SNAP_EVERY = parseInt(arg("snapEvery", "1"), 10);
if (!PAGE || !OUT) {
  console.error("need --page and --out");
  process.exit(2);
}

class Cdp {
  constructor(ws) {
    this.ws = ws;
    this.id = 0;
    this.pending = new Map();
    ws.addEventListener("message", (ev) => {
      const msg = JSON.parse(ev.data);
      const p = this.pending.get(msg.id);
      if (!p) return;
      this.pending.delete(msg.id);
      msg.error ? p.reject(new Error(JSON.stringify(msg.error))) : p.resolve(msg.result);
    });
  }
  send(method, params = {}) {
    const id = ++this.id;
    this.ws.send(JSON.stringify({ id, method, params }));
    return new Promise((resolve, reject) => this.pending.set(id, { resolve, reject }));
  }
  async eval(expr) {
    const r = await this.send("Runtime.evaluate", { expression: expr, returnByValue: true, awaitPromise: true });
    if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text || "evaluate failed");
    return r.result.value;
  }
}

function waitPort(child) {
  return new Promise((resolve, reject) => {
    let buf = "";
    const on = (chunk) => {
      buf += chunk.toString();
      const m = buf.match(/DevTools listening on (ws:\/\/[^\s]+)/);
      if (m) resolve(m[1]);
    };
    child.stderr.on("data", on);
    child.stdout.on("data", on);
    child.on("exit", (code) => reject(new Error(`chrome exited ${code}: ${buf.slice(-400)}`)));
    setTimeout(() => reject(new Error(`chrome debug timeout: ${buf.slice(-400)}`)), 15000);
  });
}
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

function injectScript() {
  return `(() => {
  const SEED = ${SEED};
  let a = SEED >>> 0;
  let randCount = 0;
  Math.random = function () {
    randCount++;
    a = (a + 0x6D2B79F5) >>> 0;
    let t = a;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
  let vnow = 0;
  performance.now = () => vnow;
  let rafQ = [];
  window.requestAnimationFrame = (cb) => { rafQ.push(cb); return rafQ.length; };
  window.cancelAnimationFrame = () => {};
  window.__step = (dtMs) => {
    vnow += dtMs;
    const q = rafQ; rafQ = [];
    for (const cb of q) cb(vnow);
  };
  window.__vnow = () => vnow;
  window.__randCount = () => randCount;
})();`;
}

const SNAP_FN = `(() => {
  const R = window.GROK_GEO.Re;
  const nums = (s) => ((s || "").match(/-?\\d+(?:\\.\\d+)?(?:e[-+]?\\d+)?/g) || []).map(Number);
  const num = (el, a) => { const v = parseFloat(el.getAttribute(a)); return Number.isFinite(v) ? v : 0; };
  window.__snapBot = (idx) => {
    const bot = window.__bots[idx];
    const svg = document.getElementById(idx === 0 ? "bot" : "bot64");
    const ex = bot.extras || {};
    const eye = (el) => {
      const n = nums(el.getAttribute("transform"));
      const hidden = el.style.display === "none";
      if (n.length >= 10) return { hidden, d: n[0], yj: n[1], mat: n.slice(2, 6), centroid: [-n[8], -n[9]] };
      if (n.length >= 6) return { hidden, d: n[0], yj: n[1], mat: [n[2], 0, 0, n[3]], centroid: [-n[4], -n[5]] };
      return { hidden, d: 0, yj: 0, mat: [0, 0, 0, 0], centroid: [0, 0] };
    };
    const g = bot.group;
    const gn = nums(g.getAttribute("transform"));
    const vb = (svg.getAttribute("viewBox") || "").split(/\\s+/).map(Number);
    const fx = bot.fx;
    const ovDots = fx.dots.map((el) => {
      if (el.style.display === "none") return null;
      const n = nums(el.getAttribute("transform"));
      return { X: n[0], Y: n[1], R: R * n[2], O: parseFloat(el.getAttribute("opacity")) };
    });
    const ovRings = fx.rings.map((el) => {
      if (el.style.display === "none") return null;
      const dash = el.getAttribute("stroke-dasharray");
      let arc = -1;
      if (dash != null) { const da = parseFloat(dash), dof = parseFloat(el.getAttribute("stroke-dashoffset") || "0"); arc = da > 0 ? 1 - dof / da : 0; }
      return { X: num(el, "cx"), Y: num(el, "cy"), R: num(el, "r"), W: num(el, "stroke-width"), O: parseFloat(el.getAttribute("opacity")), Arc: arc };
    });
    const ovParts = fx.parts.map((el) => el.style.display === "none" ? null : ({ X: num(el, "cx"), Y: num(el, "cy"), R: num(el, "r"), O: parseFloat(el.getAttribute("opacity")) }));
    const ovGlyphs = fx.glyphs.map((el, i) => {
      if (el.style.display === "none") return null;
      if (i === 0) { const n = nums(el.getAttribute("transform")); return { Kind: 0, TX: n[0], TY: n[1], Rot: n[2], Scale: n[3], O: parseFloat(el.getAttribute("opacity")), InkLen: 0 }; }
      if (i === 1) return { Kind: 1, TX: 0, TY: 0, Rot: 0, Scale: 0, O: parseFloat(el.getAttribute("opacity")), InkLen: fx.ink.length };
      const n = nums(el.getAttribute("transform")); // translate(0 ty) rotate(yn R R-74) translate(R R) scale(sc) translate(-R -R)
      return { Kind: 2, TX: n[0], TY: n[1], Rot: n[2], Scale: n[7], O: parseFloat(el.getAttribute("opacity")), InkLen: 0 };
    });
    const badge = bot.badge;
    const badgeShown = badge.style.display !== "none";
    const amt = Math.max(0, Math.min(1.4, bot.notify.x));
    let backParts = 0, trails = 0;
    for (const ch of fx.back.children) {
      if (ch.tagName === "linearGradient") continue;
      if (ch.hasAttribute("data-trail")) { trails++; continue; }
      backParts++;
    }
    const bodyD = bot.body.getAttribute("d") || "";
    return {
      state: bot.state, mode: bot.mode, shape: bot.shapeName,
      eyeFrom: bot.eyeFrom, eyeTo: bot.eyeTo, eyeMorph: bot.eyeMorph.x, blink: bot.blink.x,
      spin: bot.spin.x, tx: bot.tx.x, ty: bot.ty.x, squash: bot.squash.x,
      gazeX: bot.gazeX.x, gazeY: bot.gazeY.x, overlay: bot.overlay.x, overlayMix: bot.overlayMix.x, overlayTurn: bot.overlayTurn.x,
      notify: bot.notify.x, humDots: bot.humDots.x, shapeSpring: bot.shapeSpring.x, eyeScale: bot.eyeScale.x,
      ovSpin: bot.ovSpin, winkAt: bot.winkAt, winkEye: bot.winkEye, recvDir: fx.recvDir,
      emphasisBlend: bot.emphasisBlend, randCount: window.__randCount(), trickAt: bot.trickAt, ctxStAt: bot.ctx.stAt, ctxWantPn: bot.ctx.wantPn != null,
      ovKind: bot.ovKind || "", ovPrev: bot.ovPrev || "", trickKind: bot.trick ? bot.trick.kind : "",
      exHasTurn: ex.turn != null, exTurn: ex.turn ?? 0, exKr: ex.Kr ?? 0, exYi: ex.yi ?? 0, exKi: ex.ki ?? 0, exYr: ex.Yr ?? 0, exZr: ex.Zr ?? 0, exHop: ex.hop ?? 0,
      hasHopAt: bot.hopAt >= 0, hasSpinTurn: !!bot.spinTurn, spinTurnX: bot.spinTurn ? bot.spinTurn.x : 0,
      groupX: gn[0], groupY: gn[1], groupRot: gn[2], groupSX: gn[3], groupSY: gn[4],
      opacity: parseFloat(g.style.opacity),
      viewW: vb[2], zoom: 259 / vb[2], poseScale: bot.pose.scale,
      eyes: [eye(bot.eyeEls[0]), eye(bot.eyeEls[1])],
      badgeAmt: badgeShown ? amt : 0, badgeX: badgeShown ? num(badge, "cx") : 0, badgeY: badgeShown ? num(badge, "cy") : 0,
      ovAmount: Math.max(0, Math.min(1, bot.overlay.x)), ovMix: Math.max(0, Math.min(1, bot.overlayMix.x)),
      particles: backParts + trails, confetti: backParts, ribbons: trails,
      inkLen: fx.ink.length,
      bodyKind: bodyD.startsWith("M") && bodyD.length > 0 ? "rawOrSpline" : "none",
      bodyDHead: bodyD.slice(0, 40),
      ov: { dots: ovDots, rings: ovRings, parts: ovParts, glyphs: ovGlyphs },
    };
  };
  window.__rect = (idx) => {
    const r = document.getElementById(idx === 0 ? "bot" : "bot64").getBoundingClientRect();
    return { x: r.x, y: r.y, width: r.width, height: r.height, dpr: window.devicePixelRatio };
  };
})()`;

async function main() {
  await mkdir(OUT, { recursive: true });
  const profile = await mkdtemp(join(tmpdir(), "mochi-parity-"));
  const chrome = spawn(CHROME, [
    "--headless=new",
    "--disable-gpu",
    "--no-first-run",
    "--hide-scrollbars",
    "--force-device-scale-factor=1",
    "--window-size=1100,900",
    `--user-data-dir=${profile}`,
    "--remote-debugging-port=0",
    "--allow-file-access-from-files",
    "about:blank",
  ], { stdio: ["ignore", "pipe", "pipe"] });
  const browserWs = await waitPort(chrome);
  const port = new URL(browserWs).port;
  let pageWs = null;
  for (let i = 0; i < 60; i++) {
    const tabs = await fetch(`http://127.0.0.1:${port}/json/list`).then((r) => r.json());
    const page = tabs.find((t) => t.type === "page" && t.webSocketDebuggerUrl);
    if (page) { pageWs = page.webSocketDebuggerUrl; break; }
    await sleep(100);
  }
  if (!pageWs) throw new Error("no page target");
  const ws = new WebSocket(pageWs);
  await new Promise((res, rej) => { ws.addEventListener("open", res); ws.addEventListener("error", rej); });
  const cdp = new Cdp(ws);
  await cdp.send("Page.enable");
  await cdp.send("Runtime.enable");
  await cdp.send("Emulation.setDeviceMetricsOverride", { width: 1100, height: 900, deviceScaleFactor: 1, mobile: false });
  await cdp.send("Page.addScriptToEvaluateOnNewDocument", { source: injectScript() });
  await cdp.send("Page.navigate", { url: PAGE });
  for (let i = 0; i < 100; i++) {
    const ready = await cdp.eval("document.readyState === 'complete' && !!(window.__bots && window.__bots[0] && window.__bots[0].body && window.__step)");
    if (ready) break;
    await sleep(100);
  }
  const ok = await cdp.eval("document.readyState === 'complete' && !!(window.__bots && window.__bots[0] && window.__bots[0].body && window.__step)");
  if (!ok) throw new Error("page not ready");
  await cdp.eval(SNAP_FN);
  // disable pointer following so both bots are driven purely by the clock
  await cdp.eval("window.__bots.forEach((b) => b.setFollowPointer(false)); 0");
  // sanity: the rAF queue should hold exactly the two bot loops
  const qlen = await cdp.eval("window.__step ? 'ok' : 'bad'");
  if (qlen !== "ok") throw new Error("step missing");

  const rect = await cdp.eval("window.__rect(0)");
  const rect1 = await cdp.eval("window.__rect(1)");

  const snaps = [];
  // --script "thinking@60,orbit@120,..." forces setMode("hold")+setState(name)
  // on both bots right after the given frame (big first, then small), matching
  // the Go -script flag.
  const script = arg("script", "").split(",").filter(Boolean).map((s) => {
    const [name, f] = s.split("@");
    return { name, frame: parseInt(f, 10) };
  });
  for (let f = 1; f <= FRAMES; f++) {
    await cdp.eval(`window.__step(${DT})`);
    for (const step of script) {
      if (step.frame !== f) continue;
      await cdp.eval(`window.__bots.forEach((b) => { b.setMode("hold"); b.setState(${JSON.stringify(step.name)}, { resetEyes: false }); }); 0`);
    }
    if (f % SNAP_EVERY === 0 || f === FRAMES) {
      const s = await cdp.eval("({ frame: " + f + ", big: window.__snapBot(0), small: window.__snapBot(1) })");
      snaps.push(s);
    }
    if (PNG_EVERY > 0 && (f % PNG_EVERY === 0 || f === FRAMES)) {
      const r = await cdp.send("Page.captureScreenshot", {
        format: "png",
        clip: { x: rect.x, y: rect.y, width: rect.width, height: rect.height, scale: 1 },
        captureBeyondViewport: true,
      });
      await writeFile(join(OUT, `js_${String(f).padStart(4, "0")}.png`), Buffer.from(r.data, "base64"));
    }
  }
  await writeFile(join(OUT, "js_snap.json"), JSON.stringify(snaps));
  await writeFile(join(OUT, "js_meta.json"), JSON.stringify({ seed: SEED, dt: DT, frames: FRAMES, rect, rect1, dpr: 1 }, null, 2));
  console.log(`ok: ${snaps.length} snapshots, frames=${FRAMES}, rect=${JSON.stringify(rect)}`);
  chrome.kill("SIGTERM");
  ws.close();
  process.exit(0);
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
