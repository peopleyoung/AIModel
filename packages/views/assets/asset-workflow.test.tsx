// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import type { ReactNode } from "react";
import { ApiError } from "@multica/core/api";
import {
  emptyAssetMetadata,
  type AssetDetail,
  type AssetLinkedIssueSummary,
  type AssetWorkflowResponse,
} from "@multica/core/assets";
import { NavigationProvider, type NavigationAdapter } from "../navigation";
import { renderWithI18n } from "../test/i18n";
import { AssetCollabIssueDialog } from "./asset-collab-issue-dialog";
import { resolveFlowBucket } from "./asset-flow-board";
import { AssetFormDialog } from "./asset-form";
import { AssetLineageStrip } from "./asset-lineage-strip";
import { deriveAssetReadiness } from "./asset-readiness";
import { AssetTechDrawer } from "./asset-tech-drawer";
import { AssetWorkflowTab } from "./asset-workflow-tab";
import { AssetsPage } from "./assets-page";

const mocks = vi.hoisted(() => ({
  listAssets: vi.fn(),
  listAssetFiles: vi.fn(),
  getAssetFilesSummary: vi.fn(),
  saveAssetVersion: vi.fn(),
  createAssetCollaborationIssue: vi.fn(),
  listAgents: vi.fn(),
  listSquads: vi.fn(),
  listMembers: vi.fn(),
  listProjects: vi.fn(),
  listIssueStatuses: vi.fn(),
  searchIssues: vi.fn(),
}));

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "ws" }));
vi.mock("@multica/core/auth", () => ({
  useAuthStore: Object.assign(
    (selector: (s: { user: { id: string } }) => unknown) => selector({ user: { id: "u" } }),
    { getState: () => ({ user: { id: "u" } }) },
  ),
}));
vi.mock("@multica/core/paths", async (importOriginal) => {
  const original = await importOriginal<typeof import("@multica/core/paths")>();
  return { ...original, useWorkspacePaths: () => original.paths.workspace("ml") };
});
vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: {
    listAssets: mocks.listAssets,
    listAssetFiles: mocks.listAssetFiles,
    getAssetFilesSummary: mocks.getAssetFilesSummary,
    saveAssetVersion: mocks.saveAssetVersion,
    createAssetCollaborationIssue: mocks.createAssetCollaborationIssue,
    listAgents: mocks.listAgents,
    listSquads: mocks.listSquads,
    listMembers: mocks.listMembers,
    listProjects: mocks.listProjects,
    listIssueStatuses: mocks.listIssueStatuses,
    searchIssues: mocks.searchIssues,
    getAssetStorage: vi.fn(async () => ({ enabled: false })),
  },
}));

const baseDetail: AssetDetail = {
  asset: {
    id: "a1",
    workspaceId: "ws",
    kind: "dataset",
    name: "PCB Defects",
    description: "Inspection dataset",
    ownerId: "u",
    projectId: null,
    tags: ["pcb"],
    archivedAt: null,
    createdAt: "2026-12-24T00:00:00Z",
    updatedAt: "2026-12-24T00:00:00Z",
  },
  version: {
    id: "v1",
    workspaceId: "ws",
    assetId: "a1",
    label: "v1",
    revision: 2,
    publicationStatus: "draft",
    verificationStatus: "verified",
    reviewStatus: "pending",
    metadata: { ...emptyAssetMetadata, format: "coco", sampleCount: 100 },
    sourceSummary: "Imported",
    manifestDigest: "sha256-digest-001",
    verifiedAt: "2026-12-24T00:00:00Z",
    createdAt: "2026-12-24T00:00:00Z",
    publishedAt: null,
    filesManaged: true,
  },
  locations: [
    {
      id: "loc-managed-in",
      kind: "issue",
      referenceId: "iss-1",
      node: "",
      path: "",
      description: "input:train",
      availability: "available",
      checkedAt: null,
      sourceReferenceExists: true,
    },
    {
      id: "loc-managed-out",
      kind: "issue",
      referenceId: "iss-2",
      node: "",
      path: "",
      description: "output:annotation",
      availability: "available",
      checkedAt: null,
      sourceReferenceExists: true,
    },
    {
      id: "loc-manual",
      kind: "external",
      referenceId: null,
      node: "nas-01",
      path: "/datasets/pcb",
      description: "Manual NAS path",
      availability: "available",
      checkedAt: null,
      sourceReferenceExists: true,
    },
  ],
  relations: [],
  datasetExport: { available: false, formats: [] },
};

