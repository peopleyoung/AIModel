import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, screen, waitFor } from "@testing-library/react";
import { setApiInstance } from "@multica/core/api";
import { trainingKeys } from "@multica/core/api/training-queries";
import type { ApiClient } from "@multica/core/api/client";
import { TrainingJobSchema, defaultTrainingRecipe } from "@multica/core/api/training-schemas";
import { afterEach, describe, expect, it, vi } from "vitest";
import { renderWithI18n } from "../test/i18n";
import { safeReportUrl, TrainingPage } from "./training-page";

vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "workspace-1" }));
vi.mock("@multica/core/paths", () => ({ useWorkspacePaths: () => ({ training: () => "/training", settings: () => "/settings", chat: () => "/chat", trainingJob: (id: string) => `/training/${id}`, assetDetail: (assetId: string, versionId: string) => `/assets/${assetId}?version=${versionId}` }) }));
vi.mock("../layout/collection-page", () => ({ CollectionPageHeader: () => null }));
vi.mock("../navigation", () => ({ AppLink: ({ children, href }: { children: React.ReactNode; href: string }) => <a href={href}>{children}</a>, useNavigation: () => ({ push: vi.fn(), pathname: "/training", searchParams: new URLSearchParams(), hash: "" }) }));

const jobId = "00000000-0000-4000-8000-000000000031";
const job = TrainingJobSchema.parse({ id: jobId, workspace_id: "workspace-1", version: 5, status: "running", title: "Validation run", recipe: defaultTrainingRecipe("00000000-0000-4000-8000-000000000032"), dataset_name: "Dataset", dataset_version_id: "00000000-0000-4000-8000-000000000032" });

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe("TrainingPage", () => {
  it("renders metric curves and displays log payload as plain text", async () => {
    const attackText = '<img src=x onerror="window.__trainingLogAttack = true">';
    setApiInstance({
      listTrainingJobs: vi.fn(async () => ({ items: [job], next_cursor: "" })),
      listTrainingWorkers: vi.fn(async () => ({ items: [] })),
      getTrainingJob: vi.fn(async () => job),
      trainingMetrics: vi.fn(async () => ({ items: [
        { id: "metric-1", job_id: jobId, workspace_id: "workspace-1", sequence: 1, epoch: 1, step: 1, split: "train", metric_name: "train/loss", metric_value: 1.2, unit: "", recorded_at: "2026-12-23T00:00:00Z" },
        { id: "metric-2", job_id: jobId, workspace_id: "workspace-1", sequence: 2, epoch: 2, step: 2, split: "train", metric_name: "train/loss", metric_value: 0.8, unit: "", recorded_at: "2026-12-23T00:00:01Z" },
      ], next_seq: 2 })),
      trainingLogs: vi.fn(async () => ({ items: [{ id: "log-1", job_id: jobId, workspace_id: "workspace-1", sequence: 1, level: "info", stage: "training", message: attackText, recorded_at: "2026-12-23T00:00:00Z" }], next_seq: 1 })),
    } as unknown as ApiClient);
    const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
    const view = renderWithI18n(<QueryClientProvider client={client}><TrainingPage jobId={jobId} /></QueryClientProvider>);

    await waitFor(() => expect(screen.getByRole("img", { name: "train/loss" })).toBeVisible());
    fireEvent.click(screen.getByRole("tab", { name: "Logs" }));
    await waitFor(() => expect(screen.getByText(new RegExp(attackText.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")))).toBeVisible());
    expect(view.container.querySelector("pre img")).toBeNull();
    expect(view.container.querySelector("pre")?.textContent).toContain(attackText);
  });

  it("accepts only safe report URL schemes and single-slash local paths", () => {
    expect(safeReportUrl("/reports/training.json")).toBe("/reports/training.json");
    expect(safeReportUrl("https://example.test/report")).toBe("https://example.test/report");
    expect(safeReportUrl("http://example.test/report")).toBe("http://example.test/report");
    expect(safeReportUrl("//example.test/report")).toBe("");
    expect(safeReportUrl("javascript:alert(1)")).toBe("");
    expect(safeReportUrl("data:text/html,<script>alert(1)</script>")).toBe("");
    expect(safeReportUrl("vbscript:msgbox(1)")).toBe("");
    expect(safeReportUrl({ url: "https://example.test" })).toBe("");
  });

  it("stops metrics, logs, and worker polling for terminal jobs", async () => {
    const terminalJob = TrainingJobSchema.parse({
      ...job,
      status: "succeeded",
      result: { report: { report_url: "javascript:alert(1)" } },
    });
    setApiInstance({
      listTrainingJobs: vi.fn(async () => ({ items: [], next_cursor: "" })),
      listTrainingWorkers: vi.fn(async () => ({ items: [] })),
      getTrainingJob: vi.fn(async () => terminalJob),
      trainingMetrics: vi.fn(async () => ({ items: [], next_seq: 0 })),
      trainingLogs: vi.fn(async () => ({ items: [], next_seq: 0 })),
    } as unknown as ApiClient);
    const client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
    renderWithI18n(<QueryClientProvider client={client}><TrainingPage jobId={jobId} /></QueryClientProvider>);

    await waitFor(() => expect(screen.getByText("Succeeded")).toBeVisible());
    fireEvent.click(screen.getByRole("tab", { name: "Artifacts & recipe" }));
    expect(screen.queryByRole("link", { name: "View report" })).not.toBeInTheDocument();
    expect(client.getQueryCache().find({ queryKey: trainingKeys.workers("workspace-1") })?.options).toHaveProperty("refetchInterval", false);
    expect(client.getQueryCache().find({ queryKey: trainingKeys.sequence("workspace-1", jobId, "metrics") })?.options).toHaveProperty("refetchInterval", false);
    expect(client.getQueryCache().find({ queryKey: trainingKeys.sequence("workspace-1", jobId, "logs") })?.options).toHaveProperty("refetchInterval", false);
  });
});
