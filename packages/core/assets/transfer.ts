import { sha256 } from "@noble/hashes/sha256";
import { bytesToHex } from "@noble/hashes/utils";
import type { ApiClient } from "../api/client";
import type { AssetDetail, AssetFile, AssetFileInput, AssetVersionInput } from "./types";
import type { AssetUpload } from "../api/asset-transfer-schemas";
export type { AssetStorage, AssetUpload, AssetDownload, AssetAttachmentPreview } from "../api/asset-transfer-schemas";

export type AssetTransferPhase = "hashing" | "preparing" | "uploading" | "sealing" | "complete";
export interface AssetTransferProgress { phase: AssetTransferPhase; bytes: number; total: number }
export class AssetTransferError extends Error {
  constructor(public readonly code: "file_mismatch" | "stale" | "invalid" | "too_large") { super(code); }
}
const chunkSize = 4 * 1024 * 1024;
export async function hashAssetBlob(blob: Blob, signal?: AbortSignal, progress?: (bytes: number) => void): Promise<string> {
  const hash = sha256.create();
  try {
    for (let offset = 0; offset < blob.size; offset += chunkSize) {
      signal?.throwIfAborted();
      const bytes = new Uint8Array(await blob.slice(offset, offset + chunkSize).arrayBuffer());
      signal?.throwIfAborted();
      hash.update(bytes);
      progress?.(Math.min(blob.size, offset + bytes.length));
      // Yield between bounded chunks so pause/navigation remains responsive.
      await new Promise<void>(resolve => setTimeout(resolve, 0));
    }
    signal?.throwIfAborted();
    return bytesToHex(hash.digest());
  } finally { hash.destroy(); }
}

