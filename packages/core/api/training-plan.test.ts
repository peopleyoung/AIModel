// @vitest-environment node
import { afterEach, expect, it, vi } from "vitest";
import { ApiClient } from "./client";

const workspace = "00000000-0000-4000-8000-000000000001";
const process = "00000000-0000-4000-8000-000000000002";

afterEach(() => vi.unstubAllGlobals());

it("keeps unknown G3 state and unavailable runner policy read-only", async () => {
  const base = {
    workspace_id: workspace, process_id: process, state: "future_state", authorization_state: "authorized",
    blocked_reason: "runner_unavailable", dataset: null, current: null, revisions: [], reviews: [], runners: [],
    can_edit: true, can_request: true,
  };
  const fetch = vi.fn().mockResolvedValueOnce(new Response(JSON.stringify(base)))
    .mockResolvedValueOnce(new Response(JSON.stringify({ ...base, workspace_id: process })));
  vi.stubGlobal("fetch", fetch);
  const client = new ApiClient("https://example.test");
  await expect(client.trainingPlan(workspace, process)).resolves.toMatchObject({ state: "unknown", canEdit: false, canRequest: false });
  await expect(client.trainingPlan(workspace, process)).rejects.toThrow("Invalid training plan");
});
