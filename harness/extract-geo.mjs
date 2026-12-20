import fs from "node:fs";
const src = fs.readFileSync("_ref/grok-icon-study/replica/geometry-data.js", "utf8");

function balancedJSON(fromIdx) {
  const start = src.indexOf("{", fromIdx);
  if (start < 0) throw new Error("no {");
  let depth = 0, inStr = false, esc = false;
  for (let i = start; i < src.length; i++) {
    const c = src[i];
    if (inStr) {
      if (esc) esc = false;
      else if (c === "\\") esc = true;
      else if (c === '"') inStr = false;
      continue;
    }
    if (c === '"') inStr = true;
    else if (c === "{") depth++;
    else if (c === "}") {
      depth--;
      if (depth === 0) return src.slice(start, i + 1);
    }
  }
  throw new Error("unbalanced");
}

const geo = JSON.parse(balancedJSON(src.indexOf("window.GROK_GEO =")));
const solidsSrc = src.indexOf("window.GROK_GEO.solids =");
if (solidsSrc < 0) throw new Error("solids not found");
const solidsRaw = balancedJSON(src.indexOf("window.GROK_GEO.solids ="));
geo.solids = JSON.parse(
  solidsRaw
    .replace(/([{,]\s*)([A-Za-z_][\w-]*)\s*:/g, '$1"$2":')
    .replace(/,(\s*[}\]])/g, "$1")
);
fs.writeFileSync("assets/geo.json", JSON.stringify(geo));
console.log("eyes:", geo.eyes.length, "shapes:", Object.keys(geo.shapes).length,
  "solids:", Object.keys(geo.solids).length, "Re:", geo.Re);
