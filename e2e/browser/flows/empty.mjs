// A new server leads to the form for its first environment.

export default async function ({ page, url, shot, step }) {
  await page.goto(url);
  await page.getByRole("heading", { name: "Create an environment first" }).waitFor();
  await shot("00-no-environment");
  await page.getByRole("link", { name: "New environment" }).click();
  await page.getByRole("dialog", { name: "New environment" }).getByRole("button", { name: "Cancel" }).click();
  await page.getByText("No environments yet.").waitFor();
  step("a new server leads to the form for the first environment");
}
