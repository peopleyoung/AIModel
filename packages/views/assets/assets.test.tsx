import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { ReactNode } from "react";
import { ApiError } from "@multica/core/api";
import { emptyAssetMetadata, type AssetDetail as Detail } from "@multica/core/assets";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
import { renderWithI18n } from "../test/i18n";
import { AssetsPage } from "./assets-page";
import { AssetDetail } from "./asset-detail";

const mocks = vi.hoisted(() => ({ list: vi.fn(), detail: vi.fn(), members: vi.fn(), projects: vi.fn(), files: vi.fn(), filesSummary: vi.fn(), fetchThumb: vi.fn(), versions: vi.fn(), publish: vi.fn(), archive: vi.fn(), save: vi.fn(), create: vi.fn(), commitZip: vi.fn(), storage: vi.fn(), uploads: vi.fn(), cancelUpload: vi.fn(), mint: vi.fn(), mintExport: vi.fn(), prepare: vi.fn(), run: vi.fn(), download: vi.fn(), previewImport: vi.fn(), importAttachment: vi.fn(), reserveDeclaration: vi.fn() }));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/auth", () => ({ useAuthStore: Object.assign((selector: (s: { user: { id: string } }) => unknown) => selector({ user: { id: "u" } }), { getState: () => ({ user: { id: "u" } }) }) }));
vi.mock("@multica/core/paths", async importOriginal => {
  const original = await importOriginal<typeof import("@multica/core/paths")>();
  return { ...original, useWorkspacePaths: () => original.paths.workspace("ml") };
});
vi.mock("@multica/core/api", async importOriginal => ({ ...await importOriginal<typeof import("@multica/core/api")>(), api: {
  getAssetTrainingCapabilities: vi.fn(async () => ({ enabled: false, runners: [] })), getAssetTrainingApproval: vi.fn(async () => ({ approval: null })), listAssetTrainingRuns: vi.fn(async () => ({ items: [], nextCursor: "" })), getAssetEvaluations: vi.fn(async () => ({ items: [] })),
  getAssetWorkflow: vi.fn(async () => ({ assetId: "a", versionId: "v", lineage: { maxDepth: 3, truncatedUpstream: false, truncatedDownstream: false, nodes: [], edges: [] }, linkedIssues: [], activities: [], latestEvaluation: null, evaluations: [] })),
  listAgents: vi.fn(async () => []), listSquads: vi.fn(async () => []), listIssueStatuses: vi.fn(async () => ({ statuses: [] })),
  getBaseUrl: () => "", listAssets: mocks.list, getAsset: mocks.detail, listMembers: mocks.members, listProjects: mocks.projects,
  listAssetFiles: mocks.files, getAssetFilesSummary: mocks.filesSummary, fetchAssetFileThumbnail: mocks.fetchThumb, listAssetVersions: mocks.versions, publishAssetVersion: mocks.publish,
  archiveAsset: mocks.archive, saveAssetVersion: mocks.save, createAsset: mocks.create, commitAssetZipImport: mocks.commitZip, getAssetStorage: mocks.storage, listAssetUploads: mocks.uploads, cancelAssetUpload: mocks.cancelUpload, mintAssetDownload: mocks.mint, mintDatasetExportDownload: mocks.mintExport, previewAssetAttachmentImport: mocks.previewImport, importAssetAttachment: mocks.importAttachment,
} }));
vi.mock("@multica/core/assets", async importOriginal => ({ ...await importOriginal<typeof import("@multica/core/assets")>(), prepareAssetUpload: mocks.prepare, runAssetUpload: mocks.run, reserveDeclaredAssetUpload: mocks.reserveDeclaration }));
vi.mock("../platform/download-url", () => ({ downloadURL: mocks.download }));
const detail: Detail = {
  asset: { id: "a", workspaceId: "ws", kind: "dataset", name: "Survey data", description: "", ownerId: "u", projectId: null, tags: [], archivedAt: null, createdAt: "2026-11-30", updatedAt: "2026-11-30" },
  version: { id: "v", workspaceId: "ws", assetId: "a", label: "v1", revision: 2, publicationStatus: "draft", verificationStatus: "pending", reviewStatus: "unknown", metadata: emptyAssetMetadata, sourceSummary: "Legacy source", manifestDigest: null, verifiedAt: null, createdAt: "2026-11-30", publishedAt: null, filesManaged: false },
  locations: [], relations: [], datasetExport: { available: false, formats: [] },
};
function mount(children: ReactNode, search = "") {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  const nav: NavigationAdapter = { push: vi.fn(), replace: vi.fn(), back: vi.fn(), pathname: "/ml/assets", searchParams: new URLSearchParams(search), hash: "", getShareableUrl: p => p };
  renderWithI18n(<QueryClientProvider client={client}><NavigationProvider value={nav}>{children}</NavigationProvider></QueryClientProvider>);
  return { client, nav };
}
beforeEach(() => {
  vi.clearAllMocks();
  mocks.storage.mockResolvedValue({ enabled: false });
  mocks.uploads.mockResolvedValue({ items: [], nextCursor: "" });
  mocks.list.mockResolvedValue({ items: [{ asset: detail.asset, version: detail.version }], nextCursor: "next", appliedFilters: {} });
  mocks.detail.mockResolvedValue(detail);
  mocks.members.mockResolvedValue([{ user_id: "u", name: "Owner", role: "owner" }]);
  mocks.projects.mockResolvedValue({ projects: [] });
  mocks.files.mockResolvedValue({ items: [], nextCursor: "" });
  mocks.filesSummary.mockResolvedValue({ totalFiles: 0, totalBytes: 0, imageFiles: 0, annotationFiles: 0, byRole: [], byVerification: [], byContentType: [] });
  mocks.fetchThumb.mockResolvedValue(new Blob([new Uint8Array([0xff, 0xd8])], { type: "image/jpeg" }));
  mocks.versions.mockResolvedValue({ items: [detail.version], nextCursor: "" });
  mocks.publish.mockRejectedValue(new ApiError("Conflict", 409, "Conflict"));
});
afterEach(() => cleanup());
describe("shared asset pages", () => {
  it("passes URL filters and links to the matched version without upgrading evidence", async () => {
    const { nav } = mount(<AssetsPage />, "kind=dataset&publication=draft&format=coco&cursor=before");
    const link = await screen.findByRole("link", { name: /Survey data/ });
    expect(link).toHaveAttribute("href", "/ml/assets/a?version=v");
    expect(mocks.list).toHaveBeenCalledWith("ws", { kind: "dataset", publication: "draft", format: "coco" }, "before", 10);
    expect(screen.getByTestId("asset-more-filters")).toBeVisible();
    fireEvent.click(screen.getByRole("button", { name: "Next page" }));
    await waitFor(() => expect(mocks.list).toHaveBeenCalledWith("ws", expect.anything(), "next", 10));
    fireEvent.click(screen.getByRole("button", { name: "Reset" }));
    expect(nav.push).toHaveBeenCalledWith("/ml/assets");
  });
  it("keeps a failed publication confirmation open and shows the conflict", async () => {
    mount(<AssetDetail assetId="a" />, "version=v");
    fireEvent.click(await screen.findByRole("button", { name: "Publish" }));
    const dialog = await screen.findByRole("alertdialog");
    expect(within(dialog).getByText(/Content verification and human review stay unchanged/)).toBeVisible();
    fireEvent.click(within(dialog).getByRole("button", { name: "Publish" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("This version changed");
    expect(mocks.publish).toHaveBeenCalledWith("ws", "a", "v", 2);
    expect(dialog).toBeVisible();
  });
  it("shows dataset size, project and update time for the matched version", async () => {
    mocks.list.mockResolvedValue({ items: [{ asset: { ...detail.asset, projectId: "p" }, version: { ...detail.version, metadata: { ...emptyAssetMetadata, sampleCount: 4 } } }], nextCursor: "", appliedFilters: {} });
    mocks.projects.mockResolvedValue({ projects: [{ id: "p", title: "Survey project" }] });
    mount(<AssetsPage />);
    const link = await screen.findByRole("link", { name: /Survey data/ });
    const row = link.closest("tr")!;
    expect(within(row).getByText("Sample count: 4")).toBeVisible();
    expect(row.querySelector("time")).toHaveAttribute("dateTime", "2026-11-30");
  });
  it("hides publish/archive for members and retains draft editing", async () => {
    mocks.members.mockResolvedValue([{ user_id: "u", name: "Member", role: "member" }]);
    mount(<AssetDetail assetId="a" />);
    expect(await screen.findByRole("button", { name: "More actions" })).toBeVisible();
    expect(screen.queryByRole("button", { name: "Publish" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Archive" })).not.toBeInTheDocument();
  });
  it("loads every file page before saving a draft", async () => {
    const file = { id: "f1", relativePath: "one.json", role: "data", sizeBytes: null, sha256: null, contentType: "", verificationStatus: "pending" };
    mocks.files.mockImplementation(async (_ws: string, _id: string, _v: string, cursor: string) => cursor ? { items: [{ ...file, id: "f2", relativePath: "two.json" }], nextCursor: "" } : { items: [file], nextCursor: "second" });
    mocks.save.mockResolvedValue(detail.version);
    const { AssetFormDialog } = await import("./asset-form");
    mount(<AssetFormDialog detail={detail} />);
    fireEvent.click(await screen.findByRole("button", { name: "Edit draft" }));
    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByDisplayValue("two.json")).toBeVisible();
    fireEvent.click(within(dialog).getByRole("button", { name: "Save draft" }));
    await waitFor(() => expect(mocks.save).toHaveBeenCalledWith("ws", "a", expect.objectContaining({ revision: 2, files: expect.arrayContaining([expect.objectContaining({ relativePath: "one.json" }), expect.objectContaining({ relativePath: "two.json" })]) }), "v"));
  });
  it("shows an explicit retry when a list request fails", async () => {
    mocks.list.mockRejectedValue(new Error("unavailable"));
    mount(<AssetsPage />);
    expect(await screen.findByRole("alert")).toHaveTextContent("Asset operation failed");
    expect(screen.getByRole("button", { name: "Retry" })).toBeVisible();
  });
});

describe("asset transfer page wiring", () => {
  it("exposes private-storage setup when disabled and hides upload on published versions", async () => {
    mount(<AssetDetail assetId="a" />);
    expect(await screen.findByText(/Asset storage is not enabled/)).toBeVisible();
    expect(screen.queryByRole("button", { name: "Upload file" })).not.toBeInTheDocument();
  });
  it("uploads a selected file and leaves its verified result visible", async () => {
    mocks.storage.mockResolvedValue({ enabled: true, maxFileBytes: 100 });
    const intent = { id: "upload", state: "uploading", sizeBytes: 3, expiresAt: "2026-12-01T00:00:00Z" };
    mocks.prepare.mockResolvedValue(intent);
    mocks.run.mockImplementation(async p => { p.onProgress({ phase: "complete", bytes: 3, total: 3 }); return { ...intent, state: "complete" }; });
    mount(<AssetDetail assetId="a" />);
    fireEvent.click(await screen.findByRole("button", { name: "Upload file" }));
    const dialog = await screen.findByRole("dialog");
    expect(dialog).toHaveTextContent("shared with all workspace members");
    const file = new File(["abc"], "data.json");
    fireEvent.change(within(dialog).getByLabelText("Local file"), { target: { files: [file] } });
    expect(within(dialog).getByLabelText("Relative path")).toHaveValue("data.json");
    fireEvent.click(within(dialog).getByRole("button", { name: "Start upload" }));
    expect(await within(dialog).findByText("Upload verified")).toBeVisible();
    expect(mocks.prepare).toHaveBeenCalledWith(expect.objectContaining({ wsId: "ws", detail, file, relativePath: "data.json", role: "data" }));
    expect(mocks.run).toHaveBeenCalledWith(expect.objectContaining({ upload: intent, file }));
    expect(dialog).toBeVisible();
  });
  it("keeps the selected file and dialog after a transfer error", async () => {
    mocks.storage.mockResolvedValue({ enabled: true, maxFileBytes: 100 });
    mocks.prepare.mockRejectedValue(new ApiError("Conflict", 409, "Conflict"));
    mount(<AssetDetail assetId="a" />);
    fireEvent.click(await screen.findByRole("button", { name: "Upload file" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.change(within(dialog).getByLabelText("Local file"), { target: { files: [new File(["abc"], "data.json")] } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Start upload" }));
    expect(await within(dialog).findByRole("alert")).toHaveTextContent("This version changed");
    expect(within(dialog).getByLabelText("Relative path")).toHaveValue("data.json");
    expect(dialog).toBeVisible();
  });
  it("requires reselecting a file for a server-listed upload and awaits cancellation", async () => {
    mocks.storage.mockResolvedValue({ enabled: true, maxFileBytes: 100 });
    const intent = { id: "resumable", state: "uploading", sizeBytes: 3, expiresAt: "2026-12-01T00:00:00Z" };
    mocks.uploads.mockResolvedValue({ items: [intent], nextCursor: "" });
    let finish: (() => void) | undefined;
    mocks.cancelUpload.mockImplementation(() => new Promise<void>(resolve => { finish = resolve; }));
    mount(<AssetDetail assetId="a" />);
    fireEvent.click(await screen.findByRole("button", { name: "Upload file" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(await within(dialog).findByRole("button", { name: "Select to resume" }));
    expect(within(dialog).getByRole("button", { name: "Resume" })).toBeDisabled();
    fireEvent.click(within(dialog).getByRole("button", { name: "Cancel upload" }));
    await waitFor(() => expect(mocks.cancelUpload).toHaveBeenCalledWith("ws", "resumable"));
    expect(within(dialog).getByRole("button", { name: "Cancel upload" })).toBeDisabled();
    mocks.uploads.mockResolvedValue({ items: [], nextCursor: "" });
    finish!();
    await waitFor(() => expect(within(dialog).getByRole("button", { name: "Start upload" })).toBeVisible());
  });
  it("hides declared hashes in the trained model file list and preview", async () => {
    const sha256 = "a".repeat(64);
    mocks.detail.mockResolvedValue({ ...detail, asset: { ...detail.asset, kind: "model", tags: ["trained"] } });
    mocks.files.mockResolvedValue({ items: [{ id: "f", relativePath: "weights/best.onnx", role: "weights", sizeBytes: 3, sha256, contentType: "", verificationStatus: "verified", managed: true }], nextCursor: "" });
    mount(<AssetDetail assetId="a" />);
    const file = await screen.findByRole("button", { name: "weights/best.onnx" });
    expect(document.body).not.toHaveTextContent(/Declared SHA-256|[a-f0-9]{64}/i);
    fireEvent.click(file);
    expect(await screen.findByRole("dialog")).not.toHaveTextContent(/Declared SHA-256|[a-f0-9]{64}/i);
    expect(screen.queryByTitle(sha256)).toBeNull();
  });

  it("mints a grant only on click and sends it to the native download pipeline", async () => {
    mocks.files.mockResolvedValue({ items: [{ id: "f", relativePath: "weights.bin", role: "weights", sizeBytes: 3, sha256: "abc", contentType: "", verificationStatus: "verified", managed: true }], nextCursor: "" });
    mocks.mint.mockResolvedValue({ downloadPath: "/api/workspaces/ws/assets/a/versions/v/files/f/signed-content?sig=short" });
    mocks.download.mockResolvedValue(undefined);
    mount(<AssetDetail assetId="a" />);
    const button = await screen.findByRole("button", { name: "Download" });
    expect(mocks.mint).not.toHaveBeenCalled();
    fireEvent.click(button);
    await waitFor(() => expect(mocks.download).toHaveBeenCalledWith(expect.stringContaining("/signed-content?sig=short")));
    expect(mocks.mint).toHaveBeenCalledWith("ws", "a", "v", "f");
  });
});

it("previews an attachment before confirming its declaration and copy", async () => {
 mocks.storage.mockResolvedValue({ enabled: true, maxFileBytes: 100 });
 const file = { relativePath: "data.json", role: "data", sizeBytes: 3, sha256: "a".repeat(64), contentType: "application/json" };
 const preview = { file, previewToken: "preview.signature", attachmentId: "source", expiresAt: "2026-12-01T00:00:00Z" };
 mocks.previewImport.mockResolvedValue(preview);mocks.reserveDeclaration.mockResolvedValue({ id: "intent" });mocks.importAttachment.mockResolvedValue({ state: "complete" });
 mount(<AssetDetail assetId="a" />);
 fireEvent.click(await screen.findByRole("button", { name: "Import attachment" }));
 const dialog = await screen.findByRole("dialog");
 fireEvent.change(within(dialog).getByLabelText("Attachment ID"), { target: { value: "source" } });
 expect(within(dialog).queryByRole("button", { name: "Confirm and import" })).not.toBeInTheDocument();
 fireEvent.click(within(dialog).getByRole("button", { name: "Preview import" }));
 expect(await within(dialog).findByText("Import preview")).toBeVisible();
 expect(mocks.reserveDeclaration).not.toHaveBeenCalled();expect(mocks.importAttachment).not.toHaveBeenCalled();
 fireEvent.click(within(dialog).getByRole("button", { name: "Confirm and import" }));
 await waitFor(() => expect(within(dialog).getByRole("status")).toHaveTextContent("Upload verified"));
 expect(mocks.reserveDeclaration).toHaveBeenCalledWith(expect.objectContaining({ declaration: file, attachmentPreviewToken: "preview.signature", detail, wsId: "ws" }));
 expect(mocks.importAttachment).toHaveBeenCalledWith("ws", "intent", "preview.signature", expect.any(AbortSignal));
});

it("imports a dataset ZIP in one step and auto-publishes for workspace admins", async () => {
 mocks.storage.mockResolvedValue({ enabled: true, maxFileBytes: 100 * 1024 * 1024 });
 mocks.create.mockResolvedValue({ asset: { ...detail.asset, id: "a-zip", name: "135" }, version: { ...detail.version, id: "v-zip", revision: 1 } });
 mocks.commitZip.mockResolvedValue({ imported_count: 35, skipped_count: 0, total_bytes: 1024, verification_status: "verified", manifest_digest: "abc", files_managed: true });
 mocks.detail.mockResolvedValue({ ...detail, asset: { ...detail.asset, id: "a-zip" }, version: { ...detail.version, id: "v-zip", revision: 2 } });
 mocks.publish.mockResolvedValue({ ...detail.version, id: "v-zip", publicationStatus: "published" });

 const { nav } = mount(<AssetsPage />);
 fireEvent.click(await screen.findByRole("button", { name: "Import asset" }));
 const unifiedDialog = await screen.findByRole("dialog");
 fireEvent.click(within(unifiedDialog).getByRole("button", { name: "Import assets" }));
 const dialogs = await screen.findAllByRole("dialog");
 const dialog = dialogs[dialogs.length - 1]!;
 const fileInput = dialog.querySelector('input[type="file"]') as HTMLInputElement;
 const zip = new File([new Uint8Array([0x50, 0x4b])], "135.zip", { type: "application/zip" });
 fireEvent.change(fileInput, { target: { files: [zip] } });

 expect(await within(dialog).findByDisplayValue("135")).toBeVisible();
 fireEvent.click(within(dialog).getByRole("button", { name: "Start import" }));

 await waitFor(() => {
   expect(mocks.create).toHaveBeenCalledWith("ws", expect.objectContaining({ kind: "dataset", name: "135" }));
   expect(mocks.commitZip).toHaveBeenCalledWith("ws", "a-zip", "v-zip", { file: zip, role: "data" }, expect.any(AbortSignal));
   expect(mocks.publish).toHaveBeenCalledWith("ws", "a-zip", "v-zip", 2);
   expect(nav.push).toHaveBeenCalledWith("/ml/assets/a-zip?version=v-zip");
 });
});

describe("dataset ZIP export panel", () => {
  it("hides the export section when datasetExport.available is false", async () => {
    mount(<AssetDetail assetId="a" />);
    await screen.findByText("Survey data");
    expect(screen.queryByRole("heading", { name: "Dataset export" })).not.toBeInTheDocument();
  });

  it("mints a dataset export grant with selected format and includeImages toggle and triggers download", async () => {
    mocks.detail.mockResolvedValue({
      ...detail,
      version: { ...detail.version, publicationStatus: "published" },
      datasetExport: { available: true, formats: ["coco", "voc", "yolo", "yolo_seg"] },
    });
    mocks.mintExport.mockResolvedValue({
      downloadPath: "/api/workspaces/ws/assets/a/versions/v/dataset-export/signed-content?actor=u&exp=1&format=coco&include_images=false&sig=abc",
      expiresAt: "2026-12-01T00:05:00Z",
    });
    mocks.download.mockResolvedValue(undefined);
    mount(<AssetDetail assetId="a" />);

    expect(await screen.findByRole("heading", { name: "Dataset export" })).toBeVisible();
    const includeCheckbox = screen.getByRole("checkbox", { name: "Include images" });
    expect(includeCheckbox).toBeChecked();
    fireEvent.click(includeCheckbox);
    expect(includeCheckbox).not.toBeChecked();

    fireEvent.click(screen.getByRole("button", { name: "Download ZIP" }));
    await waitFor(() => {
      expect(mocks.mintExport).toHaveBeenCalledWith("ws", "a", "v", "coco", false);
      expect(mocks.download).toHaveBeenCalledWith(expect.stringContaining("/dataset-export/signed-content?"));
    });
  });

  it("surfaces server error details (e.g. stem collision 409) inline", async () => {
    mocks.detail.mockResolvedValue({
      ...detail,
      version: { ...detail.version, publicationStatus: "published" },
      datasetExport: { available: true, formats: ["coco", "voc", "yolo"] },
    });
    mocks.mintExport.mockRejectedValue(new ApiError("image stem collision prevents voc export", 409, "Conflict"));
    mount(<AssetDetail assetId="a" />);

    fireEvent.click(await screen.findByRole("button", { name: "Download ZIP" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("image stem collision prevents voc export");
  });
});

describe("version summary, filtered file browser, and image preview drawer", () => {
  it("renders version file summary stats and verification breakdown", async () => {
    mocks.filesSummary.mockResolvedValue({
      totalFiles: 38,
      totalBytes: 2 * 1024 * 1024,
      imageFiles: 35,
      annotationFiles: 3,
      byRole: [{ key: "data", count: 35, totalBytes: 1_900_000 }, { key: "annotation", count: 3, totalBytes: 100_000 }],
      byVerification: [{ key: "verified", count: 38, totalBytes: 2 * 1024 * 1024 }],
      byContentType: [{ key: "image/jpeg", count: 35, totalBytes: 1_900_000 }],
    });
    mount(<AssetDetail assetId="a" />);
    fireEvent.click(await screen.findByRole("button", { name: "Technical details" }));
    const summarySection = await screen.findByRole("region", { name: "Version summary" });
    expect(within(summarySection).getByText("38")).toBeVisible();
    expect(within(summarySection).getByText("35")).toBeVisible();
    expect(within(summarySection).getByText("2.0 MB")).toBeVisible();
    expect(within(summarySection).getByText(/Verified · 38/)).toBeVisible();
  });

  it("paginates forward and backward with cursor stack and debounces search filters into URL and API", async () => {
    const fileA = { id: "f1", relativePath: "images/a.jpg", role: "data", sizeBytes: 1024, sha256: "a".repeat(64), contentType: "image/jpeg", verificationStatus: "verified", managed: true, mediaWidth: 640, mediaHeight: 480 };
    const fileB = { id: "f2", relativePath: "images/b.jpg", role: "data", sizeBytes: 2048, sha256: "b".repeat(64), contentType: "image/jpeg", verificationStatus: "verified", managed: true, mediaWidth: 800, mediaHeight: 600 };
    mocks.files.mockImplementation(async (_ws: string, _id: string, _v: string, cursor = "", _limit = 50, filters?: { q?: string }) => {
      if (filters?.q === "b.jpg") return { items: [fileB], nextCursor: "" };
      if (cursor === "cur-2") return { items: [fileB], nextCursor: "" };
      return { items: [fileA], nextCursor: "cur-2" };
    });

    const { nav } = mount(<AssetDetail assetId="a" />);
    expect(await screen.findByText("images/a.jpg")).toBeVisible();
    expect(screen.getByText("Page 1")).toBeVisible();

    fireEvent.click(screen.getByRole("button", { name: "Next page" }));
    expect(await screen.findByText("images/b.jpg")).toBeVisible();
    expect(screen.queryByText("images/a.jpg")).not.toBeInTheDocument();
    expect(screen.getByText("Page 2")).toBeVisible();

    fireEvent.click(screen.getByRole("button", { name: "Previous page" }));
    expect(await screen.findByText("images/a.jpg")).toBeVisible();
    expect(screen.getByText("Page 1")).toBeVisible();

    fireEvent.change(screen.getByLabelText("Search file paths…"), { target: { value: "b.jpg" } });
    await waitFor(() => {
      expect(mocks.files).toHaveBeenCalledWith("ws", "a", "v", "", 10, expect.objectContaining({ q: "b.jpg" }));
    });
    expect(nav.replace).toHaveBeenCalledWith(expect.stringContaining("file_q=b.jpg"));
    expect(await screen.findByText("images/b.jpg")).toBeVisible();
  });

  it("switches to grid view with 10/page thumbnails and opens the signed-URL preview drawer", async () => {
    const fileA = { id: "f1", relativePath: "images/a.jpg", role: "data", sizeBytes: 1024, sha256: "a".repeat(64), contentType: "image/jpeg", verificationStatus: "verified", managed: true, mediaWidth: 640, mediaHeight: 480 };
    mocks.files.mockResolvedValue({ items: [fileA], nextCursor: "" });
    mocks.mint.mockResolvedValue({ downloadPath: "/api/workspaces/ws/assets/a/versions/v/files/f1/signed-content?sig=preview" });
    const createObj = vi.spyOn(URL, "createObjectURL").mockReturnValue("blob:thumb-f1");
    const revokeObj = vi.spyOn(URL, "revokeObjectURL").mockImplementation(() => {});

    try {
      mount(<AssetDetail assetId="a" />);
      await screen.findByText("images/a.jpg");

      fireEvent.click(screen.getByRole("button", { name: "Grid" }));
      await waitFor(() => {
        expect(mocks.files).toHaveBeenCalledWith("ws", "a", "v", "", 10, {});
        expect(mocks.fetchThumb).toHaveBeenCalledWith("ws", "a", "v", "f1", 256, expect.any(AbortSignal));
      });

      const thumbImg = await screen.findByRole("img", { name: "images/a.jpg" });
      expect(thumbImg).toHaveAttribute("src", "blob:thumb-f1");

      fireEvent.click(thumbImg.closest("button")!);
      await waitFor(() => {
        expect(mocks.mint).toHaveBeenCalledWith("ws", "a", "v", "f1");
      });
      expect(await screen.findByText("640 × 480")).toBeVisible();
      expect(screen.queryByText("a".repeat(64))).not.toBeInTheDocument();
      expect(screen.queryByTitle("a".repeat(64))).not.toBeInTheDocument();
    } finally {
      cleanup();
      expect(revokeObj).toHaveBeenCalledWith("blob:thumb-f1");
      createObj.mockRestore();
      revokeObj.mockRestore();
    }
  });
});

