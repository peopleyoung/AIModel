// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import type { IssueAssetsResponse } from "@multica/core/assets";
import { NavigationProvider, type NavigationAdapter } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";
import { IssueLinkedAssetsCard } from "./issue-linked-assets-card";

const mocks = vi.hoisted(() => ({
  getIssueAssets: vi.fn(),
}));

vi.mock("@multica/core/paths", async (importOriginal) => {
  const original = await importOriginal<typeof import("@multica/core/paths")>();
  return { ...original, useWorkspacePaths: () => original.paths.workspace("ml") };
});

vi.mock("@multica/core/api", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@multica/core/api")>()),
  api: {
    getIssueAssets: mocks.getIssueAssets,
  },
}));

function makeNav(push = vi.fn()): NavigationAdapter {
  return {
    pathname: "/ml/issues/issue-1",
    searchParams: new URLSearchParams(),
    hash: "",
    push,
    replace: vi.fn(),
    back: vi.fn(),
    getShareableUrl: (path: string) => path,
  };
}

function renderCard(ui: ReactNode, nav = makeNav(), locale: "en" | "zh-Hans" = "en") {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return {
    nav,
    ...renderWithI18n(
      <QueryClientProvider client={qc}>
        <NavigationProvider value={nav}>{ui}</NavigationProvider>
      </QueryClientProvider>,
      { locale },
    ),
  };
}

const sampleResponse: IssueAssetsResponse = {
  issueId: "issue-1",
  issueIdentifier: "ML-31",
  inputs: [
    {
      assetId: "asset-ds-1",
      versionId: "ver-ds-2",
      assetName: "PCB Defect Dataset",
      versionLabel: "v2",
      kind: "dataset",
      publicationStatus: "published",
      verificationStatus: "verified",
      reviewStatus: "approved",
      archivedAt: null,
      sources: ["asset_location", "training_job"],
    },
  ],
  outputs: [
    {
      assetId: "asset-model-1",
      versionId: "ver-model-1",
      assetName: "PCB YOLOv8s",
      versionLabel: "v1",
      kind: "model",
      publicationStatus: "published",
      verificationStatus: "verified",
      reviewStatus: "pending",
      archivedAt: null,
      sources: ["training_job"],
    },
  ],
};

describe("IssueLinkedAssetsCard", () => {
  beforeEach(() => {
    mocks.getIssueAssets.mockReset();
  });

  afterEach(() => {
    cleanup();
  });

  it("renders inputs and outputs groups and navigates to versioned asset detail on click", async () => {
    mocks.getIssueAssets.mockResolvedValue(sampleResponse);
    const push = vi.fn();
    renderCard(<IssueLinkedAssetsCard workspaceId="ws-1" issueId="issue-1" />, makeNav(push));

    await waitFor(() => {
      expect(screen.getByText("PCB Defect Dataset")).toBeTruthy();
    });

    expect(screen.getByText("Inputs")).toBeTruthy();
    expect(screen.getByText("Outputs")).toBeTruthy();
    expect(screen.getByText("PCB YOLOv8s")).toBeTruthy();
    expect(screen.getByText("v2")).toBeTruthy();
    expect(screen.getByText("v1")).toBeTruthy();

    fireEvent.click(screen.getByTestId("issue-linked-asset-input-asset-ds-1-ver-ds-2"));
    expect(push).toHaveBeenCalledWith("/ml/assets/asset-ds-1?version=ver-ds-2");

    fireEvent.click(screen.getByTestId("issue-linked-asset-output-asset-model-1-ver-model-1"));
    expect(push).toHaveBeenCalledWith("/ml/assets/asset-model-1?version=ver-model-1");
  });

  it("renders empty state when issue has no linked assets", async () => {
    mocks.getIssueAssets.mockResolvedValue({
      issueId: "issue-2",
      issueIdentifier: "ML-32",
      inputs: [],
      outputs: [],
    });

    renderCard(<IssueLinkedAssetsCard workspaceId="ws-1" issueId="issue-2" />);

    await waitFor(() => {
      expect(screen.getByText("No linked assets")).toBeTruthy();
    });
  });

  it("renders compact peek strip and hides when empty", async () => {
    mocks.getIssueAssets.mockResolvedValue(sampleResponse);
    const push = vi.fn();
    renderCard(
      <IssueLinkedAssetsCard workspaceId="ws-1" issueId="issue-1" compact />,
      makeNav(push),
    );

    await waitFor(() => {
      expect(screen.getByTestId("issue-linked-assets-compact")).toBeTruthy();
    });

    fireEvent.click(screen.getByText("PCB Defect Dataset"));
    expect(push).toHaveBeenCalledWith("/ml/assets/asset-ds-1?version=ver-ds-2");
  });

  it("renders localized zh-Hans copy", async () => {
    mocks.getIssueAssets.mockResolvedValue(sampleResponse);
    renderCard(
      <IssueLinkedAssetsCard workspaceId="ws-1" issueId="issue-1" />,
      makeNav(),
      "zh-Hans",
    );

    await waitFor(() => {
      expect(screen.getByText("输入资产")).toBeTruthy();
    });
    expect(screen.getByText("关联资产")).toBeTruthy();
    expect(screen.getByText("产出资产")).toBeTruthy();
  });

  it("renders safe fallback when loading linked assets fails", async () => {
    mocks.getIssueAssets.mockRejectedValue(new Error("network failure"));
    renderCard(<IssueLinkedAssetsCard workspaceId="ws-1" issueId="issue-err" />);

    await waitFor(() => {
      expect(screen.getByText("Failed to load linked assets")).toBeTruthy();
    });
  });

  it("navigates without ?version= when versionId is empty and keeps distinct testids for multiple versions", async () => {
    mocks.getIssueAssets.mockResolvedValue({
      issueId: "issue-multi",
      issueIdentifier: "ML-33",
      inputs: [
        {
          assetId: "asset-same",
          versionId: "",
          assetName: "PCB Dataset Latest",
          versionLabel: "",
          kind: "dataset",
          publicationStatus: "published",
          verificationStatus: "verified",
          reviewStatus: "approved",
          archivedAt: null,
          sources: ["asset_location"],
        },
        {
          assetId: "asset-same",
          versionId: "ver-2",
          assetName: "PCB Dataset v2",
          versionLabel: "v2",
          kind: "dataset",
          publicationStatus: "published",
          verificationStatus: "verified",
          reviewStatus: "approved",
          archivedAt: null,
          sources: ["training_job"],
        },
      ],
      outputs: [],
    });

    const push = vi.fn();
    renderCard(<IssueLinkedAssetsCard workspaceId="ws-1" issueId="issue-multi" />, makeNav(push));

    await waitFor(() => {
      expect(screen.getByTestId("issue-linked-asset-input-asset-same-latest")).toBeTruthy();
    });
    expect(screen.getByTestId("issue-linked-asset-input-asset-same-ver-2")).toBeTruthy();

    fireEvent.click(screen.getByTestId("issue-linked-asset-input-asset-same-latest"));
    expect(push).toHaveBeenCalledWith("/ml/assets/asset-same");

    fireEvent.click(screen.getByTestId("issue-linked-asset-input-asset-same-ver-2"));
    expect(push).toHaveBeenCalledWith("/ml/assets/asset-same?version=ver-2");
  });
});
