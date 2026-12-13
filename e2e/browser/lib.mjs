// Helpers that several browser flows use.

// The user's name at the bottom of the sidebar opens Settings, a dialog.
export async function openSettings(page) {
  await page.getByTestId("me").click();
  await page.getByRole("heading", { name: "General" }).waitFor();
}

export async function sessionMenu(page, item) {
  await page.getByRole("button", { name: "Session menu" }).click();
  await page.getByRole("button", { name: item }).click();
}

// Sets the theme in Settings and closes it.
export async function setTheme(page, value) {
  await openSettings(page);
  await page.getByLabel("Theme").selectOption(value);
  await page.getByRole("link", { name: "Back" }).click();
  await page.getByRole("heading", { name: "General" }).waitFor({ state: "detached" });
}

export const options = (page) => page.getByRole("button", { name: /^Model and options/ });

// A 5×5 red dot, to attach as an image.
export const png = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAUAAAAFCAYAAACNbyblAAAAHElEQVQI12P4//8/w38GIAXDIBKE0DHxgljNBAAO9TXL0Y4OHwAAAABJRU5ErkJggg==", "base64");
