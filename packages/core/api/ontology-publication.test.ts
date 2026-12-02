// @vitest-environment node
import { afterEach, expect, it, vi } from "vitest";
import { ApiClient } from "./client";
const ws = "00000000-0000-4000-8000-000000000001";
const id = "00000000-0000-4000-8000-000000000002";
function response(body: unknown) { const fetch = vi.fn().mockResolvedValue(new Response(JSON.stringify(body), { status: 200 })); vi.stubGlobal("fetch", fetch); return fetch; }
afterEach(() => vi.unstubAllGlobals());
it("keeps review policies fail-closed for older or malformed responses", async () => {
 const client = new ApiClient("https://api.example.test");
 response({ items: [{ checkpoint: "G0", revision: 1, reviewer_ids: [id], eligible_ids: [id] }] });
 expect(await client.getStageReviewPolicies(ws)).toMatchObject({ canManage: false, items: [{ checkpoint: "G0", eligibleIds: [id] }] });
 response({ items: [{ checkpoint: "G9", revision: 1, reviewer_ids: [id] }], can_manage: true });
 expect(await client.getStageReviewPolicies(ws)).toBeNull();
});
it("sends exact decision content and operation identity without accepting a reviewer id", async () => {
 const fetch = response({});
 await new ApiClient("https://api.example.test").decideOntologyPublication(ws, id, id, { action: "approve", contentDigest: "a".repeat(64), expectedEvent: 1, clientToken: ws, reason: "Reviewed impact", confirmed: true });
 expect(JSON.parse(String(fetch.mock.calls[0]?.[1]?.body))).toEqual({ action: "approve", content_digest: "a".repeat(64), expected_event: 1, client_token: ws, reason: "Reviewed impact", confirmed: true });
});

const review = {
 id, workspace_id: ws, extraction_id: id, checkpoint: "G0", action: "publish", content_digest: "a".repeat(64), ontology_version: "b".repeat(64), connector_versions: [], target_state: "published", scope: { workspace_id: ws, extraction_id: id, sharing: "definitions_only" },
 operation_id: id, requested_by: ws, policy_revision: 1, candidate_revision: 2, candidate_digest: "b".repeat(64), base_version: 0, changes: [], state: "pending", can_decide: true, waiting_for_reviewer: false, expires_at: "2027-01-01T00:00:00Z",
 events: [{ sequence: 1, operation_id: id, actor_id: ws, origin: "human", state: "pending", reason: "Review requested", created_at: "2026-12-02T00:00:00Z" }],
};
it.each([
 { name: "unknown review state", patch: { state: "future" } },
 { name: "missing permission", patch: { can_decide: undefined } },
 { name: "missing waiting state", patch: { waiting_for_reviewer: undefined } },
 { name: "mismatched event state", patch: { events: [{ ...review.events[0], state: "approved" }] } },
])("never enables a decision for $name", async ({ patch }) => {
 response({ items: [{ ...review, ...patch }], next_before: "" });
 const result = await new ApiClient("https://api.example.test").listOntologyPublicationReviews(ws, id);
 expect(result?.items[0]?.canDecide).toBe(false);
});
it("rejects reviews from another workspace or scope", async () => {
 const client = new ApiClient("https://api.example.test");
 response({ items: [{ ...review, workspace_id: id, scope: { ...review.scope, workspace_id: id } }] });
 expect(await client.listOntologyPublicationReviews(ws, id)).toBeNull();
 response({ items: [{ ...review, scope: { ...review.scope, sharing: "raw_materials" } }] });
 expect(await client.listOntologyPublicationReviews(ws, id)).toBeNull();
});

const publication = {
 workspace_id: ws, extraction_id: id, version: 1, review_id: id, candidate_digest: "b".repeat(64), content_digest: "a".repeat(64), candidate_revision: 2, base_version: 0,
 input_digest: "c".repeat(64), build_id: id, engine_version: "fixed-engine", metamodel: "v6", consumer_contract: "multica-ontology-definitions/v1", consumer_contract_digest: "d".repeat(64), connector_versions: [], sources: [], artifacts: [], elements: [], changes: [], published_by: ws, published_at: "2026-12-02T00:00:00Z", review_state: "approved", valid: true, execution_enabled: false,
};
it.each([
 { name: "unknown review state", patch: { review_state: "future" } },
 { name: "missing validity", patch: { valid: undefined } },
 { name: "unexpected execution", patch: { execution_enabled: true } },
 { name: "unknown consumer contract", patch: { consumer_contract: "future/v2" } },
])("keeps published $name unusable", async ({ patch }) => {
 response({ ...publication, ...patch });
 expect((await new ApiClient("https://api.example.test").getOntologyPublication(ws, id, 1))?.valid).toBe(false);
});
it("rejects mismatched publication versions, identities and malformed library responses", async () => {
 const client = new ApiClient("https://api.example.test");
 response({ ...publication, version: 2 }); expect(await client.getOntologyPublication(ws, id, 1)).toBeNull();
 response({ items: [{ ...publication, workspace_id: id }], next_before: 0 }); expect(await client.listOntologyPublications(ws, id)).toBeNull();
 response({ items: [{ valid: true }] }); expect(await client.listOntologyPublicationLibrary(ws)).toBeNull();
});
