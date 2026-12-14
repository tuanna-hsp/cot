// A message resumes a paused session; deleting warns about unsaved work.
import { sessionMenu } from "../lib.mjs";

export default async function ({ page, url, shot, step, readState }) {
  // The sandbox was paused for inactivity: a message brings it all back.
  const sessionURL = readState("session-url");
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
  await page.locator("[data-testid=terminal][data-state=open]").waitFor({ timeout: 30000 });
  await page.getByTestId("terminal").click();
  await page.keyboard.type("cd && git init -q wip && echo x > wip/f && ls && echo TB-$((6*7))\n");
  await page.waitForFunction(() => document.querySelector("[data-testid=terminal]")?.innerText.includes("TB-42"), null, { timeout: 20000 });
  if (!(await page.getByTestId("terminal").innerText()).includes("echo-1.txt")) throw new Error("files were lost by the pause");
  step("files survived the pause");

  await sessionMenu(page, "Delete…");
  await page.getByTestId("unsaved-work").getByText("1 uncommitted file").waitFor({ timeout: 20000 });
  await shot("09-unsaved-work");
  await page.getByRole("button", { name: "Delete anyway" }).click();
  await page.getByRole("heading", { name: "What should the agent work on?" }).waitFor({ timeout: 60000 });
  await page.getByText("No sessions yet.").waitFor({ timeout: 10000 });
  step("deleting warned about uncommitted work, then removed the session");
}
