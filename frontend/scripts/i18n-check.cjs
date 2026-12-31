// Checks that every tx("...") text in src has a translation in each
// src/locales/*.json with the same {placeholders}, and lists unused entries.
// Run: node scripts/i18n-check.cjs   (exits 1 on a problem)
const ts = require("typescript");
const fs = require("fs");
const path = require("path");

const src = path.join(__dirname, "..", "src");
const keys = new Set(["Runs in Ollama.", "Strong at writing and code. Text only, so it can't run Pilot. Slow to start."]); // notes from setup.go
function walk(dir) {
  for (const f of fs.readdirSync(dir)) {
    const p = path.join(dir, f);
    if (fs.statSync(p).isDirectory()) {
      if (f !== "locales") walk(p);
      continue;
    }
    if (!/\.tsx?$/.test(f)) continue;
    const sf = ts.createSourceFile(p, fs.readFileSync(p, "utf8"), ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
    const visit = (n) => {
      if (ts.isCallExpression(n) && ts.isIdentifier(n.expression) && n.expression.text === "tx" && n.arguments.length) {
        const a = n.arguments[0];
        if (ts.isStringLiteral(a) || ts.isNoSubstitutionTemplateLiteral(a)) keys.add(a.text);
      }
      ts.forEachChild(n, visit);
    };
    visit(sf);
  }
}
walk(src);
const holes = (s) => (s.match(/\{\w+\}/g) || []).sort().join(",");
let bad = 0;
for (const f of fs.readdirSync(path.join(src, "locales"))) {
  const loc = JSON.parse(fs.readFileSync(path.join(src, "locales", f), "utf8"));
  for (const k of keys) {
    if (!(k in loc)) { console.log(`${f}: missing ${JSON.stringify(k)}`); bad++; }
    else if (holes(k) !== holes(loc[k])) { console.log(`${f}: placeholders differ in ${JSON.stringify(k)}`); bad++; }
  }
  for (const k of Object.keys(loc)) if (!keys.has(k)) console.log(`${f}: unused ${JSON.stringify(k)}`);
}
console.log(`${keys.size} texts, ${bad} problems`);
process.exit(bad ? 1 : 0);
