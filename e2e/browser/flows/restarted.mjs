// The startup script runs again after a pause.

export default async function ({ page, url, step, readState }) {
  await page.goto(readState("session-url"));
  await page.getByRole("link", { name: "Terminal" }).waitFor();
  const before = await page.getByTestId("agent-message").count();
  await page.getByLabel("Mode", { exact: true }).selectOption("yolo");
  await page.getByLabel("Message", { exact: true }).fill("Again");
  await page.getByLabel("Message", { exact: true }).press("Enter");
  await page.waitForFunction((n) => document.querySelectorAll("[data-testid=agent-message]").length > n, before, { timeout: 90000 });
  await page.getByRole("link", { name: "Terminal" }).click();
  await page.locator("[data-testid=terminal][data-state=open]").waitFor({ timeout: 30000 });
  await page.getByTestId("terminal").click();
  await page.keyboard.type("clear; tr '\\n' ',' <~/startup.txt; echo TB-$((6*9))\n");
  await page.waitForFunction(() => document.querySelector("[data-testid=terminal]")?.innerText.includes("TB-54"), null, { timeout: 20000 });
  const ran = await page.getByTestId("terminal").innerText();
  if (!ran.includes("1 team mine,0 team mine,")) throw new Error("wrong runs: " + ran);
  step("the script ran once per start, with both secrets");
}