function mount(children: ReactNode, search = "", locale: "en" | "zh-Hans" = "en") {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  const nav: NavigationAdapter = {
    push: vi.fn(),
    replace: vi.fn(),
    back: vi.fn(),
    pathname: "/ml/assets",
    searchParams: new URLSearchParams(search),
    hash: "",
    getShareableUrl: (p) => p,
  };
  renderWithI18n(
    <QueryClientProvider client={client}>
      <NavigationProvider value={nav}>{children}</NavigationProvider>
    </QueryClientProvider>,
    { locale },
  );
  return { client, nav };
}

beforeEach(() => {
  vi.clearAllMocks();
  mocks.listAssetFiles.mockResolvedValue({ items: [], nextCursor: "" });
  mocks.getAssetFilesSummary.mockResolvedValue({
    totalFiles: 12,
    totalBytes: 4096,
    imageFiles: 10,
    annotationFiles: 2,
    byRole: [],
    byVerification: [],
    byContentType: [],
  });
  mocks.listAssets.mockResolvedValue({
    items: [{ asset: baseDetail.asset, version: baseDetail.version, linkedIssueSummary: null }],
    nextCursor: "",
    appliedFilters: {},
  });
  mocks.listAgents.mockResolvedValue([
    { id: "ag-1", name: "Training Agent", archived_at: null },
  ]);
  mocks.listSquads.mockResolvedValue([]);
  mocks.listMembers.mockResolvedValue([{ user_id: "u", name: "Owner", role: "owner" }]);
  mocks.listProjects.mockResolvedValue({ projects: [] });
  mocks.listIssueStatuses.mockResolvedValue({ statuses: [] });
  mocks.searchIssues.mockResolvedValue({ issues: [] });
});

afterEach(() => cleanup());

describe("deriveAssetReadiness (6-level deterministic mapping)", () => {
  it("prioritizes archived over all other statuses", () => {
    expect(
      deriveAssetReadiness(
        { archivedAt: "2026-12-24T00:00:00Z" },
        { publicationStatus: "published", verificationStatus: "failed", reviewStatus: "rejected" },
      ),
    ).toBe("archived");
  });

  it("prioritizes verification_failed over review_rejected and draft", () => {
    expect(
      deriveAssetReadiness(
        { archivedAt: null },
        { publicationStatus: "draft", verificationStatus: "failed", reviewStatus: "rejected" },
      ),
    ).toBe("verification_failed");
  });

  it("returns review_rejected when verification is not failed", () => {
    expect(
      deriveAssetReadiness(
        { archivedAt: null },
        { publicationStatus: "published", verificationStatus: "verified", reviewStatus: "rejected" },
      ),
    ).toBe("review_rejected");
  });

  it("returns draft for draft publicationStatus", () => {
    expect(
      deriveAssetReadiness(
        { archivedAt: null },
        { publicationStatus: "draft", verificationStatus: "pending", reviewStatus: "pending" },
      ),
    ).toBe("draft");
  });

  it("returns approved only when published + verified + approved", () => {
    expect(
      deriveAssetReadiness(
        { archivedAt: null },
        { publicationStatus: "published", verificationStatus: "verified", reviewStatus: "approved" },
      ),
    ).toBe("approved");
  });

  it("returns published for published with pending verification or review", () => {
    expect(
      deriveAssetReadiness(
        { archivedAt: null },
        { publicationStatus: "published", verificationStatus: "verified", reviewStatus: "pending" },
      ),
    ).toBe("published");
  });
});

