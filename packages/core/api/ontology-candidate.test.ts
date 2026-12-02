// @vitest-environment node

import { afterEach, expect, it, vi } from "vitest";
import { ApiClient } from "./client";
import { ontologyCandidateFiles } from "./ontology-candidate-schemas";

const ws = "00000000-0000-4000-8000-000000000001";
const id = "00000000-0000-4000-8000-000000000002";
const candidate = {
  workspace_id: ws, extraction_id: id, build_id: id, input_digest: "a".repeat(64),
  engine_version: "0.9.8.4", metamodel: "nuwa-six-model-v1", revision: 2, parent_revision: 1, latest_revision: 2,
  created_by: ws, created_at: "2026-12-02T00:00:00Z", reason: "Reviewed the fixed source.", digest: "b".repeat(64),
  sources: [{ material_id: ws, revision: 1, sha256: "c".repeat(64) }], decisions: [],
  artifacts: [{ name: "m1-object-model.yaml", sha256: "d".repeat(64), content: "model_type: object" }],
  reviews: [], issues: [], elements: [], findings: [], validation_state: "valid", eligible_for_g0: true,
  g0_approved: false, published: false, execution_enabled: false, enforced_constraints: ["source_access"],
};
function response(body: unknown) {
  const fetch = vi.fn().mockResolvedValue(new Response(JSON.stringify(body), { status: 200 }));
  vi.stubGlobal("fetch", fetch);
  return fetch;
}
afterEach(() => vi.unstubAllGlobals());

it("keeps candidate identity and unknown validation states conservative", async () => {
  const client = new ApiClient("https://api.example.test");
  response({ candidate: { ...candidate, validation_state: "future_state" } });
  expect(await client.getOntologyCandidate(ws, id)).toMatchObject({ candidate: { extractionId: id, validationState: "unknown", eligibleForG0: false } });
  response({ candidate: null });
  expect(await client.getOntologyCandidate(ws, id)).toEqual({ candidate: null });
  response({ candidate: { ...candidate, workspace_id: id } });
  expect(await client.getOntologyCandidate(ws, id)).toBeNull();
  response({ candidate: { eligible_for_g0: true } });
  expect(await client.getOntologyCandidate(ws, id)).toBeNull();
});

it.each([
  { name: "validation errors", patch: { findings: [{ code: "unknown", file: "", path: "", element_id: "", reference: "" }] } },
  { name: "superseded revision", patch: { latest_revision: 3 } },
  { name: "approval claim", patch: { g0_approved: true } },
  { name: "execution claim", patch: { execution_enabled: true } },
  { name: "unknown issue state", patch: { issues: [{ id: "issue", kind: "conflict", state: "future", description: "Conflict", resolution: "" }] } },
])("keeps $name ineligible even if the server flag is true", async ({ patch }) => {
  response({ candidate: { ...candidate, artifacts: ontologyCandidateFiles.map(name => ({ name, content: "", sha256: "d".repeat(64) })), ...patch } });
  expect((await new ApiClient("https://api.example.test").getOntologyCandidate(ws, id))?.candidate?.eligibleForG0).toBe(false);
});

it("maps revisions to the API contract without sending reviewer identity or approval fields", async () => {
  const client = new ApiClient("https://api.example.test");
  const fetch = response(candidate);
  await client.reviseOntologyCandidate(ws, id, { expectedRevision: 1, clientToken: ws, reason: "Correct the rule.", artifacts: [{ name: "m1-object-model.yaml", content: "model_type: object" }],
    reviews: [{ elementId: "rule-id", elementDigest: "e".repeat(64), reviewed: true, evidence: ["fixed-source"], decisionIds: ["card@1"], reason: "Verified" }], issues: [{ id: "conflict", elementId: "rule-id", kind: "conflict", state: "resolved", description: "Ambiguous owner", resolution: "Confirmed by the owner" }] });
  expect(String(fetch.mock.calls[0]?.[0])).toContain(`/ontology/extractions/${id}/candidate/revisions`);
  const request = fetch.mock.calls[0]?.[1];
  expect(JSON.parse(String(request?.body))).toEqual({ expected_revision: 1, client_token: ws, reason: "Correct the rule.", artifacts: [{ name: "m1-object-model.yaml", content: "model_type: object" }],
    reviews: [{ element_id: "rule-id", element_digest: "e".repeat(64), reviewed: true, evidence: ["fixed-source"], decision_ids: ["card@1"], reason: "Verified" }], issues: [{ id: "conflict", element_id: "rule-id", kind: "conflict", state: "resolved", description: "Ambiguous owner", resolution: "Confirmed by the owner" }] });
  const historyFetch = response({ items: [{ revision: 1, created_by: ws, created_at: candidate.created_at, reason: "Initial import", digest: candidate.digest }], next_before: 0 });
  expect(await client.listOntologyCandidateRevisions(ws, id, 2)).toMatchObject({ nextBefore: 0, items: [{ revision: 1, createdBy: ws }] });
  expect(String(historyFetch.mock.calls[0]?.[0])).toContain("limit=25&before=2");
});
