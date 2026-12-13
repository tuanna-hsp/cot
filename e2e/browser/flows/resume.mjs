// After a cotd restart the history is intact and a new turn works.

export default async function ({ page, url, shot, step, readState }) {
  const sessionURL = readState("session-url");
  await page.goto(sessionURL);
  await page.waitForFunction(() => document.querySelectorAll("[data-testid=user-message]").length === 4, null, { timeout: 20000 });
  step("history survived the cotd restart");
  const box = page.getByLabel("Message", { exact: true });
  await box.fill("Third turn after restarting cotd");
  await box.press("Enter");
  await page.waitForFunction(() => document.querySelectorAll("[data-testid=agent-message]").length >= 4, null, { timeout: 30000 });
  step("new turn streamed after the restart");
  await shot("07-after-restart");
}
