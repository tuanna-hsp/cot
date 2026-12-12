// Browser half of scripts/e2e/m2.sh. Run as the unix user under test: the
// UI identifies the browser by the uid owning its loopback connection.
//   node ui.mjs <phase> <url> <shots dir>
// Phases: "create" (new sandbox, session, approve, terminal) and "resume"
// (after a twinboxd restart: history is intact and a new turn works).
import { createRequire } from "node:module";
import { readFileSync, writeFileSync } from "node:fs";

// require() honours NODE_PATH and global installs; ESM imports do not.
const { chromium } = createRequire(import.meta.url)("playwright");

const [phase, url, shots] = process.argv.slice(2);
const SANDBOX = process.env.SANDBOX ?? "demo";
const browser = await chromium.launch();
const page = await browser.newPage({ viewport: { width: 1360, height: 860 }, deviceScaleFactor: 2 });
const errors = [];
page.on("pageerror", (e) => errors.push(String(e)));
page.on("console", (m) => m.type() === "error" && errors.push(m.text()));
const shot = (name) => page.screenshot({ path: `${shots}/${name}.png` });
const step = (s) => console.log(`  ui: ${s}`);
let failed = false;

try {
  if (phase === "create") {
    await page.goto(url);
    await page.getByRole("heading", { name: "Sandboxes" }).waitFor();
    step("signed in as " + (await page.locator("aside").innerText()).split("\n").slice(-2).join(" "));
    await shot("01-sandboxes-empty");

    await page.getByRole("button", { name: "New sandbox" }).first().click();
    await page.getByPlaceholder("feature-login").fill(SANDBOX);
    await shot("02-new-sandbox");
    await page.getByRole("button", { name: "Create sandbox" }).click();
    await page.waitForURL(`**/sandboxes/${SANDBOX}`, { timeout: 120000 });
    await page.getByText("Start working in").waitFor();
    step("sandbox created");

    await page.getByRole("button", { name: "New session" }).first().click();
    await page.getByRole("dialog").locator("select").selectOption("echo");
    await page.getByRole("button", { name: "Start session" }).click();
    await page.waitForURL(/\/sessions\//);
    const box = page.getByLabel("Message");
    await box.fill("Hello! Please create a file and run a command.");
    await box.press("Enter");
    await page.getByTestId("permission").getByRole("button", { name: "Allow", exact: true }).waitFor({ timeout: 60000 });
    step("permission requested");
    await shot("03-permission");
    await page.getByRole("button", { name: "Allow", exact: true }).click();
    await page.getByTestId("agent-message").last().waitFor({ timeout: 30000 });
    await page.getByText("turn").first().waitFor({ state: "detached", timeout: 1000 }).catch(() => {});
    await page.locator("[data-testid=tool-call]", { hasText: "uname" }).waitFor({ timeout: 30000 });
    await page.waitForFunction(() => !document.body.innerText.includes("Working…"), null, { timeout: 30000 });
    step("turn completed with reply, diff and command output");
    await shot("04-thread");

    // Mode switch: the next turn runs without asking.
    await page.getByLabel("Mode").selectOption("yolo");
    await box.fill("Second turn in autonomous mode");
    await box.press("Enter");
    await page.waitForFunction(() => document.querySelectorAll("[data-testid=user-message]").length === 2);
    await page.waitForFunction(() => document.querySelectorAll("[data-testid=agent-message]").length >= 2, null, { timeout: 30000 });
    if (await page.getByTestId("permission").count() !== 1) throw new Error("autonomous mode asked for permission");
    step("autonomous turn ran without approval");

    const sessionURL = page.url();
    writeFileSync(`${shots}/session-url`, sessionURL);

    await page.getByRole("link", { name: /Terminal/ }).click();
    await page.getByText("● connected").waitFor({ timeout: 30000 });
    await page.getByTestId("terminal").click();
    await page.keyboard.type("id && ls ~ && echo TB-$((6*7))\n");
    await page.waitForFunction(() => document.querySelector("[data-testid=terminal]")?.innerText.includes("TB-42"), null, { timeout: 20000 });
    const term = await page.getByTestId("terminal").innerText();
    if (!term.includes("uid=1000(dev)")) throw new Error("terminal not running as dev: " + term);
    if (!term.includes("echo-1.txt")) throw new Error("agent's file not visible in the terminal");
    step("terminal works as dev and sees the agent's file");
    await page.setViewportSize({ width: 1100, height: 700 });
    await page.waitForTimeout(500);
    await page.keyboard.type("stty size\n");
    await page.waitForTimeout(800);
    await shot("05-terminal");

    await page.getByRole("link", { name: "Credentials" }).click();
    await page.getByRole("heading", { name: "Credentials" }).waitFor();
    await shot("06-credentials");
  } else if (phase === "resume") {
    const sessionURL = readFileSync(`${shots}/session-url`, "utf8");
    await page.goto(sessionURL);
    await page.waitForFunction(() => document.querySelectorAll("[data-testid=user-message]").length === 2, null, { timeout: 20000 });
    step("history survived the twinboxd restart");
    const box = page.getByLabel("Message");
    await box.fill("Third turn after restarting twinboxd");
    await box.press("Enter");
    await page.waitForFunction(() => document.querySelectorAll("[data-testid=agent-message]").length >= 3, null, { timeout: 30000 });
    step("new turn streamed after the restart");
    await shot("07-after-restart");
  }
} catch (e) {
  failed = true;
  console.error("  ui: FAILED: " + e.message);
  await shot(`fail-${phase}`).catch(() => {});
}
const relevant = errors.filter((e) => !e.includes("favicon"));
if (relevant.length) {
  console.error("  ui: browser errors:\n    " + relevant.join("\n    "));
}
await browser.close();
process.exit(failed ? 1 : 0);