describe("resolveFlowBucket (built-in 7 statuses + custom statusCategory)", () => {
  const mkSummary = (status: string, statusCategory: string): AssetLinkedIssueSummary => ({
    totalLinkedIssues: 1,
    activeIssueCount: 1,
    primaryIssue: {
      id: "iss-1",
      identifier: "YANG-1",
      title: "Task",
      status,
      statusCategory,
      statusName: status,
      statusColor: "#3b82f6",
      assigneeType: "agent",
      assigneeId: "ag-1",
      assigneeName: "Agent",
      parentIssueId: null,
      parentIdentifier: "",
      stage: null,
      relationRole: "input",
      updatedAt: "2026-12-24T00:00:00Z",
    },
  });

  it("maps null summary to unlinked", () => {
    expect(resolveFlowBucket(null)).toBe("unlinked");
  });

  it("maps built-in 7 statuses deterministically", () => {
    expect(resolveFlowBucket(mkSummary("backlog", "unstarted"))).toBe("unstarted");
    expect(resolveFlowBucket(mkSummary("todo", "unstarted"))).toBe("unstarted");
    expect(resolveFlowBucket(mkSummary("in_progress", "started"))).toBe("in_progress");
    expect(resolveFlowBucket(mkSummary("in_review", "started"))).toBe("in_review");
    expect(resolveFlowBucket(mkSummary("blocked", "started"))).toBe("blocked");
    expect(resolveFlowBucket(mkSummary("done", "done"))).toBe("done");
    expect(resolveFlowBucket(mkSummary("cancelled", "closed"))).toBe("closed");
  });

  it("maps custom workspace statuses by statusCategory", () => {
    expect(resolveFlowBucket(mkSummary("custom_triage", "unstarted"))).toBe("unstarted");
    expect(resolveFlowBucket(mkSummary("custom_training", "started"))).toBe("in_progress");
    expect(resolveFlowBucket(mkSummary("custom_shipped", "done"))).toBe("done");
    expect(resolveFlowBucket(mkSummary("custom_wontfix", "closed"))).toBe("closed");
  });
});

