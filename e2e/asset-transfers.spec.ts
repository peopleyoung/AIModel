import { test, expect } from "@playwright/test";
import { createHash } from "node:crypto";
import { readFile } from "node:fs/promises";
import { TestApiClient } from "./fixtures";

test("private asset multipart upload survives reload and downloads verified bytes", async ({ page }, testInfo) => {
  test.setTimeout(240_000);
  const api = new TestApiClient();
  const suffix = Date.now().toString(36);
  const login = await api.login(`asset-transfers-${suffix}@example.test`, "Asset transfer acceptance");
  await api.markUserOnboarded();
  const workspace = await api.createWorkspace("Asset transfer acceptance", `asset-files-${suffix}`);
  const errors: string[] = [];
  page.on("pageerror", error => errors.push(error.message));
  await page.addInitScript(token => {
    localStorage.setItem("multica_token", token);
    localStorage.setItem("multica:chat:isOpen", "false");
  }, api.getToken());
  try {
    test.skip(!(await api.getAssetStorageCapabilities()).enabled, "Requires explicitly configured private asset storage");
    const record = await api.registerAsset({ kind: "dataset", name: "Synthetic managed dataset", owner_id: login.user.id,
      version: { label: "v1", source_summary: "Synthetic acceptance bytes", metadata: { format: "binary" } } });
    const buffer = Buffer.alloc(9 * 1024 * 1024, 0x61);
    buffer[buffer.length - 1] = 0x62;
    const expected = createHash("sha256").update(buffer).digest("hex");
    const file = { name: "synthetic.bin", mimeType: "application/octet-stream", buffer };
    const parts: number[] = [];
    page.on("request", request => {
      const match = /\/asset-uploads\/[^/]+\/parts\/(\d+)$/.exec(new URL(request.url()).pathname);
      if (request.method() === "PUT" && match) parts.push(Number(match[1]));
    });
    await page.route("**/asset-uploads/*/parts/2", route => route.abort("internetdisconnected"));
    await page.goto(`/${workspace.slug}/assets/${record.asset.id}?version=${record.version.id}`);
    await page.getByRole("button", { name: "Upload file", exact: true }).click();
    let dialog = page.getByRole("dialog");
    await dialog.getByLabel("Local file", { exact: true }).setInputFiles(file);
    await dialog.getByRole("button", { name: "Start upload", exact: true }).click();
    await expect(dialog.getByRole("alert")).toBeVisible({ timeout: 60_000 });
    expect(parts).toEqual([1, 2]);
    await page.reload();
    await page.unroute("**/asset-uploads/*/parts/2");
    await page.getByRole("button", { name: "Upload file", exact: true }).click();
    dialog = page.getByRole("dialog");
    await dialog.getByRole("button", { name: "Select to resume", exact: true }).click();
    await expect(dialog.getByRole("button", { name: "Resume", exact: true })).toBeDisabled();
    await page.setViewportSize({ width: 390, height: 844 });
    await page.screenshot({ path: testInfo.outputPath("asset-resume-narrow.png"), fullPage: true });
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await dialog.getByLabel("Local file", { exact: true }).setInputFiles(file);
    await dialog.getByRole("button", { name: "Resume", exact: true }).click();
    await expect(dialog.getByText("Upload verified", { exact: true })).toBeVisible({ timeout: 90_000 });
    expect(parts).toEqual([1, 2, 2]);
    await dialog.getByRole("button", { name: "Close", exact: true }).last().click();
    await expect(page.getByText("Files managed", { exact: true })).toBeVisible();
    await expect(page.getByText("Content verification: Verified", { exact: true })).toBeVisible();
    await expect(page.getByText("Human review: Unknown", { exact: true })).toBeVisible();
    await expect(page.getByText("Publication: Draft", { exact: true })).toBeVisible();
    await expect(page.getByText(expected, { exact: true })).toBeVisible();
    await page.screenshot({ path: testInfo.outputPath("asset-managed-narrow.png"), fullPage: true });
    await page.setViewportSize({ width: 1280, height: 720 });
    const [download] = await Promise.all([
      page.waitForEvent("download"), page.getByRole("button", { name: "Download", exact: true }).click(),
    ]);
    expect(download.suggestedFilename()).toBe("synthetic.bin");
    const downloadedPath = await download.path();
    expect(downloadedPath).toBeTruthy();
    expect(createHash("sha256").update(await readFile(downloadedPath!)).digest("hex")).toBe(expected);
    await page.screenshot({ path: testInfo.outputPath("asset-managed.png"), fullPage: true });
    // Authorization is independent of publication, review and executor deployment.
    // This acceptance test never submits or starts a training job.
    await page.getByRole("button", { name: "Publish", exact: true }).click();
    await page.getByRole("alertdialog").getByRole("button", { name: "Publish", exact: true }).click();
    await page.getByRole("button", { name: "Authorize training", exact: true }).click();
    let approval = page.getByRole("dialog");
    await expect(approval).toContainText("annotation review stays unchanged");
    await approval.getByLabel("Authorization rationale (10–2000 characters)", { exact: true }).fill("Synthetic acceptance input approved for test use");
    await approval.getByRole("button", { name: "Authorize training", exact: true }).click();
    await expect(page.getByText("This manifest is authorized for training.", { exact: true })).toBeVisible();
    await expect(page.getByText("Human review: Unknown", { exact: true })).toBeVisible();
    if (!(await api.getAssetTrainingCapabilities()).enabled) await expect(page.getByRole("button", { name: "Start training", exact: true })).not.toBeVisible();
    await page.setViewportSize({ width: 390, height: 844 });
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
    await page.screenshot({ path: testInfo.outputPath("asset-training-approval-narrow.png"), fullPage: true });
    await page.getByRole("button", { name: "Revoke training authorization", exact: true }).click();
    approval = page.getByRole("dialog");
    await approval.getByRole("button", { name: "Revoke training authorization", exact: true }).click();
    await expect(page.getByText("This manifest has no training authorization.", { exact: true })).toBeVisible();
    expect(errors).toEqual([]);
  } finally {
    await api.deleteWorkspace();
    await api.cleanup();
  }
});

