// @vitest-environment node

import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "./client";
import { OntologySourceMaterialSchema } from "./ontology-schemas";

const material = {
  id: "00000000-0000-4000-8000-000000000001",
  workspace_id: "00000000-0000-4000-8000-000000000002",
  latest_revision: 1,
  name: "Repair procedure",
  material_type: "procedure",
  original_source: "Maintainer handbook",
  source_version: "2026-12",
  code_nature: "not_code",
  access_scope: "workspace",
  sha256: "a".repeat(64),
  created_by: "00000000-0000-4000-8000-000000000003",
  created_at: "2026-12-01T00:00:00Z",
};
const revision = {
  material_id: material.id,
  revision: 1,
  name: material.name,
  material_type: material.material_type,
  original_source: material.original_source,
  source_version: material.source_version,
  code_nature: material.code_nature,
  access_scope: material.access_scope,
  content: "When a repair order opens, assign an owner.",
  sha256: material.sha256,
  created_by: material.created_by,
  created_at: material.created_at,
};

function response(body: unknown) {
  const fetch = vi.fn().mockResolvedValue(new Response(JSON.stringify(body), { status: 200 }));
  vi.stubGlobal("fetch", fetch);
  return fetch;
}

afterEach(() => vi.unstubAllGlobals());

describe("ontology source material API contract", () => {
  it("keeps workspace and revision identity across reads", async () => {
    const fetch = response({ items: [material], next_cursor: "next" });
    const client = new ApiClient("https://api.example.test");
    const page = await client.listOntologySourceMaterials(material.workspace_id, "before", 10);

    expect(page.items[0]).toMatchObject({ id: material.id, workspaceId: material.workspace_id, latestRevision: 1 });
    expect(String(fetch.mock.calls[0]?.[0])).toContain("/ontology/materials?limit=10&cursor=before");

    response({ material });
    expect(await client.getOntologySourceMaterial(material.workspace_id, material.id)).toMatchObject({ id: material.id });
    response(revision);
    expect(await client.getOntologySourceMaterialRevision(material.workspace_id, material.id, 1)).toMatchObject({ content: revision.content });
  });

  it("falls back conservatively for malformed lists and preserves unknown states", async () => {
    response({ invalid: true });
    const client = new ApiClient("https://api.example.test");
    expect(await client.listOntologySourceMaterials(material.workspace_id)).toEqual({ items: [], nextCursor: "" });

    const parsed = OntologySourceMaterialSchema.parse({ ...material, material_type: "future_material", access_scope: "future_scope" });
    expect(parsed.materialType).toBe("future_material");
    expect(parsed.accessScope).toBe("future_scope");
  });

  it("writes a complete snapshot using the server field names", async () => {
    const fetch = response({ material, revision });
    const client = new ApiClient("https://api.example.test");
    await client.createOntologySourceMaterial(material.workspace_id, {
      name: material.name,
      materialType: "procedure",
      originalSource: material.original_source,
      sourceVersion: material.source_version,
      codeNature: "not_code",
      accessScope: "workspace",
      content: revision.content,
    });
    const init = JSON.parse(String(fetch.mock.calls[0]?.[1]?.body));
    expect(init).toEqual({
      name: material.name,
      material_type: "procedure",
      original_source: material.original_source,
      source_version: material.source_version,
      code_nature: "not_code",
      access_scope: "workspace",
      content: revision.content,
    });
  });

  it("does not expose a snapshot with unknown access or a different identity", async () => {
    const client = new ApiClient("https://api.example.test");
    for (const body of [
      { ...revision, access_scope: "future_scope" },
      { ...revision, access_scope: undefined },
      { ...revision, material_id: material.workspace_id },
      { ...revision, revision: 2 },
      { ...revision, content: undefined },
    ]) {
      response(body);
      expect(await client.getOntologySourceMaterialRevision(material.workspace_id, material.id, 1)).toBeNull();
    }
  });

  it("preserves source and concurrency fields when appending a snapshot", async () => {
    const fetch = response({ material: { ...material, latest_revision: 2 }, revision: { ...revision, revision: 2 } });
    const client = new ApiClient("https://api.example.test");
    const result = await client.addOntologySourceMaterialRevision(material.workspace_id, material.id, {
      name: material.name, materialType: "procedure", originalSource: material.original_source,
      sourceVersion: material.source_version, codeNature: "not_code", accessScope: "workspace",
      content: revision.content, contentSummary: "Assignment rules", projectResourceId: material.created_by, expectedRevision: 1,
    });
    expect(result?.revision.revision).toBe(2);
    expect(fetch.mock.calls[0]?.[1]?.method).toBe("PUT");
    expect(JSON.parse(String(fetch.mock.calls[0]?.[1]?.body))).toMatchObject({
      content_summary: "Assignment rules", project_resource_id: material.created_by,
      expected_revision: 1, content: revision.content,
    });
  });

  it("rejects malformed detail and write responses", async () => {
    const client = new ApiClient("https://api.example.test");
    const input = {
      name: material.name, materialType: "procedure" as const, originalSource: material.original_source,
      sourceVersion: material.source_version, codeNature: "not_code" as const, accessScope: "workspace" as const,
      content: revision.content, expectedRevision: 1,
    };
    response({ material: { ...material, id: "invalid" } });
    expect(await client.getOntologySourceMaterial(material.workspace_id, material.id)).toBeNull();
    response({ material, revision: { ...revision, content: undefined } });
    expect(await client.createOntologySourceMaterial(material.workspace_id, input)).toBeNull();
    response({ material, revision: { ...revision, sha256: "invalid" } });
    expect(await client.addOntologySourceMaterialRevision(material.workspace_id, material.id, input)).toBeNull();
  });
});

