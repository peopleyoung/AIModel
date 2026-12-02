import { test, expect } from "@playwright/test";
import { TestApiClient } from "./fixtures";

const extractionPath = /\/api\/workspaces\/[^/]+\/ontology\/extractions$/;

test.use({ actionTimeout: 15_000 });

for (const secure of [true, false]) {
  test(`ontology extraction retries the original submission on ${secure ? "a secure context" : "non-loopback HTTP"}`, async ({ page, baseURL }) => {
    const origin = secure ? baseURL : process.env.PLAYWRIGHT_INSECURE_BASE_URL;
    test.skip(!origin, "Set PLAYWRIGHT_INSECURE_BASE_URL to the test web server's non-loopback HTTP URL");
    test.setTimeout(240_000);

    const api = new TestApiClient();
    const suffix = Date.now().toString(36);
    await api.login(`extraction-${suffix}@example.test`, "Ontology extraction acceptance");
    await api.markUserOnboarded();
    const workspace = await api.createWorkspace("Ontology extraction acceptance", `extraction-${suffix}`);
    await page.addInitScript(token => {
      localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());

    try {
      await api.registerOntologyMaterial("Synthetic repair procedure", "Assign an owner when a repair order opens.");
      await page.goto(new URL(`/${workspace.slug}/ontology`, origin).href, { waitUntil: "domcontentloaded" });
      expect(await page.evaluate(() => ({ secure: isSecureContext, randomUUID: typeof crypto.randomUUID }))).toEqual({
        secure, randomUUID: secure ? "function" : "undefined",
      });
      const attempts: string[] = [];
      const receipts: { id: string; input_digest: string }[] = [];
      let denyOnce = secure;
      await page.route(extractionPath, async route => {
        if (route.request().method() !== "POST") {
          await route.continue();
          return;
        }
        if (denyOnce) {
          denyOnce = false;
          await route.fulfill({ status: 403, json: { error: "Forbidden" } });
          return;
        }
        attempts.push(route.request().postDataJSON().client_token);
        const response = await route.fetch();
        expect(response.status()).toBe(201);
        const receipt = await response.json();
        receipts.push({ id: receipt.id, input_digest: receipt.input_digest });
        if (attempts.length === 1) await route.abort("failed");
        else await route.fulfill({ response });
      });

      const start = page.getByRole("button", { name: "Start extraction", exact: true });
      await expect(start).toBeEnabled({ timeout: 60_000 });
      if (secure) {
        await start.click();
        await expect(page.getByRole("alert").filter({ hasText: "You don’t have permission for this extraction operation." })).toBeVisible();
      }
      await start.click();
      await expect.poll(() => attempts.length, { message: "Start extraction sends a POST on this origin" }).toBe(1);
      await expect(page.getByRole("alert").filter({ hasText: "The extraction request could not be completed. Try again." })).toBeVisible();
      await start.click();
      await expect.poll(() => receipts.length).toBe(2);
      expect(attempts[0]).toMatch(/^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$/);
      expect(attempts[1]).toBe(attempts[0]);
      expect(receipts[1]).toEqual(receipts[0]);

      await page.reload({ waitUntil: "domcontentloaded" });
      const runs = page.getByRole("combobox", { name: "Extraction run", exact: true });
      await expect(runs).toHaveValue(receipts[0].id, { timeout: 45_000 });
      await expect(runs.locator("option")).toHaveCount(1);
    } finally {
      await api.deleteWorkspace();
      await api.cleanup();
    }
  });
}