test("attachment import requires a dry run and keeps the original attachment", async ({ page }, testInfo) => {
  test.setTimeout(180_000);
  const api = new TestApiClient();const suffix = Date.now().toString(36);
  const login = await api.login(`asset-import-${suffix}@example.test`, "Asset import acceptance");
  await api.markUserOnboarded();const workspace = await api.createWorkspace("Asset import acceptance", `asset-import-${suffix}`);
  await page.addInitScript(token => { localStorage.setItem("multica_token", token);localStorage.setItem("multica:chat:isOpen", "false"); }, api.getToken());
  try {
    test.skip(!(await api.getAssetStorageCapabilities()).enabled, "Requires explicitly configured private asset storage");
    const issue = await api.createIssue("Synthetic source attachment");
    const bytes = Buffer.from('{"synthetic":true,"samples":4}');
    const attachment = await api.uploadIssueFile(issue.id, new Blob([bytes], { type: "application/json" }), "source.json");
    const record = await api.registerAsset({ kind: "dataset", name: "Attachment-backed dataset", owner_id: login.user.id, version: { label: "v1", source_summary: "Synthetic issue attachment" } });
    await page.goto(`/${workspace.slug}/assets/${record.asset.id}?version=${record.version.id}`);
    await page.getByRole("button", { name: "Import attachment", exact: true }).click();
    const dialog = page.getByRole("dialog");
    await dialog.getByLabel("Attachment ID", { exact: true }).fill(attachment.id);
    await dialog.getByLabel("Relative path", { exact: true }).fill("annotations.json");
    await dialog.getByRole("button", { name: "Preview import", exact: true }).click();
    await expect(dialog.getByText("Import preview", { exact: true })).toBeVisible();
    await expect(dialog).toContainText("No files have been copied");
    await page.screenshot({ path: testInfo.outputPath("asset-attachment-preview.png"), fullPage: true });
    await dialog.getByRole("button", { name: "Confirm and import", exact: true }).click();
    await expect(dialog.getByRole("status")).toHaveText("Upload verified", { timeout: 60_000 });
    await dialog.getByRole("button", { name: "Close", exact: true }).last().click();
    await expect(page.getByText("Files managed", { exact: true })).toBeVisible();
    await expect(page.getByText("Human review: Unknown", { exact: true })).toBeVisible();
    const [download] = await Promise.all([page.waitForEvent("download"),page.getByRole("button", { name: "Download", exact: true }).click()]);
    const downloadedPath = await download.path();expect(await readFile(downloadedPath!)).toEqual(bytes);
    // The independent asset copy survives without replacing or deleting the source.
    const original = await api.getIssueAttachment(attachment.id);
    expect(original.id).toBe(attachment.id);
  } finally { await api.deleteWorkspace();await api.cleanup(); }
});
