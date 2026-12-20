#!/usr/bin/env node
// Tiny static file server for previewing the reference replica page and the
// parity harness page in a local browser (root = repo root, one level above
// this file). No dependencies.
//
// usage: node harness/serve.mjs [port]
//   GET /            -> 302 to the reference replica page
//   GET /harness/    -> 302 to the deterministic parity harness page
import { createServer } from "node:http";
import { readFile } from "node:fs/promises";
import { extname, resolve, sep } from "node:path";
import { fileURLToPath } from "node:url";

const ROOT = resolve(fileURLToPath(new URL("../", import.meta.url)));
const PORT = parseInt(process.argv[2] || "8734", 10);
const TYPES = {
  ".html": "text/html; charset=utf-8",
  ".js": "text/javascript; charset=utf-8",
  ".mjs": "text/javascript; charset=utf-8",
  ".json": "application/json; charset=utf-8",
  ".css": "text/css; charset=utf-8",
  ".png": "image/png",
  ".wasm": "application/wasm",
};
const REDIRECTS = {
  "/": "/_ref/grok-icon-study/replica/index.html",
  "/harness": "/harness/parity.html",
  "/harness/": "/harness/parity.html",
};

createServer(async (req, res) => {
  try {
    const path = decodeURIComponent(new URL(req.url, "http://x").pathname);
    if (REDIRECTS[path]) {
      res.writeHead(302, { Location: REDIRECTS[path] });
      return res.end();
    }
    const fp = resolve(ROOT, "." + path);
    if (fp !== ROOT && !fp.startsWith(ROOT + sep)) {
      res.writeHead(403);
      return res.end("forbidden");
    }
    const buf = await readFile(fp);
    res.writeHead(200, {
      "Content-Type": TYPES[extname(fp).toLowerCase()] || "application/octet-stream",
      "Cache-Control": "no-store",
    });
    res.end(buf);
  } catch (err) {
    res.writeHead(404, { "Content-Type": "text/plain" });
    res.end("not found: " + (err && err.code ? err.code : "error"));
  }
}).listen(PORT, "127.0.0.1", () => {
  console.log(`serving ${ROOT} at http://127.0.0.1:${PORT}/`);
});
