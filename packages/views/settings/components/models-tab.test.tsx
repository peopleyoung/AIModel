import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { api } from "@multica/core/api";
import { renderWithI18n } from "../../test/i18n";
import type { WorkspaceModel } from "@multica/core/types/workspace-model";
import { ModelsTab } from "./models-tab";

const state = vi.hoisted(() => ({ role: "owner" }));
vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "ws-1", name: "Acme" }),
}));
vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({ role: state.role }),
}));
vi.mock("@multica/core/api", () => ({
  api: {
    listWorkspaceModelChannels: vi.fn(),
    saveWorkspaceModelChannel: vi.fn(),
    deleteWorkspaceModelChannel: vi.fn(),
    discoverWorkspaceModels: vi.fn(),
    batchCreateWorkspaceModels: vi.fn(),
    listWorkspaceModels: vi.fn(),
    saveWorkspaceModel: vi.fn(),
    deleteWorkspaceModel: vi.fn(),
    testWorkspaceModel: vi.fn(),
  },
}));
const channel = { id: "ch-1", name: "Primary", base_url: "https://example.test/v1", has_api_key: true };
const model: WorkspaceModel = {
  channel_id: channel.id,
  id: "model-1",
  name: "First model",
  base_url: "https://example.test/v1",
  model: "upstream-a",
  purpose: "chat",
  has_api_key: true,
  enabled: true,
  is_default: true,
  capabilities: {
    streaming_tool_calls: true,
    image_input: false,
    json_object: false,
    context_tokens: 32000,
    max_output_tokens: 1000,
    max_tool_argument_bytes: 4096,
    max_tools: 32,
  },
};
function renderModels() {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  return renderWithI18n(
    <QueryClientProvider client={client}>
      <ModelsTab />
    </QueryClientProvider>,
  );
}
beforeEach(() => {
  state.role = "owner";
  vi.mocked(api.listWorkspaceModelChannels).mockResolvedValue([channel]);
  vi.mocked(api.discoverWorkspaceModels).mockResolvedValue({ ok: true, models: ["a", "b"] });
  vi.mocked(api.listWorkspaceModels).mockResolvedValue([model]);
});
afterEach(() => {
  cleanup();
  vi.resetAllMocks();
});

async function expandChannel() {
  const trigger = await screen.findByRole("button", { name: /^Primary/ });
  await userEvent.click(trigger);
  return trigger;
}

