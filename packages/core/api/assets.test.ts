// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "./client";
import { AssetRecordSchema, AssetWorkflowResponseSchema } from "./asset-schemas";
import { assetListOptions, assetQueryParams, assetVersionBody, emptyAssetMetadata, isManagedIssueLocation } from "../assets";

const timestamp = "2026-11-30T00:00:00Z";
const asset = { id: "a", workspace_id: "ws", kind: "dataset", name: "Historical data", owner_id: "u", created_at: timestamp, updated_at: timestamp };
const version = { id: "v", workspace_id: "ws", asset_id: "a", label: "v1", revision: 1, publication_status: "published", verification_status: "pending", review_status: "unknown", metadata: {}, source_summary: "External files", created_at: timestamp };
function response(body: unknown) {
  const fetch = vi.fn().mockImplementation(() => Promise.resolve(new Response(JSON.stringify(body), { status: 200 })));
  vi.stubGlobal("fetch", fetch);
  return fetch;
}
afterEach(() => vi.unstubAllGlobals());
describe("asset API contract", () => {
  it("keeps pending published assets and an exact matched version", async () => {
    const fetch = response({ items: [{ asset, version }], next_cursor: "next", applied_filters: { format: "coco", publication: "published" } });
    const data = await new ApiClient("https://api.example.test").listAssets("ws", { format: "coco", projectId: "p", taskType: "detect" }, "prev");
    expect(data.items[0]?.version).toMatchObject({ id: "v", publicationStatus: "published", verificationStatus: "pending", reviewStatus: "unknown", manifestDigest: null, verifiedAt: null });
    expect(data.nextCursor).toBe("next");
    expect(data.appliedFilters.format).toBe("coco");
    const url = new URL(String(fetch.mock.calls[0]?.[0]));
    expect(url.pathname).toBe("/api/workspaces/ws/assets");
    expect(Object.fromEntries(url.searchParams)).toMatchObject({ project_id: "p", task_type: "detect", cursor: "prev", limit: "20" });
  });
  it("supports unknown future enums without claiming known evidence", () => {
    const parsed = AssetRecordSchema.parse({ asset: { ...asset, kind: "future-type" }, version: { ...version, verification_status: "future-state" } });
    expect(parsed.asset.kind).toBe("unknown");
    expect(parsed.version.verificationStatus).toBe("future-state");
    expect(parsed.version.metadata.sampleCount).toBeNull();
  });
  it("falls back for malformed responses on every read and write boundary", async () => {
    response({ invalid: true });
    const client = new ApiClient("https://api.example.test");
    expect(await client.listAssets("ws")).toEqual({ items: [], nextCursor: "", appliedFilters: {} });
    expect(await client.getAsset("ws", "a")).toBeNull();
    expect(await client.listAssetVersions("ws", "a")).toEqual({ items: [], nextCursor: "" });
    expect(await client.getAssetLineage("ws", "a")).toEqual({ items: [], nextCursor: "" });
    await expect(client.listAssetFiles("ws", "a", "v")).rejects.toThrow("Invalid asset file declaration");
    const input = { label: "v1", sourceSummary: "source", metadata: emptyAssetMetadata, files: [], locations: [], relations: [] };
    expect(await client.createAsset("ws", { name: "data", kind: "dataset", description: "", ownerId: "u", projectId: "", tags: [], version: input })).toBeNull();
    expect(await client.saveAssetVersion("ws", "a", input)).toBeNull();
    expect(await client.publishAssetVersion("ws", "a", "v", 1)).toBeNull();
    expect(await client.archiveAsset("ws", "a")).toBeNull();
  });
  it("encodes exact version paths and writes the expected revision", async () => {
    const fetch = response({ asset, version, locations: [], relations: [] });
    const client = new ApiClient("https://api.example.test");
    expect((await client.getAsset("ws", "a", "v"))?.version.id).toBe("v");
    expect(String(fetch.mock.calls[0]?.[0])).toContain("/assets/a/versions/v");
    response(version);
    expect((await client.publishAssetVersion("ws", "a", "v", 4))?.publicationStatus).toBe("published");
  });
  it("namespaces query state by workspace and maps declaration fields", () => {
    expect(assetListOptions("ws1").queryKey).not.toEqual(assetListOptions("ws2").queryKey);
    expect(assetQueryParams({ projectId: "p", taskType: "classify" }).get("project_id")).toBe("p");
    expect(assetVersionBody({ label: "v1", revision: 7, metadata: { ...emptyAssetMetadata, sampleCount: 0 }, sourceSummary: "source", files: [{ relativePath: "weights.bin", role: "weights", sizeBytes: null, sha256: "", contentType: "" }], locations: [], relations: [] })).toMatchObject({ revision: 7, source_summary: "source", metadata: { sample_count: 0 }, files: [{ relative_path: "weights.bin", size_bytes: null }] });
  });
  it("maps workflow filter params and custom limit in assetQueryParams", () => {
    const params = assetQueryParams(
      {
        issueId: "YANG-31",
        issueStatus: "blocked",
        issueStatusCategory: "started",
        assigneeId: "agent-1",
        hasLinkedIssue: "true",
      },
      "cur-1",
      60,
    );
    expect(Object.fromEntries(params)).toEqual({
      issue_id: "YANG-31",
      issue_status: "blocked",
      issue_status_category: "started",
      assignee_id: "agent-1",
      has_linked_issue: "true",
      cursor: "cur-1",
      limit: "60",
    });
  });
  it("identifies server-managed issue locations accurately", () => {
    expect(isManagedIssueLocation({ kind: "issue", description: "input:train" })).toBe(true);
    expect(isManagedIssueLocation({ kind: "issue", description: "output:annotation" })).toBe(true);
    expect(isManagedIssueLocation({ kind: "issue", description: "manual note" })).toBe(false);
    expect(isManagedIssueLocation({ kind: "external", description: "input:train" })).toBe(false);
  });
  it("parses workflow, issue assets, and collaboration issue responses with safe fallback", async () => {
    const parsedWorkflow = AssetWorkflowResponseSchema.parse({
      asset_id: "a",
      version_id: "v",
      lineage: {
        max_depth: 3,
        truncated_upstream: true,
        truncated_downstream: false,
        nodes: [{ asset_id: "a", version_id: "v", asset_name: "ds", version_label: "v1", kind: "future", node_kind: "future", readiness: "future", is_current: true, depth: 0 }],
        edges: [{ source_version_id: "v0", target_version_id: "v", relation_kind: "future", action_kind: "future" }],
      },
      linked_issues: [],
      activities: [{ id: "act-1", kind: "future_phase2", status: "succeeded", title: "Eval" }],
      latest_evaluation: null,
      evaluations: [],
    });
    expect(parsedWorkflow.lineage.truncatedUpstream).toBe(true);
    expect(parsedWorkflow.lineage.nodes[0]?.kind).toBe("unknown");
    expect(parsedWorkflow.lineage.edges[0]?.actionKind).toBe("unknown");
    expect(parsedWorkflow.activities[0]?.kind).toBe("unknown");

    response({ invalid: true });
    const client = new ApiClient("https://api.example.test");
    expect(await client.getAssetWorkflow("ws", "a", "v")).toBeNull();
    expect(await client.getIssueAssets("iss-1")).toBeNull();
    expect(
      await client.createAssetCollaborationIssue("ws", "a", {
        flowTemplate: "train",
        title: "Train model",
      }),
    ).toBeNull();
  });
});
