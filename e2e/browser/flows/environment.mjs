// A new server starts sessions in its default environment, which a member
// can read but not change.

export default async function ({ page, url, shot, step }) {
  await page.goto(url);
  await page.getByRole("heading", { name: "What should the agent work on?" }).waitFor();
  step("a new server is ready for sessions");
  await page.goto(url + "/settings/environments");
  await page.getByRole("link", { name: /^default\b/ }).click();
  await page.getByRole("heading", { name: "default", exact: true }).waitFor();
  await page.getByText("Its maintainers and admins can change it.").waitFor();
  if (!(await page.getByLabel("Setup script", { exact: true }).evaluate((t) => t.readOnly))) throw new Error("a member can edit the default environment");
  if (await page.getByRole("button", { name: "Save" }).count()) throw new Error("a member is offered to save");
  await shot("00-default-environment");
  step("a member reads the default environment's settings");
}
