import { test, expect } from "@playwright/test";
import { TestApiClient } from "./fixtures";
import artifacts from "./fixtures/ontology-candidate.json" with { type: "json" };

test("existing managed data passes explicit G2 review and remains frozen after reload", async ({ page }, testInfo) => {
  test.setTimeout(180_000);
  page.setDefaultTimeout(20_000);
  const api = new TestApiClient();
  const suffix = Date.now().toString(36);
  const login = await api.login(`g2-${suffix}@example.test`, "G2 acceptance");
  await api.markUserOnboarded();
  const workspace = await api.createWorkspace("G2 acceptance", `g2-${suffix}`);
  const errors: string[] = [];
  page.on("pageerror", error => errors.push(error.message));
  try {
    expect((await api.getAssetStorageCapabilities()).enabled).toBe(true);
    const ontology = await api.prepareTrainingProcessOntology(login.user.id, artifacts);
    const fixture = await api.prepareReviewedTrainingDataset(login.user.id, ontology.squadId, "Reviewed data acceptance");
    await page.addInitScript(token => { localStorage.setItem("multica_token", token); localStorage.setItem("multica:chat:isOpen", "false"); }, api.getToken());
    await page.goto(`/${workspace.slug}/ontology`);
    await page.getByRole("link", { name: "Training processes", exact: true }).click();
    await page.getByRole("button", { name: /Reviewed data acceptance/ }).click();
    const panel = page.getByRole("region", { name: "G2 dataset review and freeze", exact: true });
    await panel.getByRole("button", { name: "Select data and record delivery", exact: true }).click();
    const training = panel.getByRole("group", { name: "Training dataset", exact: true });
    await expect(training.locator(`option[value="${fixture.assetId}"]`)).toHaveCount(1);
    await training.getByRole("combobox", {name:"Asset",exact:true}).selectOption(fixture.assetId);
    await training.getByRole("combobox", {name:"Exact version",exact:true}).selectOption(fixture.versionId);
    await panel.getByLabel("Human review revision", { exact: true }).fill("manual-export-1");
    await panel.getByLabel("Manual delivery evidence", { exact: true }).fill("Retrieved latest human corrections; verified against the immutable managed manifest.");
    await panel.getByRole("checkbox", { name: /I have obtained the latest human-reviewed export/ }).check();
    await panel.getByLabel("Revision reason", { exact: true }).fill("Select existing reviewed data");
    await panel.getByRole("button", { name: "Save data revision", exact: true }).click();
    await expect(panel.getByRole("heading", { level: 4 })).toContainText("Ready for G2 review");
    await panel.getByRole("button", { name: "Request G2 review", exact: true }).click();
    const approve = panel.getByRole("button", { name: "Approve and freeze data", exact: true });
    await expect(approve).toBeDisabled();
    await panel.getByLabel("G2 decision reason", { exact: true }).fill("Checked labels, splits, bytes, negative sample and latest manual review");
    await panel.getByRole("checkbox", { name: /I confirm the exact input versions/ }).check();
    await approve.click();
    await expect(panel.getByRole("heading", { level: 4 })).toContainText("Frozen by G2");
    await panel.locator("summary").filter({ hasText: "Training dataset" }).first().click();
    await expect(panel.getByText("Not authorized", { exact: true }).first()).toBeVisible();
    await expect(panel.getByText(/test.bin · test · Confirmed negative/).first()).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("g2-frozen.png"), fullPage: true });
    await page.reload();
    await page.getByRole("button", { name: /Reviewed data acceptance/ }).click();
    await expect(panel.getByRole("heading", { level: 4 })).toContainText("Frozen by G2");
    await page.setViewportSize({ width: 390, height: 844 });
    await panel.scrollIntoViewIfNeeded();
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await page.screenshot({ path: testInfo.outputPath("g2-frozen-narrow.png"), fullPage: true });
    expect(errors).toEqual([]);
  } catch (error) {
    await page.screenshot({ path: testInfo.outputPath("failure.png"), fullPage: true });
    await testInfo.attach("page-at-failure", { body: await page.locator("body").innerText(), contentType: "text/plain" });
    throw error;
  } finally { await api.deleteWorkspace(); await api.cleanup(); }
});
