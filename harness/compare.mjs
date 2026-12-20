#!/usr/bin/env node
// Compares Go parity snapshots against the reference page snapshots produced by
// harness/parity.mjs. Both are arrays of { frame, big, small }.
//
// usage: node harness/compare.mjs --js _out/js_snap.json --go _out/go_snap.json [--tol 0.01] [--top 40]
import { readFileSync } from "node:fs";

function arg(name, def) {
  const i = process.argv.indexOf(`--${name}`);
  return i >= 0 && i + 1 < process.argv.length ? process.argv[i + 1] : def;
}
const JS = arg("js", "");
const GO = arg("go", "");
const TOL = parseFloat(arg("tol", "0.01"));
const TOP = parseInt(arg("top", "40"), 10);
if (!JS || !GO) {
  console.error("need --js and --go");
  process.exit(2);
}
const js = JSON.parse(readFileSync(JS, "utf8"));
const go = JSON.parse(readFileSync(GO, "utf8"));
const byFrame = new Map(go.map((s) => [s.frame, s]));

const stats = new Map(); // key -> { max, frame, js, go, count, bad }
function note(key, a, b, frame) {
  if (typeof a === "number" && typeof b === "number") {
    const d = Math.abs(a - b);
    const s = stats.get(key) || { max: 0, frame: 0, js: 0, go: 0, bad: 0, n: 0 };
    s.n++;
    if (d > s.max) { s.max = d; s.frame = frame; s.js = a; s.go = b; }
    if (!(d <= TOL * Math.max(1, Math.abs(a)))) s.bad++;
    stats.set(key, s);
  } else if (a !== b) {
    const s = stats.get(key) || { max: Infinity, frame: 0, js: "", go: "", bad: 0, n: 0 };
    s.n++;
    s.bad++;
    if (s.frame === 0) { s.frame = frame; s.js = a; s.go = b; }
    stats.set(key, s);
  }
}
function walk(prefix, a, b, frame) {
  if (a == null && b == null) return;
  if (a == null || b == null) { note(prefix, a == null ? "null" : typeof a, b == null ? "null" : typeof b, frame); return; }
  if (Array.isArray(a) && Array.isArray(b)) {
    const n = Math.max(a.length, b.length);
    for (let i = 0; i < n; i++) walk(`${prefix}[${i}]`, a[i], b[i], frame);
    return;
  }
  if (typeof a === "object" && typeof b === "object") {
    for (const k of new Set([...Object.keys(a), ...Object.keys(b)])) {
      if (k === "bodyDHead" || k === "confetti" || k === "ribbons" || k === "particles" || k === "bodyKind" || k === "firstP") continue;
      walk(prefix ? `${prefix}.${k}` : k, a[k], b[k], frame);
    }
    return;
  }
  note(prefix, a, b, frame);
}

let frames = 0;
for (const j of js) {
  const g = byFrame.get(j.frame);
  if (!g) continue;
  frames++;
  walk("big", j.big, g.big, j.frame);
  walk("small", j.small, g.small, j.frame);
}
const rows = [...stats.entries()].sort((x, y) => (y[1].bad - x[1].bad) || (y[1].max - x[1].max));
console.log(`compared ${frames}/${js.length} js frames against ${go.length} go frames, tol=${TOL}`);
console.log("field".padEnd(34), "bad/frames".padEnd(12), "maxAbsDiff".padEnd(14), "firstFrame", "js / go @ worst");
for (const [k, s] of rows.slice(0, TOP)) {
  const fmt = (v) => (typeof v === "number" ? (Math.abs(v) >= 1e4 || (Math.abs(v) < 1e-3 && v !== 0) ? v.toExponential(3) : v.toFixed(4)) : String(v));
  console.log(k.padEnd(34), `${s.bad}/${s.n}`.padEnd(12), fmt(s.max).padEnd(14), String(s.frame).padEnd(10), `${fmt(s.js)} / ${fmt(s.go)}`);
}
const badFields = rows.filter(([, s]) => s.bad > 0).length;
console.log(`\n${badFields} field(s) exceed tolerance`);
