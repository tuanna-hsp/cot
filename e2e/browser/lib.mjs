// Helpers that several browser flows use.

export const userMenu = (page) => page.getByTestId("me").click();

export async function sessionMenu(page, item) {
  await page.getByRole("button", { name: "Session menu" }).click();
  await page.getByRole("button", { name: item }).click();
}

export async function setTheme(page, value) {
  await userMenu(page);
  await page.getByLabel("Theme").selectOption(value);
  await page.keyboard.press("Escape");
}

export const options = (page) => page.getByRole("button", { name: /^Model and options/ });

// A 5×5 red dot, to attach as an image.
export const png = Buffer.from("iVBORw0KGgoAAAANSUhEUgAAAAUAAAAFCAYAAACNbyblAAAAHElEQVQI12P4//8/w38GIAXDIBKE0DHxgljNBAAO9TXL0Y4OHwAAAABJRU5ErkJggg==", "base64");
