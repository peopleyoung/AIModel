// @vitest-environment node
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiClient } from "./client";
import { AssetUploadSchema } from "./asset-transfer-schemas";
import { setSchemaLogger } from "./schema";
import { noopLogger } from "../logger";
const id = "018b38a0-0000-7000-8000-000000000001";
const other = "018b38a0-0000-7000-8000-000000000002";
const state = { id, asset_id: id, version_id: id, file_id: id, revision: 1, state: "uploading", size_bytes: 3, sha256: "a".repeat(64), part_size: 8388608, part_count: 1, completed_parts: [], expires_at: "2026-12-01T00:00:00Z" };
function respond(body: unknown) {
  const fetch = vi.fn((_url: string, _init?: RequestInit) => Promise.resolve(new Response(JSON.stringify(body))));
  vi.stubGlobal("fetch", fetch);return fetch;
}
afterEach(() => { vi.unstubAllGlobals(); setSchemaLogger(noopLogger); });
describe("asset transfer API boundary", () => {
  it("rejects malformed transfer success responses and unsafe part geometry", async () => {
    respond({ invalid: true }); const client = new ApiClient("https://api.example.test");
    expect((await client.getAssetStorage(id)).enabled).toBe(false);
    await expect(client.listAssetUploads(id, id, id)).rejects.toThrow("Invalid asset upload list");
    await expect(client.reserveAssetUpload(id, id, id, id, 1, id)).rejects.toThrow("Invalid asset upload");
    await expect(client.assetUploadState(id, id)).rejects.toThrow("Invalid asset upload");
    await expect(client.previewAssetAttachmentImport(id, id, id, id, "", "data")).rejects.toThrow("Invalid asset attachment preview");
    await expect(client.importAssetAttachment(id, id, "invalid")).rejects.toThrow("Invalid asset attachment import");
    expect(AssetUploadSchema.safeParse({ ...state, part_count: 2 }).success).toBe(false);
    expect(AssetUploadSchema.safeParse({ ...state, completed_parts: [1, 1] }).success).toBe(false);
    expect(AssetUploadSchema.safeParse({ ...state, completed_parts: [2] }).success).toBe(false);
    expect(AssetUploadSchema.parse({ ...state, state: "future-state" }).state).toBe("unknown");
    respond({ ...state, id: other });await expect(client.assetUploadState(id, id)).rejects.toThrow("Invalid asset upload");
  });
  it("sends raw Blob parts with their hash, signal and octet-stream type", async () => {
    const fetch = vi.fn().mockResolvedValue(new Response(null, { status: 204 }));vi.stubGlobal("fetch", fetch);
    const client = new ApiClient("https://api.example.test");const body = new Blob(["abc"]);const control = new AbortController();
    await client.putAssetPart(id, id, 1, state.sha256, body, control.signal);
    expect(fetch).toHaveBeenCalledWith(expect.stringContaining(`/asset-uploads/${id}/parts/1`), expect.objectContaining({ body, signal: control.signal, method: "PUT", headers: expect.objectContaining({ "Content-Type": "application/octet-stream", "X-Asset-Part-SHA256": state.sha256 }) }));
  });
  it("accepts only exact same-API download capabilities and redacts invalid response samples", async () => {
    const client = new ApiClient("https://api.example.test");
    const path = `/api/workspaces/${id}/assets/${id}/versions/${id}/files/${id}/signed-content`;
    const query = `?actor=${id}&exp=1796083200&sig=${"a".repeat(64)}`;
    respond({ download_path: path + query, expires_at: state.expires_at });
    expect((await client.mintAssetDownload(id, id, id, id)).downloadPath).toBe(path + query);
    for (const value of ["https://evil.example/" + query, "//evil.example/" + query, path.replace(`/files/${id}`, `/files/${other}`) + query, path + query + "&sig=duplicate", path + query + "#leak"]) {
      respond({ download_path: value, expires_at: state.expires_at });
      await expect(client.mintAssetDownload(id, id, id, id)).rejects.toThrow("Invalid asset download");
    }
    const warn = vi.fn();setSchemaLogger({ ...noopLogger, warn });
    respond({ download_path: path + query, expires_at: 123, secret: "never-log-this" });
    await expect(client.mintAssetDownload(id, id, id, id)).rejects.toThrow("Invalid asset download response");
    expect(warn).toHaveBeenCalledWith(expect.any(String), expect.objectContaining({ received: null }));
    expect(JSON.stringify(warn.mock.calls)).not.toContain("never-log-this");
  });
  it("validates dataset export capability grants and redacts invalid responses", async () => {
    const client = new ApiClient("https://api.example.test");
    const path = `/api/workspaces/${id}/assets/${id}/versions/${id}/dataset-export/signed-content`;
    const query = `?actor=${id}&exp=1796083200&format=yolo_seg&include_images=1&sig=${"a".repeat(64)}`;
    const fetch = respond({ download_path: path + query, url: path + query, expires_at: state.expires_at, filename: "ds-v1-yolo_seg.zip" });
    const out = await client.mintDatasetExportDownload(id, id, id, "yolo_seg", true);
    expect(out.downloadPath).toBe(path + query);
    expect(out.filename).toBe("ds-v1-yolo_seg.zip");
    expect(JSON.parse(String(fetch.mock.calls[0]?.[1]?.body))).toEqual({ format: "yolo_seg", include_images: true });
    for (const value of [
      "https://evil.example/" + query,
      path + query.replace("format=yolo_seg", "format=voc"),
      path + query.replace("include_images=1", "include_images=0"),
      path + query + "&extra=1",
    ]) {
      respond({ download_path: value, expires_at: state.expires_at });
      await expect(client.mintDatasetExportDownload(id, id, id, "yolo_seg", true)).rejects.toThrow("Invalid dataset export download");
    }
    const warn = vi.fn(); setSchemaLogger({ ...noopLogger, warn });
    respond({ download_path: path + query, expires_at: 123, secret: "never-log-export-secret" });
    await expect(client.mintDatasetExportDownload(id, id, id, "yolo_seg", true)).rejects.toThrow("Invalid dataset export download response");
    expect(JSON.stringify(warn.mock.calls)).not.toContain("never-log-export-secret");
  });
});

