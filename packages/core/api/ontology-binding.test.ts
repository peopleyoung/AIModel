// @vitest-environment node
import { afterEach, expect, it, vi } from "vitest";
import { ApiClient } from "./client";

const ws = "00000000-0000-4000-8000-000000000001";
const id = "00000000-0000-4000-8000-000000000002";
function response(body: unknown) {
  const fetch = vi.fn().mockResolvedValue(new Response(JSON.stringify(body), { status: 200 }));
  vi.stubGlobal("fetch", fetch);
  return fetch;
}
afterEach(() => vi.unstubAllGlobals());

it("does not enable management for missing permissions or accept malformed bindings", async () => {
  const client = new ApiClient("https://api.example.test");
  response({ items: [] });
  expect(await client.listOntologyRoleBindings(ws)).toEqual({ items: [], canManage: false });
  response({ items: [{ id, usable: true }], can_manage: true });
  expect(await client.listOntologyRoleBindings(ws)).toBeNull();
});

it("sends contextual role selection and revision identity without granting tool execution", async () => {
  const fetch = response({});
  await new ApiClient("https://api.example.test").saveOntologyRoleBinding(ws, {
    squadId: id, agentId: id, extractionId: id, version: 1, contentDigest: "a".repeat(64),
    role: "Training", elementIds: ["m1-object-model.yaml#/aggregates/0"], modules: [], state: "active", expectedRevision: 0, clientToken: ws,
  });
  expect(JSON.parse(String(fetch.mock.calls[0]?.[1]?.body))).toEqual({
    squad_id: id, agent_id: id, extraction_id: id, version: 1, content_digest: "a".repeat(64),
    role: "Training", element_ids: ["m1-object-model.yaml#/aggregates/0"], modules: [], state: "active", expected_revision: 0, client_token: ws,
  });
});

function binding() {
  const consumer = {
    contract: "multica-ontology-role/v1", workspace_id: ws, squad_id: id, agent_id: id,
    extraction_id: id, version: 1, content_digest: "a".repeat(64), contract_digest: "b".repeat(64),
    role: "Training", modules: [], connector_versions: [], execution_enabled: false,
    elements: [{ id: "model", file: "m1-object-model.yaml", section: "aggregates", name: "Model", digest: "c".repeat(64), data: { name: "Model" }, relations: [], capability: "definition" }],
  };
  return { id, workspace_id: ws, squad_id: id, agent_id: id, revision: 1, state: "active", consumer,
    input: { squad_id: id, agent_id: id, extraction_id: id, version: 1, content_digest: "a".repeat(64), role: "Training", element_ids: ["model"], modules: [], state: "active", expected_revision: 0, client_token: ws },
    consumer_digest: "d".repeat(64), created_by: ws, created_at: "2026-12-02T00:00:00Z", usable: true,
  };
}

it("preserves the compatible fixed consumer without returning unknown server fields", async () => {
  response({ items: [{ ...binding(), source_bytes: "private" }], can_manage: true });
  const result = await new ApiClient("https://api.example.test").listOntologyRoleBindings(ws);
  expect(result?.items[0]).toMatchObject({ usable: true, consumer: { contract: "multica-ontology-role/v1", executionEnabled: false, role: "Training" } });
  expect(result?.items[0]).not.toHaveProperty("source_bytes");
});

it.each(["state", "contract", "capability", "execution", "missing-usable"])("makes %s unavailable conservatively", async mode => {
  const value = binding();
  if (mode === "state") { value.state = "future-state"; value.input.state = "future-state"; }
  if (mode === "contract") value.consumer.contract = "future-contract";
  if (mode === "capability") value.consumer.elements[0]!.capability = "future-capability";
  if (mode === "execution") value.consumer.execution_enabled = true;
  response({ items: [mode === "missing-usable" ? { ...value, usable: undefined } : value] });
  const result = await new ApiClient("https://api.example.test").listOntologyRoleBindings(ws);
  expect(result?.canManage).toBe(false);
  expect(result?.items[0]?.usable).toBe(false);
});

it.each(["workspace", "agent", "version", "role", "revision", "reference"])("rejects a mismatched %s in the role package", async mode => {
  const value = binding();
  if (mode === "workspace") value.workspace_id = id;
  if (mode === "agent") value.consumer.agent_id = ws;
  if (mode === "version") value.consumer.version = 2;
  if (mode === "role") value.consumer.role = "Other role";
  if (mode === "revision") value.revision = 2;
  if (mode === "reference") value.input.element_ids = ["not-in-published-consumer"];
  response({ items: [value] });
  expect(await new ApiClient("https://api.example.test").listOntologyRoleBindings(ws)).toBeNull();
});

it("preserves exact behavior mappings in binding configuration", async () => {
  const fetch = response({});
  await new ApiClient("https://api.example.test").saveOntologyRoleBinding(ws, {
    squadId: id, agentId: id, extractionId: id, version: 1, contentDigest: "a".repeat(64), role: "Discovery", elementIds: ["query"], modules: [], state: "active", expectedRevision: 0, clientToken: ws,
    behaviorMappings: [{ behaviorId: "query", connectorVersion: "multica.assets.search/v1" }],
  });
  expect(JSON.parse(String(fetch.mock.calls[0]?.[1]?.body)).behavior_mappings).toEqual([{ behavior_id: "query", connector_version: "multica.assets.search/v1" }]);
});

it.each(["future-contract", "future-connector", "missing-map", "write-connector", "missing-contract"])("fails closed on %s execution metadata", async mode => {
  const value = binding();
  const execution = {
    contract: "multica-ontology-execution/v1", mappings: [],
    behaviors: [{ behavior_id: "query", connector_version: "multica.assets.search/v1", executable: true, blocked_reason: "" }],
    connectors: [{ version: "multica.assets.search/v1", interface: "AssetService.List", input_conversion: "filters", output_conversion: "catalog", prerequisites: ["active_claim"], idempotency: "exact operation", result_lookup: "current claim operation", read_only: true, atomic_write: false }],
  };
  if (mode === "future-contract") execution.contract = "future-contract";
  if (mode === "future-connector") execution.connectors[0]!.version = "future/v9";
  if (mode === "write-connector") execution.connectors[0]!.read_only = false;
  response({ items: [{ ...value, execution: mode === "missing-contract" ? undefined : execution }] });
  const result = await new ApiClient("https://api.example.test").listOntologyRoleBindings(ws);
  expect(result?.items[0]?.execution?.behaviors.some(b => b.executable) ?? false).toBe(false);
});