describe("AssetFormDialog B1 managed issue location stripping", () => {
  it("strips managed issue locations on draft edit while preserving manual locations", async () => {
    mocks.saveAssetVersion.mockResolvedValue(baseDetail.version);
    mount(<AssetFormDialog detail={baseDetail} />);
    fireEvent.click(await screen.findByRole("button", { name: "Edit draft" }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByDisplayValue("Manual NAS path")).toBeVisible();
    expect(within(dialog).queryByDisplayValue("input:train")).not.toBeInTheDocument();
    expect(within(dialog).queryByDisplayValue("output:annotation")).not.toBeInTheDocument();

    const saveBtn = within(dialog).getByRole("button", { name: "Save draft" });
    await waitFor(() => expect(saveBtn).toBeEnabled());
    fireEvent.click(saveBtn);
    await waitFor(() => {
      expect(mocks.saveAssetVersion).toHaveBeenCalledWith(
        "ws",
        "a1",
        expect.objectContaining({
          locations: [expect.objectContaining({ kind: "external", description: "Manual NAS path" })],
        }),
        "v1",
      );
    });
  });

  it("strips managed issue locations when creating a new version", async () => {
    mocks.saveAssetVersion.mockResolvedValue({ ...baseDetail.version, id: "v2", label: "v2" });
    mount(<AssetFormDialog detail={baseDetail} newVersion />);
    fireEvent.click(await screen.findByRole("button", { name: "New version" }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.change(within(dialog).getByLabelText("Version"), { target: { value: "v2" } });
    const saveBtn = within(dialog).getByRole("button", { name: "Save draft" });
    await waitFor(() => expect(saveBtn).toBeEnabled());
    fireEvent.click(saveBtn);
    await waitFor(() => {
      expect(mocks.saveAssetVersion).toHaveBeenCalledWith(
        "ws",
        "a1",
        expect.objectContaining({
          label: "v2",
          locations: [expect.objectContaining({ kind: "external", description: "Manual NAS path" })],
        }),
        "",
      );
    });
  });
});

describe("AssetCollabIssueDialog interactions, cache invalidation, and errors", () => {
  it("allows switching assignee back to Unassigned without re-selecting default agent", async () => {
    mount(<AssetCollabIssueDialog asset={baseDetail.asset} version={baseDetail.version} open onOpenChange={vi.fn()} hideTrigger />);
    const dialog = await screen.findByRole("dialog");
    const assigneeSelect = within(dialog).getByLabelText("Assignee") as HTMLSelectElement;

    await waitFor(() => expect(assigneeSelect.value).toBe("agent:ag-1"));
    fireEvent.change(assigneeSelect, { target: { value: "" } });
    expect(assigneeSelect.value).toBe("");
    // Switching template should not re-trigger default agent override.
    fireEvent.click(within(dialog).getByRole("button", { name: "GPU model training" }));
    expect(assigneeSelect.value).toBe("");
    expect(within(dialog).getByRole("note")).toHaveTextContent(/not approved yet/i);
  });

  it("validates stage >= 1 and invalidates both assetKeys and issueKeys on success", async () => {
    mocks.createAssetCollaborationIssue.mockResolvedValue({
      issue: { id: "iss-99", identifier: "YANG-99", title: "Train", status: "todo", priority: "medium", assigneeType: "agent", assigneeId: "ag-1", parentIssueId: null, stage: null, createdAt: "", updatedAt: "" },
      location: { id: "loc-1", kind: "issue", referenceId: "iss-99", assetId: "a1", versionId: "v1", availability: "available", description: "input:process" },
      enqueuedTaskId: "task-1",
    });

    const { client } = mount(
      <AssetCollabIssueDialog asset={baseDetail.asset} version={baseDetail.version} open onOpenChange={vi.fn()} hideTrigger />,
    );
    const invalidateSpy = vi.spyOn(client, "invalidateQueries");
    const dialog = await screen.findByRole("dialog");

    fireEvent.click(within(dialog).getByRole("checkbox"));
    const stageInput = within(dialog).getByLabelText("Stage (>= 1)");
    fireEvent.change(stageInput, { target: { value: "0" } });
    fireEvent.submit(dialog.querySelector("form")!);
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(/positive integer/i);

    fireEvent.change(stageInput, { target: { value: "2" } });
    fireEvent.submit(dialog.querySelector("form")!);
    await waitFor(() => {
      expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ["assets", "ws"] });
      expect(invalidateSpy).toHaveBeenCalledWith({ queryKey: ["issues", "ws"] });
    });
  });

  it("renders precise error messages for 400, 402, and 409 responses", async () => {
    mocks.createAssetCollaborationIssue
      .mockRejectedValueOnce(new ApiError("terminal status", 400, "Bad Request"))
      .mockRejectedValueOnce(new ApiError("issue_limit_reached", 402, "Payment Required"))
      .mockRejectedValueOnce(new ApiError("cannot create collaboration issue for an archived asset", 409, "Conflict"));

    mount(
      <AssetCollabIssueDialog asset={baseDetail.asset} version={baseDetail.version} open onOpenChange={vi.fn()} hideTrigger />,
    );
    const dialog = await screen.findByRole("dialog");
    const submitBtn = within(dialog).getByRole("button", { name: "Create issue" });

    fireEvent.click(submitBtn);
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(/Invalid parameters/i);

    fireEvent.click(submitBtn);
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(/quota limit reached/i);

    fireEvent.click(submitBtn);
    expect(await within(dialog).findByRole("alert")).toHaveTextContent(/archived/i);
  });
});

describe("AssetsPage legacy advanced URL params and controlled reset", () => {
  it("auto-expands more filters for legacy URL params and clears inputs on reset without re-writing on blur", async () => {
    const { nav } = mount(<AssetsPage />, "kind=dataset&format=yolo&review=approved");
    const morePanel = await screen.findByTestId("asset-more-filters");
    const formatInput = within(morePanel).getByLabelText("Format") as HTMLInputElement;
    expect(formatInput.value).toBe("yolo");

    fireEvent.click(screen.getByRole("button", { name: "Reset" }));
    expect(nav.push).toHaveBeenCalledWith("/ml/assets");
    expect(formatInput.value).toBe("");

    (nav.push as ReturnType<typeof vi.fn>).mockClear();
    fireEvent.blur(formatInput);
    expect(nav.push).not.toHaveBeenCalledWith(expect.stringContaining("format=yolo"));
  });
});

describe("AssetLineageStrip, AssetTechDrawer, and AssetWorkflowTab", () => {
  it("renders lineage truncation badges and clickable node/issue links", () => {
    mount(
      <AssetLineageStrip
        lineage={{
          maxDepth: 3,
          truncatedUpstream: true,
          truncatedDownstream: true,
          nodes: [
            { assetId: "a0", versionId: "v0", assetName: "Raw Frames", versionLabel: "v1", kind: "dataset", nodeKind: "asset_version", readiness: "published", isCurrent: false, depth: -1 },
            { assetId: "a1", versionId: "v1", assetName: "PCB Defects", versionLabel: "v2", kind: "dataset", nodeKind: "asset_version", readiness: "approved", isCurrent: true, depth: 0 },
          ],
          edges: [
            { sourceVersionId: "v0", targetVersionId: "v1", relationKind: "derived_from", actionKind: "annotation", issueId: "iss-10", issueIdentifier: "YANG-10", issueStatus: "done", issueStatusCategory: "done" },
          ],
        }}
      />,
    );
    expect(screen.getByText("More upstream versions")).toBeVisible();
    expect(screen.getByText("More downstream versions")).toBeVisible();
    expect(screen.getByRole("link", { name: "YANG-10" })).toHaveAttribute("href", "/ml/issues/iss-10");
    expect(screen.getByRole("link", { name: /Raw Frames/ })).toHaveAttribute("href", "/ml/assets/a0?version=v0");
  });

  it("renders raw governance statuses and manifest digest inside AssetTechDrawer", async () => {
    mount(
      <AssetTechDrawer
        open
        onOpenChange={vi.fn()}
        detail={baseDetail}
        ownerName="Owner"
        versions={[baseDetail.version]}
        hasMoreVersions={false}
        loadingMoreVersions={false}
        onLoadMoreVersions={vi.fn()}
        evaluations={[]}
      />,
    );
    expect(await screen.findByText("sha256-digest-001")).toBeVisible();
    expect(screen.getByText(/Publication: Draft/)).toBeVisible();
    expect(screen.getByText(/Content verification: Verified/)).toBeVisible();
  });

  it("renders localized stage badge without hardcoded English 'Stage' in zh-Hans", () => {
    const workflow: AssetWorkflowResponse = {
      assetId: "a1",
      versionId: "v1",
      lineage: { maxDepth: 3, truncatedUpstream: false, truncatedDownstream: false, nodes: [], edges: [] },
      linkedIssues: [
        {
          id: "iss-2",
          identifier: "YANG-2",
          title: "训练任务",
          status: "in_progress",
          statusCategory: "started",
          statusName: "进行中",
          statusColor: "#f59e0b",
          assigneeType: "agent",
          assigneeId: "ag-1",
          assigneeName: "训练智能体",
          parentIssueId: "iss-1",
          parentIdentifier: "YANG-1",
          stage: 2,
          relationRole: "input",
          updatedAt: "2026-12-24T00:00:00Z",
          sources: ["asset_location"],
          outputAssets: [],
        },
      ],
      activities: [],
      latestEvaluation: null,
      evaluations: [],
    };
    mount(
      <AssetWorkflowTab
        workflow={workflow}
        isPending={false}
        isError={false}
        onRetry={vi.fn()}
        onStartCollaboration={vi.fn()}
      />,
      "",
      "zh-Hans",
    );
    expect(screen.getByText(/阶段 2/)).toBeVisible();
    expect(screen.queryByText(/Stage 2/)).not.toBeInTheDocument();
  });
});
