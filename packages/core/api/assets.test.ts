// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "./client";
import { AssetRecordSchema } from "./asset-schemas";
import { assetListOptions, assetQueryParams, assetVersionBody, emptyAssetMetadata } from "../assets";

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
});