describe("ontology extraction API contract", () => {
  it("parses durable embedding metadata and falls back for malformed receipts", async () => {
    const extraction = {
      id: material.created_by, workspace_id: material.workspace_id, build_id: material.created_by,
      input_digest: "b".repeat(64), sources: [{ material_id: material.id, revision: 1, sha256: material.sha256 }],
      state: "running", created_at: material.created_at,
    };
    const embedding = { id: material.id, model: "semantic", revision: "r1", gateway_id: "c".repeat(64), input_digest: "d".repeat(64), state: "future_state" };
    const client = new ApiClient("https://api.example.test");
    response({ items: [{ ...extraction, embedding }] });
    expect(await client.listOntologyExtractions(material.workspace_id)).toMatchObject([{
      embedding: { id: material.id, model: "semantic", revision: "r1", state: "future_state", inputDigest: "d".repeat(64) },
    }]);
    response({ items: [{ ...extraction, embedding: { ...embedding, id: "invalid" } }] });
    expect(await client.listOntologyExtractions(material.workspace_id)).toEqual([]);
    response({ items: [extraction] });
    expect(await client.listOntologyExtractions(material.workspace_id)).toMatchObject([{ embedding: null }]);
  });

  it("distinguishes human construction reviews and disables unknown card kinds", async () => {
    const base = {
      id: material.created_by, workspace_id: material.workspace_id, build_id: material.created_by,
      input_digest: "b".repeat(64), sources: [{ material_id: material.id, revision: 1, sha256: material.sha256 }],
      state: "waiting_for_answer", created_at: material.created_at,
    };
    const card = { id: "review:C1:fixed", revision: 1, input_digest: base.input_digest, prompt: "Confirm C1.", expect: {} };
    const client = new ApiClient("https://api.example.test");
    for (const [kind, expected] of [["human_review", "human_review"], ["future_review", "unknown"], [undefined, "semantic"]]) {
      response({ items: [{ ...base, cards: [{ ...card, kind }] }] });
      const result = await client.listOntologyExtractions(material.workspace_id);
      expect(result[0]?.cards[0]?.kind).toBe(expected);
    }
  });

  it("keeps recoverable runs when optional engine arrays are null", async () => {
    response({ items: [{
      id: material.created_by, workspace_id: material.workspace_id, build_id: material.created_by,
      input_digest: "b".repeat(64), sources: [{ material_id: material.id, revision: 1, sha256: material.sha256 }],
      state: "blocked", created_at: material.created_at, error_code: "managed_component_not_configured",
      cards: [], stages: [], artifacts: null, gaps: null, decisions: [],
    }] });
    const client = new ApiClient("https://api.example.test");
    expect(await client.listOntologyExtractions(material.workspace_id)).toMatchObject([{
      id: material.created_by, state: "blocked", artifacts: [], gaps: [],
    }]);
  });

  it("falls back when a server returns an unknown extraction shape", async () => {
    response({ items: [{ state: "future" }] });
    const client = new ApiClient("https://api.example.test");
    expect(await client.listOntologyExtractions(material.workspace_id)).toEqual([]);
  });

  it("uses one durable identity for commands", async () => {
    const extraction = {
      id: "00000000-0000-4000-8000-000000000004", workspace_id: material.workspace_id, task_id: "", build_id: "00000000-0000-4000-8000-000000000004",
      input_digest: "b".repeat(64), sources: [{ material_id: material.id, revision: 1, sha256: material.sha256 }], state: "waiting_for_answer", created_at: material.created_at,
      engine_version: "0.9.8.4", metamodel: "nuwa-six-model-v1", stages: [], cards: [], artifacts: [], gaps: [], decisions: [],
    };
    const fetch = response(extraction);
    const client = new ApiClient("https://api.example.test");
    const got = await client.commandOntologyExtraction(material.workspace_id, extraction.id, "resume");
    expect(got?.id).toBe(extraction.id);
    expect(String(fetch.mock.calls[0]?.[0])).toContain(`/ontology/extractions/${extraction.id}/resume`);
  });
});
