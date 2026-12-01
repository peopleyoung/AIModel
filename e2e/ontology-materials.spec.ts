import { test, expect } from "@playwright/test";
import { TestApiClient } from "./fixtures";

test.use({ actionTimeout: 15_000 });

test("ontology materials keep historical snapshots after a revision", async ({ page }, testInfo) => {
  test.setTimeout(240_000);
  const api = new TestApiClient();
  const suffix = Date.now().toString(36);
  await api.login(`ontology-${suffix}@example.test`, "Ontology acceptance");
  await api.markUserOnboarded();
  const workspace = await api.createWorkspace("Ontology acceptance", `ontology-${suffix}`);
  const errors: string[] = [];
  page.on("pageerror", error => errors.push(error.message));
  await page.addInitScript(token => {
    localStorage.setItem("multica_token", token);
    localStorage.setItem("multica:chat:isOpen", "false");
  }, api.getToken());
  try {
    await page.goto(`/${workspace.slug}/ontology`);
    const register = page.getByRole("button", { name: "Register material", exact: true });
    await register.click();
    let dialog = page.getByRole("dialog");
    await dialog.getByLabel("Material name", { exact: true }).fill("Repair procedure");
    await dialog.getByLabel("Content summary (optional)", { exact: true }).fill("Owner assignment for repair orders.");
    await dialog.getByLabel("Source description", { exact: true }).fill("Maintainer handbook");
    await dialog.getByLabel("Source version or date", { exact: true }).fill("2026-12");
    await dialog.getByRole("textbox", { name: "Fixed snapshot content", exact: true }).fill("Assign an owner when a repair order opens.");
    await dialog.getByRole("button", { name: "Save snapshot", exact: true }).click();
    await expect(dialog).not.toBeVisible();
    await expect(page.getByText("Assign an owner when a repair order opens.", { exact: true })).toBeVisible();
    await page.getByRole("button", { name: "Add version", exact: true }).click();
    dialog = page.getByRole("dialog");
    await expect(dialog.getByLabel("Material name", { exact: true })).toHaveValue("Repair procedure");
    await expect(dialog.getByLabel("Access scope", { exact: true })).toHaveValue("workspace");
    await dialog.getByRole("textbox", { name: "Fixed snapshot content", exact: true }).fill("Assign an owner and record the opening time.");
    await dialog.getByRole("button", { name: "Save snapshot", exact: true }).click();
    await expect(dialog).not.toBeVisible();
    await expect(page.getByText("Assign an owner and record the opening time.", { exact: true })).toBeVisible();
    await page.getByRole("spinbutton", { name: "Version", exact: true }).fill("1");
    await expect(page.getByText("Assign an owner when a repair order opens.", { exact: true })).toBeVisible();
    await page.reload();
    await page.getByRole("button", { name: /Repair procedure/ }).click();
    await expect(page.getByText("Assign an owner and record the opening time.", { exact: true })).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("ontology-materials-desktop.png"), fullPage: true });
    await page.setViewportSize({ width: 390, height: 844 });
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await page.screenshot({ path: testInfo.outputPath("ontology-materials-narrow.png"), fullPage: true });
    expect(errors).toEqual([]);
  } finally {
    await api.deleteWorkspace();
    await api.cleanup();
  }
});
