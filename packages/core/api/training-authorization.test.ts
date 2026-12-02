// @vitest-environment node
import { afterEach, expect, it, vi } from "vitest";
import { ApiClient } from "./client";

const workspace = "00000000-0000-4000-8000-000000000001";
const process = "00000000-0000-4000-8000-000000000002";
const digest = "a".repeat(64);
const scope = {
  process_id: process, use: "managed_training", dataset_digest: digest, ontology_digest: digest,
  inputs: [{ role: "dataset", asset_id: workspace, version_id: workspace, manifest_digest: digest,
    files: [{ relative_path: "sample.png", sha256: digest, size_bytes: 5 }] }],
};
const payload = {
  workspace_id: workspace, process_id: process, scope_digest: digest, scope,
  approval: null, history: [], can_authorize: true, can_revoke: false, g2_state: "ready", state: "awaiting_authorization",
};

afterEach(() => vi.unstubAllGlobals());

it("checks authorization identity and exact scope while permitting an independent G2 state", async () => {
  const mock = vi.fn();
  const reply = (value: unknown) => mock.mockResolvedValueOnce(new Response(JSON.stringify(value)));
  vi.stubGlobal("fetch", mock);
  const client = new ApiClient("https://example.test");
  reply(payload);
  await expect(client.trainingInputAuthorization(workspace, process)).resolves.toMatchObject({ canAuthorize: true, g2State: "ready" });
  reply({ ...payload, scope: { ...scope, use: "future-use" } });
  await expect(client.trainingInputAuthorization(workspace, process)).resolves.toMatchObject({ canAuthorize: false });
  reply({ ...payload, scope: { ...scope, process_id: workspace } });
  await expect(client.trainingInputAuthorization(workspace, process)).rejects.toThrow("Invalid training authorization response");
  reply({ ...payload, state: "future_state" });
  await expect(client.trainingInputAuthorization(workspace, process)).resolves.toMatchObject({ canAuthorize: false, state: "unknown" });
});
