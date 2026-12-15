// Secrets, the environment's page and a failing startup script.

export default async function ({ page, url, shot, step, errors, writeState }) {
  await page.goto(url + "/settings/secrets");
  await page.getByText("E2E_TEAM").waitFor();
  if (await page.getByRole("button", { name: "Replace E2E_TEAM" }).count()) throw new Error("a member can replace a shared secret");
  await page.getByRole("button", { name: "Add a secret: Yours" }).click();
  const add = page.getByRole("dialog", { name: "Add a secret" });
  await add.getByLabel("Name").fill("PATH");
  await add.getByRole("textbox", { name: /^Value/ }).fill("mine-hunter2");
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

  await page.goto(url + "/settings/environments/default");
  const startup = page.getByRole("region", { name: "Startup" });
  await startup.getByLabel("Startup script", { exact: true }).fill('echo "$COT_FIRST_START ${E2E_TEAM%-*} ${E2E_MINE%-*}" >>~/startup.txt\necho "key is $E2E_MINE"\nexit 7');
  await shot("22-startup-script");
  await startup.getByRole("button", { name: "Save" }).click();
  await page.getByText("Startup script saved").waitFor();
  if (await startup.getByRole("button", { name: "Save" }).isEnabled()) throw new Error("the saved script still counts as changed");
  step("a maintainer changes the startup script");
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
  const session = page.url();
  await page.getByTestId("where").getByRole("link", { name: "default" }).click();
  await page.getByRole("heading", { name: "default", exact: true }).waitFor();
  if (!(await page.getByLabel("Startup script", { exact: true }).inputValue()).includes("exit 7")) throw new Error("the environment link opens another page");
  await page.goto(session);
  step("the session header links to its environment");
  writeState("session-url", session);
}