type TransferClient = Pick<ApiClient, "listAssetFiles" | "getAsset" | "saveAssetVersion" | "reserveAssetUpload" | "assetUploadState" | "putAssetPart">;
export interface AssetUploadPreparation {
  client: TransferClient; wsId: string; detail: AssetDetail; file: File; relativePath: string; role: string;
  clientToken: string; maxFileBytes: number; signal?: AbortSignal;
  onProgress?: (p: AssetTransferProgress) => void;
}
export async function loadAssetFileDeclarations(client: TransferClient, wsId: string, detail: AssetDetail, signal?: AbortSignal) {
  const files: AssetFile[] = [];
  const seen = new Set<string>();
  let cursor = "";
  do {
    signal?.throwIfAborted();
    if (seen.has(cursor)) throw new AssetTransferError("invalid");
    seen.add(cursor);
    const page = await client.listAssetFiles(wsId, detail.asset.id, detail.version.id, cursor);
    files.push(...page.items);
    if (files.length > 1000 || seen.size > 1000) throw new AssetTransferError("invalid");
    cursor = page.nextCursor;
  } while (cursor);
  return files;
}
/** Freeze a declaration against the captured revision before reserving bytes. */
export async function prepareAssetUpload(p: AssetUploadPreparation): Promise<AssetUpload> {
  const { file, signal } = p;
  if (file.size > p.maxFileBytes) throw new AssetTransferError("too_large");
  if (!p.relativePath || !p.role) throw new AssetTransferError("invalid");
  p.onProgress?.({ phase: "hashing", bytes: 0, total: file.size });
  const digest = await hashAssetBlob(file, signal, bytes => p.onProgress?.({ phase: "hashing", bytes, total: file.size }));
  p.onProgress?.({ phase: "preparing", bytes: 0, total: file.size });
  return reserveDeclaredAssetUpload({ ...p, declaration: { relativePath: p.relativePath, role: p.role, sizeBytes: file.size, sha256: digest, contentType: file.type } });
}
export interface AssetDeclarationPreparation {
  client: TransferClient; wsId: string; detail: AssetDetail; declaration: AssetFileInput;
  clientToken: string; maxFileBytes: number; signal?: AbortSignal; attachmentPreviewToken?: string;
}
export async function reserveDeclaredAssetUpload(p: AssetDeclarationPreparation): Promise<AssetUpload> {
  const { client, wsId, detail, declaration, signal } = p;
  if (declaration.sizeBytes === null || declaration.sizeBytes > p.maxFileBytes) throw new AssetTransferError("too_large");
  if (!declaration.relativePath || !declaration.role || !/^[0-9a-f]{64}$/.test(declaration.sha256)) throw new AssetTransferError("invalid");
  const current = await client.getAsset(wsId, detail.asset.id, detail.version.id);
  if (!current || current.version.revision !== detail.version.revision || current.version.publicationStatus !== "draft" || current.asset.archivedAt) throw new AssetTransferError("stale");
  const files = await loadAssetFileDeclarations(client, wsId, detail, signal);
  const existing = files.find(f => f.relativePath === declaration.relativePath);
  let revision = detail.version.revision;
  let target = existing;
  if (!existing || existing.sizeBytes !== declaration.sizeBytes || existing.sha256 !== declaration.sha256 || existing.role !== declaration.role) {
    const input: AssetVersionInput = {
      label: detail.version.label, revision, metadata: detail.version.metadata, sourceSummary: detail.version.sourceSummary,
      files: [...files.filter(f => f.relativePath !== declaration.relativePath).map(f => ({ ...f, sha256: f.sha256 ?? "" })), declaration],
      locations: detail.locations.map(l => ({ ...l, referenceId: l.referenceId ?? "" })),
      relations: detail.relations.map(r => ({ sourceVersionId: r.sourceVersionId, kind: r.kind })),
    };
    signal?.throwIfAborted();
    const saved = await client.saveAssetVersion(wsId, detail.asset.id, input, detail.version.id);
    if (!saved) throw new AssetTransferError("invalid");
    revision = saved.revision;
    target = (await loadAssetFileDeclarations(client, wsId, detail, signal)).find(f => f.relativePath === declaration.relativePath);
  }
  if (!target || target.sha256 !== declaration.sha256 || target.sizeBytes !== declaration.sizeBytes) throw new AssetTransferError("stale");
  signal?.throwIfAborted();
  const args = [wsId, detail.asset.id, detail.version.id, target.id, revision, p.clientToken, signal] as const;
  const upload = p.attachmentPreviewToken ? await client.reserveAssetUpload(...args, p.attachmentPreviewToken) : await client.reserveAssetUpload(...args);
  if (upload.assetId !== detail.asset.id || upload.versionId !== detail.version.id || upload.fileId !== target.id || upload.sizeBytes !== declaration.sizeBytes || upload.sha256 !== declaration.sha256) throw new AssetTransferError("invalid");
  return upload;
}
export interface AssetUploadExecution {
  client: TransferClient; wsId: string; upload: AssetUpload; file: File; signal?: AbortSignal;
  onProgress?: (p: AssetTransferProgress) => void;
}
/** Reselecting a file always verifies its bytes before skipping persisted parts. */
export async function runAssetUpload(p: AssetUploadExecution): Promise<AssetUpload> {
  const { client, wsId, file, signal } = p;
  if (p.upload.sourceKind) throw new AssetTransferError("invalid");
  p.onProgress?.({ phase: "hashing", bytes: 0, total: file.size });
  if (file.size !== p.upload.sizeBytes || await hashAssetBlob(file, signal, bytes => p.onProgress?.({ phase: "hashing", bytes, total: file.size })) !== p.upload.sha256) throw new AssetTransferError("file_mismatch");
  let state = await client.assetUploadState(wsId, p.upload.id, "state", signal);
  if (state.sourceKind || state.assetId !== p.upload.assetId || state.versionId !== p.upload.versionId || state.fileId !== p.upload.fileId || state.sha256 !== p.upload.sha256 || state.sizeBytes !== file.size) throw new AssetTransferError("invalid");
  if (state.state === "complete") return state;
  if (["reserved", "initializing"].includes(state.state)) state = await client.assetUploadState(wsId, state.id, "start", signal);
  if (state.state !== "uploading" && state.state !== "sealing") throw new AssetTransferError("stale");
  const done = new Set(state.completedParts);
  let sent = [...done].reduce((n, part) => n + Math.max(0, Math.min(state.partSize, file.size - (part - 1) * state.partSize)), 0);
  p.onProgress?.({ phase: "uploading", bytes: sent, total: file.size });
  if (state.state === "uploading") for (let number = 1; number <= state.partCount; number++) {
    signal?.throwIfAborted();
    if (done.has(number)) continue;
    const part = file.slice((number - 1) * state.partSize, Math.min(file.size, number * state.partSize));
    const digest = await hashAssetBlob(part, signal);
    await client.putAssetPart(wsId, state.id, number, digest, part, signal);
    sent += part.size;
    p.onProgress?.({ phase: "uploading", bytes: sent, total: file.size });
  }
  signal?.throwIfAborted();
  p.onProgress?.({ phase: "sealing", bytes: file.size, total: file.size });
  const completed = await client.assetUploadState(wsId, state.id, "complete", signal);
  if (completed.state !== "complete") throw new AssetTransferError("invalid");
  p.onProgress?.({ phase: "complete", bytes: file.size, total: file.size });
  return completed;
}
