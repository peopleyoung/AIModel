import { test, expect } from "@playwright/test";
import { TestApiClient } from "./fixtures";

test("asset workflow redesign: dual views, collaboration issue creation, and issue linked assets card", async ({ page }) => {
  test.setTimeout(180_000);
  const api = new TestApiClient();
  const suffix = Date.now().toString(36);
  const login = await api.login(`asset-wf-${suffix}@example.test`, "Asset workflow E2E");
  await api.markUserOnboarded();
  const workspace = await api.createWorkspace("Asset workflow E2E", `asset-wf-${suffix}`);

  const errors: string[] = [];
  page.on("pageerror", (error) => errors.push(error.message));

  await page.addInitScript((token) => {
    if (token) localStorage.setItem("multica_token", token);
    localStorage.setItem("multica:chat:isOpen", "false");
  }, api.getToken());

  try {
    // Seed a dataset asset via API
    const created = await api.registerAsset({
      kind: "dataset",
      name: `PCB Workflow Dataset ${suffix}`,
      owner_id: login.user.id,
      version: {
        label: "v1",
        source_summary: "E2E seed",
        metadata: { format: "coco", sample_count: 10 },
      },
    });
    const assetId = created.asset.id;
    const versionId = created.version.id;

    // 1. Visit /assets and verify Table & Flow view toggle
    await page.goto(`/${workspace.slug}/assets`);
    await expect(page.getByText(`PCB Workflow Dataset ${suffix}`)).toBeVisible({ timeout: 30_000 });

    await page.getByRole("button", { name: /^Workflow$/i }).click();
    await expect(page).toHaveURL(/view=flow/);
    await expect(page.getByText(`PCB Workflow Dataset ${suffix}`)).toBeVisible();

    // 2. Navigate to /assets/[id] and create a collaboration issue
    await page.goto(`/${workspace.slug}/assets/${assetId}`);
    await expect(page.getByRole("heading", { name: `PCB Workflow Dataset ${suffix}` })).toBeVisible({ timeout: 30_000 });

    await page.getByRole("button", { name: /Start collaboration issue/i }).click();
    const dialog = page.getByRole("dialog");
    await expect(dialog).toBeVisible();
    await dialog.getByRole("button", { name: /^Create issue$/i }).click();
    await expect(dialog).not.toBeVisible({ timeout: 30_000 });

    // 3. Switch to Linked issues & workflow tab and open the created issue
    await page.getByRole("tab", { name: /Linked issues/i }).click();
    const issueLink = page.locator(`a[href*="/${workspace.slug}/issues/"]`).first();
    await expect(issueLink).toBeVisible({ timeout: 30_000 });
    await issueLink.click();

    // 4. Verify IssueLinkedAssetsCard on /issues/[id] and click back to asset
    await expect(page).toHaveURL(new RegExp(`/${workspace.slug}/issues/`), { timeout: 30_000 });
    const linkedAssetsCard = page.getByTestId("issue-linked-assets-card");
    await expect(linkedAssetsCard).toBeVisible({ timeout: 30_000 });
    await expect(linkedAssetsCard.getByText(`PCB Workflow Dataset ${suffix}`)).toBeVisible();

    await linkedAssetsCard.getByTestId(`issue-linked-asset-input-${assetId}-${versionId}`).click();
    await expect(page).toHaveURL(new RegExp(`/${workspace.slug}/assets/${assetId}`), { timeout: 30_000 });

    expect(errors).toEqual([]);
  } finally {
    await api.deleteWorkspace().catch(() => {});
  }
});
