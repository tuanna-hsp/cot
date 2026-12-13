// Runs one browser flow of the sessions suite against a running cotd.
//   node e2e/browser/run.mjs <flow> <url> <artifacts dir>
// Run it as the Unix user under test: the UI knows the browser by the uid
// that owns its loopback connection. Flows are in ./flows; state that a later
// flow needs (the session's address) is kept in the artifacts directory.
// A failing flow leaves a screenshot and a Playwright trace there
// (open it with `npx playwright show-trace`).
import { createRequire } from "node:module";
import { existsSync, readFileSync, writeFileSync } from "node:fs";

// require() honours a local install, NODE_PATH and global installs; ESM imports
// only the first.
const { chromium } = createRequire(import.meta.url)("playwright");

const [name, url, artifacts] = process.argv.slice(2);
if (!name || !url || !artifacts) {
  console.error("usage: node e2e/browser/run.mjs <flow> <url> <artifacts dir>");
  process.exit(2);
}
const file = new URL(`./flows/${name}.mjs`, import.meta.url);
if (!existsSync(file)) {
  console.error(`no flow "${name}" in e2e/browser/flows`);
  process.exit(2);
}
const flow = (await import(file)).default;

const browser = await chromium.launch();
const context = await browser.newContext({ viewport: { width: 1360, height: 860 }, deviceScaleFactor: 2 });
await context.tracing.start({ screenshots: true, snapshots: true });
const page = await context.newPage();
const errors = [];
page.on("pageerror", (e) => errors.push(String(e)));
page.on("console", (m) => m.type() === "error" && errors.push(m.text()));

const ctx = {
  page,
  url,
  errors,
  shot: (shot) => page.screenshot({ path: `${artifacts}/${shot}.png` }),
  step: (s) => console.log(`  ui: ${s}`),
  readState: (key) => readFileSync(`${artifacts}/${key}`, "utf8"),
  writeState: (key, value) => writeFileSync(`${artifacts}/${key}`, value),
};

let failed = false;
try {
  await flow(ctx);
} catch (e) {
  failed = true;
  console.error(`  ui: ${name} FAILED: ${e.message}`);
  await ctx.shot(`fail-${name}`).catch(() => {});
}
await context.tracing.stop(failed ? { path: `${artifacts}/trace-${name}.zip` } : {});
const relevant = errors.filter((e) => !e.includes("favicon"));
if (relevant.length) console.error("  ui: browser errors:\n    " + relevant.join("\n    "));
await browser.close();
process.exit(failed ? 1 : 0);
