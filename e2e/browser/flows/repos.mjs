// Pick repositories, review and edit the changes, open a pull request.
import { options, sessionMenu } from "../lib.mjs";

export default async function ({ page, url, shot, step }) {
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
  await options(page).click();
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
  await options(page).click();
  if ((await page.getByRole("radio", { name: "Large" }).getAttribute("aria-checked")) !== "true") throw new Error("the model was not applied");
  await page.getByLabel("Effort").selectOption("high");
  await shot("10-options");
  await page.keyboard.press("Escape");
  step("cloned; started with the chosen model and mode");

  await page.getByTestId("context").getByText("50%").click();
  await shot("11-context");
  await page.getByRole("button", { name: "Compact now" }).click();
  await page.getByTestId("context").getByText("50%").waitFor({ state: "detached", timeout: 20000 }); // the meter stays, emptier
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
  await page.locator("[data-testid=terminal][data-state=open]").waitFor({ timeout: 30000 });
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
  await page.locator("[data-testid=terminal][data-state=open]").waitFor({ timeout: 30000 });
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

  await sessionMenu(page, "Delete…");
  await page.getByText("No uncommitted or unpushed git work found.").waitFor({ timeout: 20000 });
  await page.getByRole("button", { name: "Delete session" }).click();
  await page.getByRole("heading", { name: "What should the agent work on?" }).waitFor({ timeout: 60000 });
  if ((await page.getByTestId("picked-repo").count()) !== 3) throw new Error("repositories not remembered");
  step("nothing left to lose: deleted");
}
