// @vitest-environment node
import { describe, expect, it, vi } from "vitest";
import { ApiClient } from "../api/client";
import { hashAssetBlob, prepareAssetUpload, runAssetUpload, type AssetUpload } from "./transfer";
import { emptyAssetMetadata, type AssetDetail, type AssetFile } from "./types";

const digest = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad";
const detail: AssetDetail = {
  asset: { id: "a", workspaceId: "ws", name: "Synthetic", kind: "dataset", description: "", ownerId: "u", projectId: null, tags: [], archivedAt: null, createdAt: "", updatedAt: "" },
  version: { id: "v", assetId: "a", workspaceId: "ws", label: "v1", revision: 3, publicationStatus: "draft", verificationStatus: "pending", reviewStatus: "unknown", metadata: emptyAssetMetadata, sourceSummary: "source", manifestDigest: null, verifiedAt: null, publishedAt: null, createdAt: "", filesManaged: false },
  locations: [{ id: "l", kind: "external", referenceId: null, node: "gpu", path: "/data", description: "source", availability: "unknown", checkedAt: null, sourceReferenceExists: true }],
  relations: [{ id: "r", versionId: "v", sourceVersionId: "base", kind: "derived_from", sourceAssetId: "base-a", sourceName: "Base", sourceLabel: "v1" }],
  datasetExport: { available: false, formats: [] },
};
const declaration: AssetFile = { id: "f", relativePath: "data.json", role: "data", sizeBytes: 3, sha256: digest, contentType: "application/json", managed: false, verificationStatus: "pending", mediaWidth: null, mediaHeight: null };
const intent: AssetUpload = { id: "upload", assetId: "a", versionId: "v", fileId: "f", revision: 3, state: "uploading", sizeBytes: 3, sha256: digest, partSize: 2, partCount: 2, completedParts: [1], sourceKind: "", sourceReferenceId: null, expiresAt: "2026-12-01T00:00:00Z" };
function setup() {
  const client = new ApiClient("https://example.test");
  vi.spyOn(client, "getAsset").mockResolvedValue(detail);
  vi.spyOn(client, "listAssetFiles").mockResolvedValue({ items: [declaration], nextCursor: "" });
  vi.spyOn(client, "saveAssetVersion").mockResolvedValue({ ...detail.version, revision: 4 });
  vi.spyOn(client, "reserveAssetUpload").mockResolvedValue(intent);
  vi.spyOn(client, "assetUploadState").mockImplementation(async (_ws, _id, action) => ({ ...intent, state: action === "complete" ? "complete" : "uploading" }));
  vi.spyOn(client, "putAssetPart").mockResolvedValue();
  return client;
}
describe("asset upload coordinator", () => {
  it("hashes bounded slices and supports empty files", async () => {
    const blob = new Blob([new Uint8Array(9 * 1024 * 1024)]);
    const slice = vi.spyOn(blob, "slice");
    await hashAssetBlob(blob);
    expect(slice).toHaveBeenCalledTimes(3);
    for (const [start = 0, end = 0] of slice.mock.calls) expect(end - start).toBeLessThanOrEqual(4 * 1024 * 1024);
    expect(await hashAssetBlob(new Blob([]))).toBe("e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855");
  });
  it("verifies a reselected file and skips only persisted complete parts", async () => {
    const client = setup();
    await runAssetUpload({ client, wsId: "ws", upload: intent, file: new File(["abc"], "data.json") });
    expect(client.putAssetPart).toHaveBeenCalledTimes(1);
    const call = vi.mocked(client.putAssetPart).mock.calls[0]!;
    expect(call.slice(0, 3)).toEqual(["ws", "upload", 2]);
    expect(await call[4].text()).toBe("c");
    expect(call[3]).toBe(await hashAssetBlob(new Blob(["c"])));
    expect(client.assetUploadState).toHaveBeenLastCalledWith("ws", "upload", "complete", undefined);
  });
  it("rejects a different file even with an identical name and size", async () => {
    const client = setup();
    await expect(runAssetUpload({ client, wsId: "ws", upload: intent, file: new File(["abd"], "data.json") })).rejects.toMatchObject({ code: "file_mismatch" });
    expect(client.assetUploadState).not.toHaveBeenCalled();
    expect(client.putAssetPart).not.toHaveBeenCalled();
  });
  it("pauses without sealing or sending another part", async () => {
    const client = setup();
    const control = new AbortController();
    vi.mocked(client.putAssetPart).mockImplementation(async () => { control.abort(); });
    await expect(runAssetUpload({ client, wsId: "ws", upload: intent, file: new File(["abc"], "data.json"), signal: control.signal })).rejects.toMatchObject({ name: "AbortError" });
    expect(client.assetUploadState).not.toHaveBeenCalledWith("ws", "upload", "complete", expect.anything());
  });
  it("does not mutate an unchanged declaration or lose its content type", async () => {
    const client = setup();
    await prepareAssetUpload({ client, wsId: "ws", detail, file: new File(["abc"], "data.json"), relativePath: "data.json", role: "data", clientToken: "token", maxFileBytes: 10 });
    expect(client.saveAssetVersion).not.toHaveBeenCalled();
    expect(client.reserveAssetUpload).toHaveBeenCalledWith("ws", "a", "v", "f", 3, "token", undefined);
  });
  it("preserves every declaration page, locations and relations on a new upload", async () => {
    const client = setup();
    vi.mocked(client.listAssetFiles)
      .mockResolvedValueOnce({ items: [{ ...declaration, id: "old", relativePath: "other.json", sha256: null, sizeBytes: null }], nextCursor: "next" })
      .mockResolvedValueOnce({ items: [{ ...declaration, id: "last", relativePath: "last.json" }], nextCursor: "" });
    await prepareAssetUpload({ client, wsId: "ws", detail, file: new File(["abc"], "data.json"), relativePath: "data.json", role: "data", clientToken: "token", maxFileBytes: 10 });
    expect(client.saveAssetVersion).toHaveBeenCalledWith("ws", "a", expect.objectContaining({ revision: 3,
      files: expect.arrayContaining([expect.objectContaining({ relativePath: "other.json", sizeBytes: null, sha256: "" }), expect.objectContaining({ relativePath: "last.json" }), expect.objectContaining({ relativePath: "data.json", sizeBytes: 3, sha256: digest })]),
      locations: expect.arrayContaining([expect.objectContaining({ node: "gpu", path: "/data" })]), relations: [{ sourceVersionId: "base", kind: "derived_from" }],
    }), "v");
    expect(client.reserveAssetUpload).toHaveBeenCalledWith("ws", "a", "v", "f", 4, "token", undefined);
  });
  it("rejects stale revisions before changing the declaration", async () => {
    const client = setup();
    vi.mocked(client.getAsset).mockResolvedValue({ ...detail, version: { ...detail.version, revision: 4 } });
    await expect(prepareAssetUpload({ client, wsId: "ws", detail, file: new File(["abc"], "data.json"), relativePath: "data.json", role: "data", clientToken: "token", maxFileBytes: 10 })).rejects.toMatchObject({ code: "stale" });
    expect(client.saveAssetVersion).not.toHaveBeenCalled();
    expect(client.reserveAssetUpload).not.toHaveBeenCalled();
  });
  it("fails closed on unknown state and never completes a failed part", async () => {
    const client = setup();
    vi.mocked(client.assetUploadState).mockResolvedValueOnce({ ...intent, state: "unknown" });
    await expect(runAssetUpload({ client, wsId: "ws", upload: intent, file: new File(["abc"], "data.json") })).rejects.toMatchObject({ code: "stale" });
    vi.mocked(client.putAssetPart).mockRejectedValueOnce(new Error("offline"));
    await expect(runAssetUpload({ client, wsId: "ws", upload: intent, file: new File(["abc"], "data.json") })).rejects.toThrow("offline");
    expect(client.assetUploadState).not.toHaveBeenCalledWith("ws", "upload", "complete", expect.anything());
  });
});
