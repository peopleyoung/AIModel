import { test, expect } from "@playwright/test";
import { TestApiClient } from "./fixtures";

test("starts ontology extraction from a chat attachment and keeps the thread on reload", async ({ page }) => {
  test.setTimeout(120_000);
  const api = new TestApiClient();
  const suffix = Date.now().toString(36);
  const document = "A shift supervisor approves every repair order.";

  await api.login(`ontology-chat-${suffix}@example.test`, "Ontology chat acceptance");
  await api.markUserOnboarded();
  const workspace = await api.createWorkspace("Ontology chat acceptance", `ontology-chat-${suffix}`);
  const apiBase = process.env.NEXT_PUBLIC_API_URL || `http://localhost:${process.env.PORT || "8080"}`;
  const request = (path: string, init?: RequestInit) => fetch(new URL(path, apiBase), {
    ...init,
    headers: {
      Authorization: `Bearer ${api.getToken()}`,
      "X-Workspace-ID": workspace.id,
      "Content-Type": "application/json",
    },
  });
  try {
    const runtime = await api.registerModelTestRuntime();
    const created = await request("/api/agents", {
      method: "POST",
      body: JSON.stringify({
        name: "Ontology chat fixture agent",
        runtime_id: runtime.runtimes[0].id,
        visibility: "workspace",
      }),
    });
    expect(created.status).toBe(201);

    await page.addInitScript(token => {
      localStorage.setItem("multica_token", token);
      localStorage.setItem("multica:chat:isOpen", "false");
    }, api.getToken());
    await page.goto(`/${workspace.slug}/chat`);
    await page.getByRole("button", { name: "Clarify ontology", exact: true }).click();
    await page.getByText("Ontology chat fixture agent", { exact: true }).click();
    const status = page.getByRole("region", { name: "Ontology clarification", exact: true });
    await expect(status).toContainText("Attach UTF-8 documents");
    await expect(page).toHaveURL(/\?session=[a-f0-9-]{36}$/);
    const sessionId = new URL(page.url()).searchParams.get("session");
    expect(sessionId).toBeTruthy();

    const attachmentInput = page.locator('input[type="file"]');
    await attachmentInput.setInputFiles({
      name: "repair-procedure.md",
      mimeType: "text/markdown",
      buffer: Buffer.from(document),
    });
    const editor = page.locator('[contenteditable="true"]').last();
    await expect(editor).toContainText("repair-procedure.md");
    await editor.press("End");
    await editor.press("Enter");
    await page.keyboard.insertText("Extract the repair order rules.");
    const send = page.waitForResponse(response => response.url().endsWith(`/api/chat/sessions/${sessionId}/messages`) && response.request().method() === "POST");
    await page.getByRole("button", { name: "Send", exact: true }).click();
    const response = await send;
    expect(response.status()).toBe(201);
    expect((await response.json()).attachment_ids).toHaveLength(1);

    const sessionResponse = await request(`/api/chat/sessions/${sessionId}`);
    expect(sessionResponse.ok).toBeTruthy();
    const session = await sessionResponse.json();
    expect(session.ontology_extraction_id).toMatch(/^[a-f0-9-]{36}$/);
    const extraction = await request(`/api/workspaces/${workspace.id}/ontology/extractions/${session.ontology_extraction_id}`);
    const { sources } = await extraction.json();
    expect(sources).toHaveLength(1);
    const snapshot = await request(`/api/workspaces/${workspace.id}/ontology/materials/${sources[0].material_id}/revisions/1`);
    expect((await snapshot.json()).content).toBe(document);

    await page.reload();
    await expect(page.getByText("Extract the repair order rules.", { exact: true })).toBeVisible();
    await expect(status).toBeVisible();
    expect(new URL(page.url()).searchParams.get("session")).toBe(sessionId);
  } finally {
    await api.deleteWorkspace();
    await api.cleanup();
  }
});