it("binds an attachment preview at reserve and refuses an incomplete import response", async () => {
 const fetch = respond(state);const client = new ApiClient("https://api.example.test");
 await client.reserveAssetUpload(id,id,id,id,1,id,undefined,"preview.signature");
 expect(JSON.parse(String(fetch.mock.calls[0]?.[1]?.body))).toMatchObject({ attachment_preview_token: "preview.signature", file_id: id, revision: 1 });
 await expect(client.importAssetAttachment(id,id,"preview.signature")).rejects.toThrow("Invalid asset attachment import response");
 respond({ ...state, state: "complete", source_kind: "attachment", source_reference_id: other });
 expect((await client.importAssetAttachment(id,id,"preview.signature")).sourceReferenceId).toBe(other);
});

it("parses asset file summaries and passes filter query params on listAssetFiles", async () => {
  const client = new ApiClient("https://api.example.test");
  const fetchSummary = respond({
    total_files: 42,
    total_bytes: 102400,
    image_files: 35,
    annotation_files: 3,
    by_role: [{ key: "data", count: 35, total_bytes: 100000 }],
    by_verification: [{ key: "verified", count: 42, total_bytes: 102400 }],
    by_content_type: [{ key: "image/jpeg", count: 35, total_bytes: 100000 }],
  });
  const summary = await client.getAssetFilesSummary(id, id, id);
  expect(summary.totalFiles).toBe(42);
  expect(summary.imageFiles).toBe(35);
  expect(summary.annotationFiles).toBe(3);
  expect(String(fetchSummary.mock.calls[0]?.[0])).toContain(`/versions/${id}/files/summary`);

  const fetchFiles = respond({
    items: [{
      id,
      relative_path: "images/train/a.jpg",
      role: "data",
      size_bytes: 1234,
      managed: true,
      sha256: "a".repeat(64),
      content_type: "image/jpeg",
      verification_status: "verified",
      media_width: 640,
      media_height: 480,
    }],
    next_cursor: "cur2",
  });
  const page = await client.listAssetFiles(id, id, id, "cur1", 60, {
    role: "data",
    pathPrefix: "images/train/",
    q: "a.jpg",
  });
  expect(page.items[0]?.mediaWidth).toBe(640);
  expect(page.items[0]?.mediaHeight).toBe(480);
  const url = new URL(String(fetchFiles.mock.calls[0]?.[0]));
  expect(url.searchParams.get("cursor")).toBe("cur1");
  expect(url.searchParams.get("limit")).toBe("60");
  expect(url.searchParams.get("role")).toBe("data");
  expect(url.searchParams.get("path_prefix")).toBe("images/train/");
  expect(url.searchParams.get("q")).toBe("a.jpg");
});
