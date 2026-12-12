// Browser half of scripts/e2e/m2.sh. Run as the unix user under test: the
// UI identifies the browser by the uid owning its loopback connection.
//   node ui.mjs <phase> <url> <shots dir>
// Phases: "create" (start a session, approve, terminal), "resume" (after a
// twinboxd restart: history is intact and a new turn works), "repos" (pick
// repositories, see the changes, commit, open a pull request) and "paused"
// (after the idle timeout: a message resumes it; then delete it).
import { createRequire } from "node:module";
import { readFileSync, writeFileSync } from "node:fs";

// require() honours NODE_PATH and global installs; ESM imports do not.
const { chromium } = createRequire(import.meta.url)("playwright");

const [phase, url, shots] = process.argv.slice(2);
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
    await page.getByRole("heading", { name: "What should the agent work on?" }).waitFor();
    step("signed in as " + (await page.locator("aside").innerText()).split("\n").slice(-2).join(" "));
    await page.getByLabel("Agent").selectOption("claude");
    await page.getByText("is not connected").waitFor();
    if (await page.getByRole("button", { name: "Start session" }).isEnabled()) throw new Error("can start an agent that is not connected");
    step("an agent without credentials cannot be started");
    await page.getByLabel("Agent").selectOption("echo");
    await shot("01-new-session");

    await page.getByLabel("First message").fill("Hello! Please create a file and run a command.");
    await page.getByLabel("First message").press("Enter");
    await page.waitForURL(/\/sessions\//, { timeout: 120000 });
    step("session started in its own sandbox");
    const box = page.getByLabel("Message", { exact: true });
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
    await page.getByLabel("Mode", { exact: true }).selectOption("yolo");
    await box.fill("Second turn in autonomous mode");
    await box.press("Enter");
    await page.waitForFunction(() => document.querySelectorAll("[data-testid=user-message]").length === 2);
    await page.waitForFunction(() => document.querySelectorAll("[data-testid=agent-message]").length >= 2, null, { timeout: 30000 });
    if (await page.getByTestId("permission").count() !== 1) throw new Error("autonomous mode asked for permission");
    step("autonomous turn ran without approval");

    const sessionURL = page.url();
    writeFileSync(`${shots}/session-url`, sessionURL);

    await page.getByRole("link", { name: "Terminal" }).click();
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
    const box = page.getByLabel("Message", { exact: true });
    await box.fill("Third turn after restarting twinboxd");
    await box.press("Enter");
    await page.waitForFunction(() => document.querySelectorAll("[data-testid=agent-message]").length >= 3, null, { timeout: 30000 });
    step("new turn streamed after the restart");
    await shot("07-after-restart");
  } else if (phase === "repos") {
    await page.goto(url);
    await page.getByLabel("Agent").selectOption("echo");
    await page.getByRole("button", { name: "+ Add repositories" }).click();
    const picker = page.getByRole("dialog", { name: "Repositories" });
    await picker.getByText("In this environment").waitFor();
    await picker.getByLabel("acme/app").check({ timeout: 15000 });
    await picker.getByLabel("acme/web").check();
    await picker.getByLabel("~/notes").check();
    await shot("10-repo-picker");
    await page.keyboard.press("Escape");
    if ((await page.getByTestId("picked-repo").count()) !== 3) throw new Error("expected three picked repositories");
    step("picked two GitHub repositories and one of the environment");
    // Known from the first session.
    await page.getByLabel("Model").selectOption("large");
    await page.getByLabel("Mode", { exact: true }).selectOption("yolo");
    await page.getByLabel("First message").fill("Improve the readme");
    await page.getByLabel("First message").press("Enter");
    await page.waitForURL(/\/sessions\//, { timeout: 120000 });
    await page.getByTestId("agent-message").first().waitFor({ timeout: 90000 });
    await page.getByText("/home/dev/app", { exact: true }).waitFor();
    if ((await page.getByLabel("Model").inputValue()) !== "large") throw new Error("the model was not applied");
    await page.getByLabel("Effort").selectOption("high");
    step("cloned; started with the chosen model and mode");

    await page.getByTestId("context").getByText("20%").click();
    await shot("11-context");
    await page.getByRole("button", { name: "Compact now" }).click();
    await page.getByTestId("context").getByText("1%").waitFor({ timeout: 20000 });
    step("context shown and compacted");

    await page.getByRole("link", { name: /^Changes/ }).click();
    const app = page.getByTestId("repo-changes").filter({ hasText: "acme/app" });
    await app.getByTestId("file-diff").filter({ hasText: "echo-1.txt" }).waitFor({ timeout: 30000 });
    await shot("12-changes");
    await app.getByRole("button", { name: "Commit…" }).click();
    await app.getByLabel("Commit message").fill("Add a file");
    await app.getByRole("button", { name: /^Commit 1 file/ }).click();
    await app.getByRole("button", { name: "Create pull request…" }).click({ timeout: 20000 });
    if ((await app.getByLabel("Pull request title").inputValue()) !== "Add a file") throw new Error("title not proposed");
    await shot("13-pull-request");
    await app.getByRole("button", { name: "Create pull request", exact: true }).click();
    await app.getByTestId("pull-request").getByText("#41 open").waitFor({ timeout: 30000 });
    await app.getByText("checks passed").waitFor();
    await shot("14-pull-request-open");
    step("committed, pushed and opened a pull request");

    await page.getByRole("button", { name: "Delete" }).click();
    await page.getByText("No uncommitted or unpushed git work found.").waitFor({ timeout: 20000 });
    await page.getByRole("button", { name: "Delete session" }).click();
    await page.getByRole("heading", { name: "What should the agent work on?" }).waitFor({ timeout: 60000 });
    if ((await page.getByTestId("picked-repo").count()) !== 3) throw new Error("repositories not remembered");
    step("nothing left to lose: deleted");
  } else if (phase === "paused") {
    // The sandbox was paused for inactivity: a message brings it all back.
    const sessionURL = readFileSync(`${shots}/session-url`, "utf8");
    await page.goto(sessionURL);
    await page.getByText("paused").first().waitFor({ timeout: 20000 });
    await shot("08-paused");
    const box = page.getByLabel("Message", { exact: true });
    // The mode chosen before the pause is still set; change it while paused.
    if ((await page.getByLabel("Mode", { exact: true }).inputValue()) !== "yolo") throw new Error("the mode was lost");
    await page.getByLabel("Mode", { exact: true }).selectOption("ask");
    await page.waitForFunction(() => !document.querySelector("[aria-label=Mode]").disabled);
    await box.fill("Are you still there?");
    await box.press("Enter");
    await page.getByTestId("permission").getByRole("button", { name: "Allow", exact: true }).click({ timeout: 60000 });
    await page.waitForFunction(() => document.querySelectorAll("[data-testid=agent-message]").length >= 4, null, { timeout: 30000 });
    step("a message resumed the paused session");
    await page.getByRole("link", { name: "Terminal" }).click();
    await page.getByText("● connected").waitFor({ timeout: 30000 });
    await page.getByTestId("terminal").click();
    await page.keyboard.type("cd && git init -q wip && echo x > wip/f && ls && echo TB-$((6*7))\n");
    await page.waitForFunction(() => document.querySelector("[data-testid=terminal]")?.innerText.includes("TB-42"), null, { timeout: 20000 });
    if (!(await page.getByTestId("terminal").innerText()).includes("echo-1.txt")) throw new Error("files were lost by the pause");
    step("files survived the pause");

    await page.getByRole("button", { name: "Delete" }).click();
    await page.getByTestId("unsaved-work").getByText("1 uncommitted file").waitFor({ timeout: 20000 });
    await shot("09-unsaved-work");
    await page.getByRole("button", { name: "Delete anyway" }).click();
    await page.getByRole("heading", { name: "What should the agent work on?" }).waitFor({ timeout: 60000 });
    await page.getByText("No sessions yet.").waitFor({ timeout: 10000 });
    step("deleting warned about uncommitted work, then removed the session");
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