describe("ModelsTab", () => {
  it("starts collapsed, summarizes the channel and toggles its models independently of actions", async () => {
    renderModels();
    const trigger = await screen.findByRole("button", { name: /^Primary/ });
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    expect(trigger).toHaveTextContent(channel.base_url);
    expect(within(trigger).getByText("1")).toBeVisible();
    expect(screen.queryByRole("listitem")).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Close" })).not.toBeInTheDocument();
    await userEvent.click(screen.getByRole("button", { name: "Add model" }));
    expect(await screen.findByRole("dialog")).toBeVisible();
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    await userEvent.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("button", { name: "Close" })).not.toBeInTheDocument());
    await userEvent.click(screen.getByRole("button", { name: "Delete channel Primary" }));
    expect(await screen.findByRole("alertdialog")).toBeVisible();
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    await userEvent.keyboard("{Escape}");
    await userEvent.click(trigger);
    expect(screen.getByText(model.name)).toBeVisible();
    await userEvent.click(screen.getByRole("button", { name: "Delete First model" }));
    expect(await screen.findByRole("alertdialog")).toBeVisible();
    expect(trigger).toHaveAttribute("aria-expanded", "true");
    await userEvent.keyboard("{Escape}");
    await userEvent.click(trigger);
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    await waitFor(() => expect(screen.queryByRole("listitem")).not.toBeInTheDocument());
  });

  it("offers an add action in the expanded empty channel", async () => {
    vi.mocked(api.listWorkspaceModels).mockResolvedValue([]);
    renderModels();
    const trigger = await expandChannel();
    expect(within(trigger).getByText("0")).toBeVisible();
    expect(screen.getByText("No models configured.")).toBeVisible();
    const buttons = screen.getAllByRole("button", { name: "Add model" });
    expect(buttons).toHaveLength(2);
    const add = buttons.at(-1);
    if (!add) throw new Error("Missing empty channel action");
    await userEvent.click(add);
    expect(await screen.findByRole("dialog")).toBeVisible();
    expect(trigger).toHaveAttribute("aria-expanded", "true");
  });

  it("tests an embedding model from the model editor and reports its dimensions", async () => {
    vi.mocked(api.testWorkspaceModel).mockResolvedValue({ ok: true, stage: "complete", code: "ok", duration_ms: 10, dimensions: 1536 });
    renderModels();
    await userEvent.click(await screen.findByRole("button", { name: "Add model" }));
    await userEvent.click(await screen.findByRole("button", { name: "Enter model manually" }));
    await userEvent.click(screen.getByRole("combobox", { name: "Model purpose" }));
    await userEvent.click(await screen.findByRole("option", { name: "Embedding" }));
    expect(screen.queryByRole("combobox", { name: "API protocol" })).not.toBeInTheDocument();
    expect(screen.getByLabelText("Use as workspace default")).toBeChecked();
    await userEvent.type(screen.getByLabelText("Model ID"), "embed-v1");
    await userEvent.click(within(screen.getByRole("dialog")).getByRole("button", { name: "Test connection" }));
    expect(await screen.findByText("1536 dimensions (10 ms).")).toBeVisible();
    expect(api.testWorkspaceModel).toHaveBeenCalledWith("ws-1", expect.objectContaining({ purpose: "embedding", model: "embed-v1" }), undefined, expect.any(AbortSignal));
  });

  it("shows runtime and image failures with completed checks", async () => {
    vi.mocked(api.testWorkspaceModel).mockResolvedValue({ ok: false, stage: "image_result", code: "model_image_input_failed", duration_ms: 123, checks: [{ ok: true, stage: "text", code: "ok", duration_ms: 12 }] });
    renderModels();
    await expandChannel();
    const button = await screen.findByRole("button", { name: "Test connection First model" });
    const resultArea = button.closest("li")?.querySelector('[data-slot="model-connection-result"]');
    expect(resultArea).not.toBeInTheDocument();
    await userEvent.click(button);
    expect(await screen.findByRole("alert")).toHaveTextContent("Tool image result: Image verification failed.");
    expect(screen.getByText("Text response: Passed (12 ms).")).toBeVisible();
    expect(button.closest("li")?.querySelector('[data-slot="model-connection-result"]')).toBeVisible();
    expect(screen.getByRole("button", { name: "Edit First model" })).toBeEnabled();
  });
  it("preserves an existing credential when saving and keeps the draft after failure", async () => {
    vi.mocked(api.saveWorkspaceModel)
      .mockRejectedValueOnce(new Error("Save failed; retry"))
      .mockResolvedValueOnce(model);
    renderModels();
    const trigger = await expandChannel();
    await userEvent.click(
      await screen.findByRole("button", { name: "Edit First model" }),
    );
    expect(trigger).toHaveAttribute("aria-expanded", "true");
    expect(screen.queryByLabelText("API key (optional)")).not.toBeInTheDocument();
    const name = screen.getByLabelText("Display name");
    await userEvent.clear(name);
    await userEvent.type(name, "Updated name");
    await userEvent.click(
      screen.getByRole("button", { name: "Save" }),
    );
    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Save failed; retry",
    );
    expect(name).toHaveValue("Updated name");
    const input = vi.mocked(api.saveWorkspaceModel).mock.calls[0]?.[1];
    expect(input).toBeDefined();
    expect(input).not.toHaveProperty("api_key");
    await userEvent.click(
      screen.getByRole("button", { name: "Save" }),
    );
    await waitFor(() =>
      expect(screen.queryByRole("dialog")).not.toBeInTheDocument(),
    );
    expect(api.saveWorkspaceModel).toHaveBeenLastCalledWith(
      "ws-1",
      expect.objectContaining({ name: "Updated name" }),
      "model-1",
    );
  });

  it("saves the selected API protocol without replacing credentials", async () => {
    vi.mocked(api.saveWorkspaceModel).mockResolvedValue(model);
    renderModels();
    await expandChannel();
    await userEvent.click(await screen.findByRole("button", { name: "Edit First model" }));
    await userEvent.click(screen.getByRole("combobox", { name: "API protocol" }));
    await userEvent.click(await screen.findByRole("option", { name: "Responses" }));
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(api.saveWorkspaceModel).toHaveBeenCalledWith("ws-1", expect.objectContaining({ capabilities: expect.objectContaining({ api: "responses" }) }), "model-1"));
    expect(vi.mocked(api.saveWorkspaceModel).mock.calls[0]?.[1]).not.toHaveProperty("api_key");
  });

  it("shows workspace models to members without credential management controls", async () => {
    state.role = "member";
    renderModels();
    await expandChannel();
    expect(await screen.findByText("First model")).toBeVisible();
    expect(
      screen.queryByRole("button", { name: /Edit First model/ }),
    ).not.toBeInTheDocument();
    expect(
      screen.queryByRole("button", { name: /Add model/ }),
    ).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Test connection/ })).not.toBeInTheDocument();
  });

  it("tests a saved model and displays the tool check result without saving", async () => {
    let resolve!: (result: { ok: boolean; stage: "complete"; code: string; duration_ms: number }) => void;
    vi.mocked(api.testWorkspaceModel).mockImplementation(() => new Promise((done) => { resolve = done; }));
    renderModels();
    const trigger = await expandChannel();
    const button = await screen.findByRole("button", { name: "Test connection First model" });
    await userEvent.click(button);
    expect(trigger).toHaveAttribute("aria-expanded", "true");
    expect(button.closest("li")?.querySelector('[data-slot="model-connection-result"]')).toBeVisible();
    expect(button).toBeDisabled();
    expect(button).toHaveAttribute("aria-busy", "true");
    expect(api.testWorkspaceModel).toHaveBeenCalledWith("ws-1", expect.objectContaining({ model: "upstream-a" }), "model-1", expect.any(AbortSignal));
    expect(vi.mocked(api.testWorkspaceModel).mock.calls[0]?.[1]).not.toHaveProperty("api_key");
    await act(async () => resolve({ ok: true, stage: "complete", code: "ok", duration_ms: 123 }));
    expect(await screen.findByText("Runtime compatibility checks passed (123 ms).")).toBeVisible();
    expect(api.saveWorkspaceModel).not.toHaveBeenCalled();
  });

  it("uses draft protocol and channel, cancels stale tests, and never saves", async () => {
    let resolve!: (result: { ok: boolean; stage: "complete"; code: string; duration_ms: number }) => void;
    vi.mocked(api.testWorkspaceModel).mockImplementation(() => new Promise((done) => { resolve = done; }));
    renderModels();
    await expandChannel();
    await userEvent.click(await screen.findByRole("button", { name: "Edit First model" }));
    const dialog = within(screen.getByRole("dialog"));
    await userEvent.click(dialog.getByRole("combobox", { name: "API protocol" }));
    await userEvent.click(await screen.findByRole("option", { name: "Responses" }));
    await userEvent.click(dialog.getByRole("button", { name: "Test connection" }));
    expect(api.testWorkspaceModel).toHaveBeenCalledWith("ws-1", expect.objectContaining({ channel_id: channel.id, capabilities: expect.objectContaining({ api: "responses" }) }), "model-1", expect.any(AbortSignal));
    const signal = vi.mocked(api.testWorkspaceModel).mock.calls[0]?.[3];
    await userEvent.type(dialog.getByLabelText("Model ID"), "-changed");
    expect(signal?.aborted).toBe(true);
    await act(async () => resolve({ ok: true, stage: "complete", code: "ok", duration_ms: 123 }));
    expect(screen.queryByText("Runtime compatibility checks passed (123 ms).")).not.toBeInTheDocument();
    expect(api.saveWorkspaceModel).not.toHaveBeenCalled();
  });

  it("allows a new model to be tested before saving or checking tool support", async () => {
    vi.mocked(api.testWorkspaceModel).mockResolvedValue({ ok: false, stage: "tool_call", code: "model_request_rejected", duration_ms: 45 });
    renderModels();
    await userEvent.click(await screen.findByRole("button", { name: "Add model" }));
    await userEvent.click(await screen.findByRole("button", { name: "Enter model manually" }));
    const dialog = within(screen.getByRole("dialog"));
    await userEvent.type(dialog.getByLabelText("Model ID"), "new-model");
    await userEvent.click(dialog.getByRole("button", { name: "Test connection" }));
    expect(await dialog.findByRole("alert")).toHaveTextContent("Tool call: The API rejected this request.");
    expect(api.testWorkspaceModel).toHaveBeenCalledWith("ws-1", expect.objectContaining({ model: "new-model", capabilities: expect.objectContaining({ streaming_tool_calls: false, context_tokens: 1_000_000, max_output_tokens: 256_000, max_tool_argument_bytes: 65_536, max_tools: 128 }) }), undefined, expect.any(AbortSignal));
    expect(api.saveWorkspaceModel).not.toHaveBeenCalled();
  });

  it("edits a channel without exposing the saved key and clears it explicitly", async () => {
    vi.mocked(api.saveWorkspaceModelChannel).mockResolvedValue(channel);
    renderModels();
    const trigger = await screen.findByRole("button", { name: /^Primary/ });
    await userEvent.click(screen.getByRole("button", { name: "Edit channel Primary" }));
    expect(trigger).toHaveAttribute("aria-expanded", "false");
    expect(screen.getByLabelText("API key (optional)")).toHaveValue("");
    await userEvent.click(screen.getByLabelText("Remove saved key"));
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(api.saveWorkspaceModelChannel).toHaveBeenCalledWith("ws-1", { name: channel.name, base_url: channel.base_url, api_key: "" }, channel.id));
  });

  it("discovers models on channel creation and submits a single batch", async () => {
    vi.mocked(api.saveWorkspaceModelChannel).mockResolvedValue({ ...channel, id: "new" });
    vi.mocked(api.batchCreateWorkspaceModels).mockResolvedValue([model]);
    renderModels();
    await userEvent.click(await screen.findByRole("button", { name: "Add channel" }));
    await userEvent.type(screen.getByLabelText("Channel name"), "New");
    await userEvent.type(screen.getByLabelText("OpenAI-compatible API base URL"), channel.base_url);
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    await userEvent.click(await screen.findByLabelText("a"));
    await userEvent.click(screen.getByLabelText("b"));
    await userEvent.click(screen.getByLabelText("Supports streaming tool calls"));
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    expect(api.discoverWorkspaceModels).toHaveBeenCalledWith("ws-1", "new", expect.any(AbortSignal));
    await waitFor(() => expect(api.batchCreateWorkspaceModels).toHaveBeenCalledWith("ws-1", { channel_id: "new", purpose: "chat", model_ids: ["a", "b"] }));
  });

  it.each([
    ["auth_failed", "Authentication failed"],
    ["network_error", "Cannot reach"],
    ["invalid_response", "invalid list"],
  ] as const)("supports manual addition after %s", async (error_code, message) => {
    vi.mocked(api.discoverWorkspaceModels).mockResolvedValue({ ok: false, error_code });
    vi.mocked(api.saveWorkspaceModel).mockResolvedValue(model);
    renderModels();
    await userEvent.click(await screen.findByRole("button", { name: "Add model" }));
    expect(await screen.findByRole("alert")).toHaveTextContent(message);
    await userEvent.click(screen.getByRole("button", { name: "Enter model manually" }));
    await userEvent.type(screen.getByLabelText("Display name"), "Manual");
    await userEvent.type(screen.getByLabelText("Model ID"), "manual-id");
    await userEvent.click(screen.getByLabelText("Supports streaming tool calls"));
    await userEvent.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(api.saveWorkspaceModel).toHaveBeenCalledWith("ws-1", expect.objectContaining({ channel_id: channel.id, model: "manual-id" }), undefined));
  });

  it("shows a localized request failure without exposing raw errors or retrying", async () => {
    vi.mocked(api.testWorkspaceModel).mockRejectedValue(new Error("private-upstream-detail"));
    renderModels();
    await expandChannel();
    await userEvent.click(await screen.findByRole("button", { name: "Test connection First model" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Connection test failed.");
    expect(screen.queryByText(/private-upstream-detail/)).not.toBeInTheDocument();
    expect(api.testWorkspaceModel).toHaveBeenCalledOnce();
    expect(screen.getByRole("button", { name: "Test connection First model" })).toBeEnabled();
  });

  it("cancels an in-flight test when its editor closes", async () => {
    let resolve!: (result: { ok: boolean; stage: "complete"; code: string; duration_ms: number }) => void;
    vi.mocked(api.testWorkspaceModel).mockImplementation(() => new Promise((done) => { resolve = done; }));
    renderModels();
    await expandChannel();
    await userEvent.click(await screen.findByRole("button", { name: "Edit First model" }));
    const dialog = within(screen.getByRole("dialog"));
    await userEvent.click(dialog.getByRole("button", { name: "Test connection" }));
    const signal = vi.mocked(api.testWorkspaceModel).mock.calls[0]?.[3];
    await userEvent.click(dialog.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    expect(signal?.aborted).toBe(true);
    await act(async () => resolve({ ok: true, stage: "complete", code: "ok", duration_ms: 12 }));
    await userEvent.click(screen.getByRole("button", { name: "Edit First model" }));
    expect(screen.queryByText("Runtime compatibility checks passed (12 ms).")).not.toBeInTheDocument();
  });
});
