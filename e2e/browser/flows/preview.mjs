// The preview panel, with e2e/lib/preview-app.py running in the session.

export default async function ({ page, shot, step, readState }) {
  await page.goto(readState("session-url").trim());
  await page.getByRole("link", { name: "Preview", exact: true }).click();
  await page.getByRole("button", { name: "localhost:3000" }).click();
  const app = page.frameLocator("[data-testid=preview-frame]");
  // The API's cookie comes back under its own name, and so does the page's.
  await app.getByText("api: sid=alice; theme=dark from localhost:8000 | page: theme=dark").waitFor({ timeout: 15000 });
  await shot("30-preview");
  step("the app and its API on another port work, with cookies");

  await app.getByRole("button", { name: "Cart" }).click();
  const address = page.getByLabel("Address");
  await page.waitForFunction(() => document.querySelector("[aria-label=Address]").value === "localhost:3000/cart");
  await page.getByRole("button", { name: "Back", exact: true }).click();
  await page.waitForFunction(() => document.querySelector("[aria-label=Address]").value === "localhost:3000");
  step("the address follows the app, and Back goes back in it");

  await address.fill("https://example.com");
  await address.press("Enter");
  await page.getByText("Other sites do not open here").waitFor();
  await address.fill("localhost:4999");
  await address.press("Enter");
  await app.getByText("Nothing answers on port 4999").waitFor();
  await shot("31-preview-nothing");
  step("other sites and closed ports are explained");
}
