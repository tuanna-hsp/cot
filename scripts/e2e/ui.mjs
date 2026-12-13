// Browser half of scripts/e2e/m2.sh. Run as the unix user under test: the
// UI identifies the browser by the uid owning its loopback connection.
//   node ui.mjs <phase> <url> <shots dir>
// Phases: "create" (start a session, approve, terminal), "resume" (after a
// cotd restart: history is intact and a new turn works), "repos" (pick
// repositories, see the changes, commit, open a pull request) "startup" (secrets and
// the startup script), "restarted" (it runs again after a pause) and "paused"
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
const userMenu = () => page.getByTestId("me").click();
const sessionMenu = async (item) => {
  await page.getByRole("button", { name: "Session menu" }).click();
  await page.getByRole("button", { name: item }).click();
};
const setTheme = async (v) => { await userMenu(); await page.getByLabel("Theme").selectOption(v); await page.keyboard.press("Escape"); };
const options = () => page.getByRole("button", { name: /^Model and options/ });
// A red dot.
const png = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAUAAAAFCAYAAACNbyblAAAAHElEQVQI12P4//8/w38GIAXDIBKE0DHxgljNBAAO9TXL0Y4OHwAAAABJRU5ErkJggg==", "base64");

try {
  if (phase === "empty") {
    await page.goto(url);
    await page.getByRole("heading", { name: "Create an environment first" }).waitFor();
    await shot("00-no-environment");
    await page.getByRole("link", { name: "New environment" }).click();
    await page.getByRole("dialog", { name: "New environment" }).getByRole("button", { name: "Cancel" }).click();
    await page.getByText("No environments yet.").waitFor();
    step("a new server leads to the form for the first environment");
  } else if (phase === "create") {
    await page.goto(url);
    await page.getByRole("heading", { name: "What should the agent work on?" }).waitFor();
    step("signed in as " + (await page.getByTestId("me").innerText()).split("\n").join(" "));
    const codex = page.getByLabel("Agent").locator("option[value=codex]");
    if (!(await codex.isDisabled()) || !(await codex.innerText()).includes("not in this environment")) throw new Error("an agent that is not installed is offered");
    step("an agent that is not installed is not offered");
    await page.getByLabel("Agent").selectOption("claude");
    await page.getByText("is not connected").waitFor();
    if (await page.getByRole("button", { name: "Start session" }).isEnabled()) throw new Error("can start an agent that is not connected");
    step("an agent without credentials cannot be started");
    await page.getByLabel("Agent").selectOption("echo");
    await shot("01-new-session");
    const theme = () => page.evaluate(() => document.documentElement.dataset.theme);
    await setTheme("dark");
    if ((await theme()) !== "dark") throw new Error("the dark theme was not applied");
    await page.reload();
    await page.getByLabel("First message").waitFor();
    if ((await theme()) !== "dark") throw new Error("the theme was not remembered");
    await shot("02-dark");
    await setTheme("system");
    await page.getByLabel("Agent").selectOption("echo");
    step("theme switched and remembered");

    await page.getByLabel("First message").fill("Hello! Please create a file and run a command.");
    await page.getByLabel("First message").press("Enter");
    await page.waitForURL(/\/sessions\//, { timeout: 120000 });
    step("session started in its own sandbox");
    const box = page.getByLabel("Message", { exact: true });
    await page.getByTestId("permission").getByRole("button", { name: "Allow", exact: true }).waitFor({ timeout: 60000 });
    step("permission requested");
    await page.getByTestId("session-list").getByTestId("step").filter({ hasText: "Write echo-1.txt" }).waitFor({ timeout: 15000 });
    await shot("03-permission");
    await page.emulateMedia({ colorScheme: "dark" });
    const allow = page.getByRole("button", { name: "Allow", exact: true });
    // Read in the frame of the switch: no color may lag behind.
    const bg = await allow.evaluate((e) => new Promise((ok) => {
      const look = () => (document.documentElement.dataset.theme === "dark" ? ok(getComputedStyle(e).backgroundColor) : requestAnimationFrame(look));
      look();
    }));
    if (bg !== "rgb(236, 236, 234)") throw new Error("the theme did not switch at once: " + bg);
    await shot("03-permission-dark");
    await page.emulateMedia({ colorScheme: "light" });
    // While the agent is busy, messages wait in a queue.
    const queue = page.getByTestId("queue");
    for (const m of ["Not this one", "Queued with a picture"]) {
      await box.fill(m);
      if (m.includes("picture")) {
        await page.getByTestId("image-input").setInputFiles({ name: "dot.png", mimeType: "image/png", buffer: png });
        await page.getByAltText("Image 1").waitFor();
      }
      await box.press("Enter");
      await queue.getByText(m).waitFor();
    }
    await shot("03-queue");
    await queue.locator("li", { hasText: "Not this one" }).getByRole("button", { name: "Remove" }).click();
    await queue.getByText("Not this one").waitFor({ state: "detached" });
    await queue.getByRole("button", { name: "Edit" }).click();
    await page.waitForFunction(() => document.querySelector("[aria-label=Message]").value === "Queued with a picture");
    await page.getByAltText("Image 1").waitFor();
    await box.fill("");
    await page.getByRole("button", { name: "Remove image 1" }).click();
    await queue.waitFor({ state: "detached" });
    step("messages were queued, edited and removed");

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
    if (await page.getByTestId("permission").count() !== 0) throw new Error("autonomous mode asked for permission");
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
    // The shell outlives the page, and a dialog takes the keyboard from it.
    await page.keyboard.type("KEPT=yes; sleep 1000 &\n");
    await page.getByRole("link", { name: "Terminal" }).click(); // closes it
    await page.getByTestId("terminal").waitFor({ state: "detached" });
    await page.getByRole("link", { name: "Terminal" }).click();
    await page.waitForFunction(() => document.querySelector("[data-testid=terminal]")?.innerText.includes("KEPT=yes"), null, { timeout: 20000 });
    await page.getByTestId("terminal").click();
    await page.keyboard.type("echo kept-$KEPT $(jobs | wc -l) $PWD\n");
    await page.waitForFunction(() => document.querySelector("[data-testid=terminal]")?.innerText.includes("kept-yes 1 /home/dev"), null, { timeout: 20000 });
    if (/sbx-/.test(await page.getByTestId("terminal").innerText())) throw new Error("the prompt shows the sandbox");
    await sessionMenu("Delete…");
    await page.getByRole("dialog").waitFor();
    if (!(await page.evaluate(() => !!document.activeElement.closest("dialog")))) throw new Error("the dialog did not take the focus");
    await page.keyboard.press("Escape");
    await page.getByRole("dialog").waitFor({ state: "detached" });
    step("the shell kept running while the terminal was closed; a dialog takes the keyboard");

    // It finishes while another page is open.
    await page.getByRole("link", { name: "Terminal" }).click(); // closes it
    await page.getByLabel("Mode", { exact: true }).selectOption("ask");
    await box.fill("Look at this");
    await page.getByTestId("image-input").setInputFiles({ name: "dot.png", mimeType: "image/png", buffer: png });
    await page.getByAltText("Image 1").waitFor();
    await box.press("Enter");
    await allow.waitFor({ timeout: 30000 });
    if (!(await page.getByAltText("Attached image 1").evaluate((i) => i.complete && i.naturalWidth === 5))) throw new Error("the image is not shown");
    await shot("05-image");
    await page.keyboard.press("Escape");
    await page.getByText("Stopped", { exact: true }).waitFor({ timeout: 20000 });
    step("an image was sent, and Escape stopped the agent");
    await page.getByLabel("Mode", { exact: true }).selectOption("yolo");
    await box.fill("Say something with the image gone");
    await box.press("Enter");
    await page.getByRole("link", { name: "New session" }).click();
    await page.getByLabel("Finished", { exact: true }).waitFor({ timeout: 20000 });
    if ((await page.title()) !== "(1) Cot") throw new Error("title: " + (await page.title()));
    await page.getByTestId("session-list").getByRole("link").first().click();
    await page.waitForFunction(() => /^[^(].* – Cot$/.test(document.title), null, { timeout: 20000 });
    await sessionMenu("Rename…");
    await page.getByLabel("Name", { exact: true }).fill("My first session");
    await page.getByRole("button", { name: "Rename", exact: true }).click();
    await page.getByRole("heading", { name: "My first session" }).waitFor();
    step("a finished session is marked until it is opened; renamed it");

    await userMenu();
    await shot("06-user-menu");
    await page.getByRole("link", { name: "Credentials" }).click();
    await page.getByRole("heading", { name: "Credentials" }).waitFor();
    await shot("06-credentials");
  } else if (phase === "resume") {
    const sessionURL = readFileSync(`${shots}/session-url`, "utf8");
    await page.goto(sessionURL);
    await page.waitForFunction(() => document.querySelectorAll("[data-testid=user-message]").length === 4, null, { timeout: 20000 });
    step("history survived the cotd restart");
    const box = page.getByLabel("Message", { exact: true });
    await box.fill("Third turn after restarting cotd");
    await box.press("Enter");
    await page.waitForFunction(() => document.querySelectorAll("[data-testid=agent-message]").length >= 4, null, { timeout: 30000 });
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
    await options().click();
    await page.getByRole("radio", { name: "Large" }).click();
    await page.keyboard.press("Escape");
    await page.getByLabel("Mode", { exact: true }).selectOption("yolo");
    await page.getByLabel("First message").fill("Improve the readme");
    await page.getByLabel("First message").press("Enter");
    await page.waitForURL(/\/sessions\//, { timeout: 120000 });
    await page.getByTestId("agent-message").first().waitFor({ timeout: 90000 });
    await page.getByTestId("session-list").getByTestId("place").getByText("+2").waitFor({ timeout: 20000 });
    const tip = await page.getByTestId("session-list").getByRole("link").first().getAttribute("title");
    if (!tip.includes("acme/app\nacme/web\nnotes")) throw new Error("the repositories are not listed: " + tip);
    await options().click();
    if ((await page.getByRole("radio", { name: "Large" }).getAttribute("aria-checked")) !== "true") throw new Error("the model was not applied");
    await page.getByLabel("Effort").selectOption("high");
    await shot("10-options");
    await page.keyboard.press("Escape");
    step("cloned; started with the chosen model and mode");

    await page.getByTestId("context").getByText("50%").click();
    await shot("11-context");
    await page.getByRole("button", { name: "Compact now" }).click();
    await page.getByTestId("context").waitFor({ state: "detached", timeout: 20000 });
    step("context shown and compacted");

    await page.getByRole("link", { name: /^Changes/ }).click();
    const app = page.getByTestId("repo-changes").filter({ hasText: "acme/app" });
    await app.getByTestId("file-diff").filter({ hasText: "echo-1.txt" }).waitFor({ timeout: 30000 });
    await shot("12-changes");
    const line = app.getByTestId("file-diff").filter({ hasText: "echo-1.txt" });
    await line.getByRole("button", { name: "Comment on line 1" }).click({ force: true });
    await line.getByRole("textbox", { name: "Comment on line 1" }).fill("Say it in capitals");
    await line.getByRole("button", { name: "Add comment" }).click();
    await page.getByTestId("review").getByText("1 comment").waitFor();
    await shot("12-comment");
    await page.getByRole("button", { name: "Send to the agent" }).click();
    await page.getByTestId("user-message").filter({ hasText: "/home/dev/app/echo-1.txt:1" }).filter({ hasText: "Say it in capitals" }).waitFor();
    // The agent's second file shows up by itself.
    await app.getByTestId("file-diff").nth(1).waitFor({ timeout: 30000 });
    step("commented on the diff and sent it to the agent");

    const side = page.getByRole("separator", { name: "Resize side panel" });
    const at = await side.boundingBox();
    await page.mouse.move(at.x + 3, at.y + 200);
    await page.mouse.down();
    await page.mouse.move(at.x - 117, at.y + 200, { steps: 5 });
    await page.mouse.up();
    if (Math.abs((await side.boundingBox()).x - (at.x - 120)) > 4) throw new Error("the side panel was not resized");
    step("side panel resized");

    await line.getByRole("link", { name: "Edit echo-1.txt" }).click();
    const editor = page.getByRole("textbox", { name: "Contents of /home/dev/app/echo-1.txt" });
    const save = page.getByTestId("files").getByRole("button", { name: "Save" });
    await editor.click({ timeout: 20000 });
    await page.keyboard.press("Control+End");
    await page.keyboard.type("\nedited by hand");
    await page.getByTestId("files").getByText("Unsaved", { exact: true }).waitFor();
    await shot("12-editor");
    await page.keyboard.press("Control+s");
    await page.getByTestId("files").getByText("Unsaved", { exact: true }).waitFor({ state: "detached", timeout: 20000 });
    // Meanwhile something else writes the file. Both versions are kept.
    await editor.click();
    await page.keyboard.press("Control+End");
    await page.keyboard.type("\nmine");
    await page.getByRole("link", { name: "Terminal" }).click();
    await page.getByText("● connected").waitFor({ timeout: 30000 });
    await page.getByTestId("terminal").click();
    await page.keyboard.type("cat ~/app/echo-1.txt; echo theirs > ~/app/echo-1.txt; echo TB-$((6*7))\n");
    await page.waitForFunction(() => document.querySelector("[data-testid=terminal]")?.innerText.includes("TB-42"), null, { timeout: 20000 });
    if (!(await page.getByTestId("terminal").innerText()).includes("edited by hand")) throw new Error("the edit was not saved");
    await page.getByRole("link", { name: "Files" }).click();
    await page.getByLabel("Find a file").fill("echo-1");
    await page.getByTestId("file-list").getByRole("button", { name: /app\/echo-1\.txt/ }).filter({ hasText: "unsaved" }).click({ timeout: 20000 });
    const conflict = page.getByTestId("file-conflict");
    await conflict.waitFor({ timeout: 20000 });
    if (!(await editor.innerText()).includes("mine") || (await save.isEnabled())) throw new Error("the conflict lost the edit or can be overwritten by accident");
    await shot("12-conflict");
    await conflict.getByRole("button", { name: "Overwrite with mine" }).click();
    await conflict.waitFor({ state: "detached", timeout: 20000 });
    await page.getByRole("link", { name: /^Changes/ }).click();
    await app.getByTestId("file-diff").filter({ hasText: "mine" }).filter({ hasText: "edited by hand" }).waitFor({ timeout: 30000 });
    step("edited a file; a change underneath was noticed");
    if (await app.getByRole("button", { name: /commit|pull request/i }).count()) throw new Error("the diff still offers to commit");
    const git = page.getByTestId("git-actions");
    await git.getByRole("button", { name: "More Git actions" }).click();
    await git.getByRole("button", { name: "Commit & push", exact: true }).waitFor();
    await shot("13-git-menu");
    await page.keyboard.press("Escape");
    await git.getByRole("button", { name: "Commit & create PR", exact: true }).click();
    const asked = page.getByTestId("user-message").filter({ hasText: "/home/dev/app: commit all changes, push and open a pull request into main" });
    await asked.waitFor({ timeout: 20000 });
    if (/\/home\/dev\/(web|notes)/.test(await asked.innerText())) throw new Error("asked for repositories without changes");
    await app.getByTestId("file-diff").nth(2).waitFor({ timeout: 30000 }); // the test agent only writes another file
    await git.waitFor({ timeout: 30000 });
    await shot("13-asked-the-agent");
    // So do what a real agent does, in the terminal.
    await page.getByRole("link", { name: "Terminal" }).click();
    await page.getByText("● connected").waitFor({ timeout: 30000 });
    await page.getByTestId("terminal").click();
    await page.keyboard.type("clear; cd ~/app && git add -A && git commit -qm 'Add a file' && git push -q -u origin HEAD; git branch --show-current; echo TB-$((6*8))\n");
    await page.waitForFunction(() => document.querySelector("[data-testid=terminal]")?.innerText.includes("TB-48"), null, { timeout: 30000 });
    const head = (await page.getByTestId("terminal").innerText()).match(/cot\/improve-the-readme-\w+/)[0];
    const made = await fetch(process.env.COT_GITHUB_API + "/repos/acme/app/pulls", { method: "POST", headers: { Authorization: "Bearer github_pat_e2e" }, body: JSON.stringify({ title: "Add a file", head, base: "main", draft: false }) });
    if (!made.ok) throw new Error("fake GitHub: " + made.status);
    await page.getByRole("link", { name: /^Changes/ }).click();
    await page.getByRole("button", { name: "Refresh changes" }).click();
    await git.getByTestId("pull-request").getByText("#41 open").waitFor({ timeout: 30000 });
    await git.getByText("checks passed").waitFor();
    if (await git.getByRole("button").count()) throw new Error("there is nothing left to commit or push");
    await shot("14-pull-request-open");
    step("asked the agent for a pull request; it is shown once it is open");

    await sessionMenu("Delete…");
    await page.getByText("No uncommitted or unpushed git work found.").waitFor({ timeout: 20000 });
    await page.getByRole("button", { name: "Delete session" }).click();
    await page.getByRole("heading", { name: "What should the agent work on?" }).waitFor({ timeout: 60000 });
    if ((await page.getByTestId("picked-repo").count()) !== 3) throw new Error("repositories not remembered");
    step("nothing left to lose: deleted");
  } else if (phase === "startup") {
    await page.goto(url + "/secrets");
    await page.getByText("E2E_TEAM").waitFor();
    if (await page.getByRole("button", { name: "Replace E2E_TEAM" }).count()) throw new Error("a member can replace a shared secret");
    await page.getByRole("button", { name: "Add a secret: Yours" }).click();
    const add = page.getByRole("dialog", { name: "Add a secret" });
    await add.getByLabel("Name").fill("PATH");
    await add.getByLabel("Value").fill("mine-hunter2");
    await add.getByRole("button", { name: "Save" }).click();
    await add.getByText("choose another name").waitFor();
    await shot("20-secret-error");
    errors.length = 0; // the browser logs the refused request
    await add.getByLabel("Name").fill("E2E_MINE");
    await add.getByRole("button", { name: "Save" }).click();
    await add.waitFor({ state: "detached" });
    await page.getByText("E2E_MINE", { exact: true }).waitFor();
    if ((await page.content()).includes("hunter2")) throw new Error("the value is shown");
    await shot("21-secrets");
    step("added a secret");

    await page.goto(url + "/environments");
    await page.getByRole("button", { name: "Snapshot", exact: true }).first().click();
    const snap = page.getByRole("dialog", { name: /^Snapshot/ });
    await snap.getByRole("button", { name: "Take snapshot" }).click();
    await snap.getByText("/root/.netrc", { exact: true }).waitFor({ timeout: 60000 });
    await shot("22-snapshot-refused");
    await snap.getByRole("button", { name: "Cancel" }).click();
    await page.reload();
    await page.getByRole("button", { name: "Release lock" }).click();
    await page.getByRole("button", { name: "Release lock" }).waitFor({ state: "detached" });
    step("a refused snapshot names the file");
    await page.getByRole("button", { name: "Startup script" }).first().click();
    const edit = page.getByRole("dialog", { name: /^Startup script of/ });
    await edit.getByLabel("Script").fill('echo "$COT_FIRST_START ${E2E_TEAM%-*} ${E2E_MINE%-*}" >>~/startup.txt\necho "key is $E2E_MINE"\nexit 7');
    await shot("22-startup-script");
    await edit.getByRole("button", { name: "Save" }).click();
    await edit.waitFor({ state: "detached" });
    await page.goto(url);
    await page.getByLabel("Agent").selectOption("echo");
    await page.getByLabel("First message").fill("Start with a script");
    await page.getByLabel("First message").press("Enter");
    await page.waitForURL(/\/sessions\//, { timeout: 120000 });
    await page.getByTestId("permission").waitFor({ timeout: 60000 });
    const warning = page.getByText("The startup script failed with exit code 7");
    await warning.waitFor();
    const text = await warning.innerText();
    if (text.includes("hunter2") || !text.includes("key is •••")) throw new Error("the output is missing or shows the secret: " + text);
    await shot("23-startup-failed");
    step("a failing script is reported without secrets, and the agent works");
    await page.getByRole("button", { name: "Allow", exact: true }).click();
    await page.waitForFunction(() => !document.body.innerText.includes("Working…"), null, { timeout: 30000 });
    writeFileSync(`${shots}/session-url`, page.url());
  } else if (phase === "restarted") {
    await page.goto(readFileSync(`${shots}/session-url`, "utf8"));
    await page.getByRole("link", { name: "Terminal" }).waitFor();
    const before = await page.getByTestId("agent-message").count();
    await page.getByLabel("Mode", { exact: true }).selectOption("yolo");
    await page.getByLabel("Message", { exact: true }).fill("Again");
    await page.getByLabel("Message", { exact: true }).press("Enter");
    await page.waitForFunction((n) => document.querySelectorAll("[data-testid=agent-message]").length > n, before, { timeout: 90000 });
    await page.getByRole("link", { name: "Terminal" }).click();
    await page.getByText("● connected").waitFor({ timeout: 30000 });
    await page.getByTestId("terminal").click();
    await page.keyboard.type("clear; tr '\\n' ',' <~/startup.txt; echo TB-$((6*9))\n");
    await page.waitForFunction(() => document.querySelector("[data-testid=terminal]")?.innerText.includes("TB-54"), null, { timeout: 20000 });
    const ran = await page.getByTestId("terminal").innerText();
    if (!ran.includes("1 team mine,0 team mine,")) throw new Error("wrong runs: " + ran);
    step("the script ran once per start, with both secrets");
  } else if (phase === "paused") {
    // The sandbox was paused for inactivity: a message brings it all back.
    const sessionURL = readFileSync(`${shots}/session-url`, "utf8");
    await page.goto(sessionURL);
    await page.getByPlaceholder("Send a message to continue…").waitFor({ timeout: 20000 });
    await shot("08-paused");
    const box = page.getByLabel("Message", { exact: true });
    // The mode chosen before the pause is still set; change it while paused.
    if ((await page.getByLabel("Mode", { exact: true }).inputValue()) !== "yolo") throw new Error("the mode was lost");
    await page.getByLabel("Mode", { exact: true }).selectOption("ask");
    await page.waitForFunction(() => !document.querySelector("[aria-label=Mode]").disabled);
    await box.fill("Are you still there?");
    await box.press("Enter");
    await page.getByTestId("permission").getByRole("button", { name: "Allow", exact: true }).click({ timeout: 60000 });
    await page.waitForFunction(() => document.querySelectorAll("[data-testid=agent-message]").length >= 5, null, { timeout: 30000 });
    step("a message resumed the paused session");
    await page.getByRole("link", { name: "Terminal" }).click();
    await page.getByText("● connected").waitFor({ timeout: 30000 });
    await page.getByTestId("terminal").click();
    await page.keyboard.type("cd && git init -q wip && echo x > wip/f && ls && echo TB-$((6*7))\n");
    await page.waitForFunction(() => document.querySelector("[data-testid=terminal]")?.innerText.includes("TB-42"), null, { timeout: 20000 });
    if (!(await page.getByTestId("terminal").innerText()).includes("echo-1.txt")) throw new Error("files were lost by the pause");
    step("files survived the pause");

    await sessionMenu("Delete…");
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
