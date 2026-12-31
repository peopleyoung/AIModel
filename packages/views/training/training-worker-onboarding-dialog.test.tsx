import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError, setApiInstance } from "@multica/core/api";
import type { ApiClient } from "@multica/core/api/client";
import { trainingKeys } from "@multica/core/api/training-queries";
import { renderWithI18n } from "../test/i18n";
import { TrainingWorkerOnboardingDialog } from "./training-worker-onboarding-dialog";

function onboarding(overrides: Record<string, unknown> = {}) {
  return {
    id: "onboarding-1",
    workspaceId: "workspace-1",
    workerId: null,
    mode: "ssh",
    state: "pending",
    targetHost: "10.0.0.42",
    targetPort: 22,
    nodeName: "",
    labels: {},
    maxParallelJobs: 1,
    hostDataDir: "/srv/aimodel/training",
    currentStep: "",
    steps: [],
    detectedHardware: { gpus: [], orderedIndices: [], availableIndices: [], p2pMatrix: [], hostMemoryBytes: 0, diskFreeBytes: 0, p2pSummary: "", pretrainedCache: [], recentError: "" },
    errorCode: "",
    errorMessage: "",
    bootstrapCodeExpiresAt: null,
    containerLogsTail: "",
    createdAt: "2026-12-25T00:00:00Z",
    updatedAt: "2026-12-25T00:00:00Z",
    finishedAt: "",
    installCommand: undefined,
    ...overrides,
  };
}

function installApi(overrides: Record<string, unknown> = {}) {
  const api = {
    trainingWorkerOnboardingConfig: vi.fn(async () => ({ offlineBundlesAvailable: true, pretrainedWeightsAvailable: true })),
    listTrainingWorkerOnboardings: vi.fn(async () => ({ items: [] })),
    createTrainingWorkerOnboarding: vi.fn(async () => onboarding()),
    getTrainingWorkerOnboarding: vi.fn(async () => onboarding()),
    cancelTrainingWorkerOnboarding: vi.fn(async () => onboarding({ state: "cancelled" })),
    ...overrides,
  };
  setApiInstance(api as unknown as ApiClient);
  return api;
}

function mount(initialOnboardingId?: string, locale: "en" | "zh-Hans" = "en", open = true, onOpenChange = vi.fn()) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 }, mutations: { retry: false, gcTime: 0 } } });
  const result = renderWithI18n(
    <QueryClientProvider client={client}>
      <TrainingWorkerOnboardingDialog wsId="workspace-1" open={open} onOpenChange={onOpenChange} initialOnboardingId={initialOnboardingId} />
    </QueryClientProvider>,
    { locale },
  );
  return { client, onOpenChange, ...result };
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.useRealTimers();
});

describe("TrainingWorkerOnboardingDialog", () => {
  async function fillValidSSHForm(user: ReturnType<typeof userEvent.setup>, targetHost = "10.0.0.42") {
    await user.type(screen.getByRole("textbox", { name: "Target internal IP address" }), targetHost);
    await user.type(screen.getByLabelText("SSH password"), "temporary-secret");
    await user.type(screen.getByRole("textbox", { name: "Node display name (optional)" }), "gpu-node-e2e");
  }

  it.each(["click", "enter"] as const)("submits a valid SSH form through the browser %s flow without navigation", async submitMethod => {
    const user = userEvent.setup();
    const create = vi.fn(async () => onboarding());
    installApi({ createTrainingWorkerOnboarding: create });
    mount();
    const initialURL = window.location.href;
    const submitEvents: SubmitEvent[] = [];
    const captureSubmit = (event: Event) => {
      if (event.target instanceof HTMLFormElement) submitEvents.push(event as SubmitEvent);
    };
    document.addEventListener("submit", captureSubmit);
    try {
      await fillValidSSHForm(user);
      const form = document.querySelector("form");
      expect(form).not.toBeNull();
      expect(form?.nodeName).toBe("FORM");
      expect(form?.elements.namedItem("nodeName")).toBeNull();

      if (submitMethod === "click") {
        await user.click(screen.getByRole("button", { name: "Start onboarding" }));
      } else {
        await user.type(screen.getByLabelText("SSH password"), "{enter}");
      }

      await waitFor(() => expect(create).toHaveBeenCalledTimes(1));
      expect(submitEvents).toHaveLength(1);
      expect(submitEvents[0]?.defaultPrevented).toBe(true);
      expect(window.location.href).toBe(initialURL);
      expect(create).toHaveBeenCalledWith("workspace-1", expect.objectContaining({ mode: "ssh", targetHost: "10.0.0.42", sshPassword: "temporary-secret", nodeName: "gpu-node-e2e" }), expect.any(AbortSignal));
    } finally {
      document.removeEventListener("submit", captureSubmit);
    }
  });

  it.each([
    { address: "8.8.8.8", label: "public IPv4" },
    { address: "fc00::1", label: "IPv6" },
    { address: "010.0.0.1", label: "IPv4 with a leading zero" },
  ])("blocks $label addresses through both real form submit paths", async ({ address }) => {
    for (const submitMethod of ["click", "enter"] as const) {
      const user = userEvent.setup();
      const create = vi.fn(async () => onboarding());
      installApi({ createTrainingWorkerOnboarding: create });
      mount();
      const initialURL = window.location.href;
      await fillValidSSHForm(user, address);

      if (submitMethod === "click") {
        await user.click(screen.getByRole("button", { name: "Start onboarding" }));
      } else {
        await user.type(screen.getByLabelText("SSH password"), "{enter}");
      }

      expect(await screen.findByRole("alert")).toBeVisible();
      expect(create).not.toHaveBeenCalled();
      expect(window.location.href).toBe(initialURL);
      cleanup();
    }
  });

  it("validates the selected credential, loads a local key file, and submits once", async () => {
    const user = userEvent.setup();
    let resolveCreate: () => void = () => {};
    const create = vi.fn(() => new Promise<ReturnType<typeof onboarding>>(resolve => {
      resolveCreate = () => resolve(onboarding());
    }));
    const api = installApi({ createTrainingWorkerOnboarding: create });
    mount();

    await user.click(screen.getByRole("button", { name: "Private key" }));
    await user.type(screen.getByRole("textbox", { name: "Target internal IP address" }), "10.0.0.42");
    expect(screen.getByRole("textbox", { name: "SSH username" })).toHaveValue("ubuntu");
    await user.click(screen.getByRole("button", { name: "Start onboarding" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Choose a private key or load one from a file.");
    expect(create).not.toHaveBeenCalled();

    await user.click(screen.getByRole("button", { name: "Password" }));
    expect(screen.getByLabelText("SSH password")).toBeVisible();
    await user.click(screen.getByRole("button", { name: "Private key" }));
    expect(screen.queryByLabelText("SSH password")).not.toBeInTheDocument();

    const keyFile = new File(["-----BEGIN PRIVATE KEY-----\nlocal-key\n-----END PRIVATE KEY-----"], "id_ed25519", { type: "text/plain" });
    Object.defineProperty(keyFile, "text", { value: async () => "-----BEGIN PRIVATE KEY-----\nlocal-key\n-----END PRIVATE KEY-----" });
    await user.upload(screen.getByLabelText("Load private key file"), keyFile);
    expect(await screen.findByRole("textbox", { name: "Private key text" })).toHaveValue("-----BEGIN PRIVATE KEY-----\nlocal-key\n-----END PRIVATE KEY-----");
    const submit = screen.getByRole("button", { name: "Start onboarding" });
    await user.click(submit);
    expect(submit).toBeDisabled();
    await user.click(submit);
    expect(create).toHaveBeenCalledTimes(1);
    await act(async () => { resolveCreate(); });
    await waitFor(() => expect(screen.getByText("Waiting for the target node")).toBeVisible());
    expect(create).toHaveBeenCalledWith("workspace-1", expect.objectContaining({
      mode: "ssh",
      targetHost: "10.0.0.42",
      targetPort: 22,
      sshUser: "ubuntu",
      sshPrivateKey: expect.stringContaining("local-key"),
    }), expect.any(AbortSignal));
    expect(api.trainingWorkerOnboardingConfig).toHaveBeenCalledWith("workspace-1", expect.anything());
  });

  it("shows a localized actionable error when the server blocks an unsafe target", async () => {
    const user = userEvent.setup();
    const create = vi.fn(async () => { throw new ApiError("target address is not allowed", 400, "Bad Request", { code: "training_onboarding_target_not_allowed" }); });
    installApi({ createTrainingWorkerOnboarding: create });
    mount();
    await user.type(screen.getByRole("textbox", { name: "Target internal IP address" }), "10.0.0.42");
    await user.type(screen.getByLabelText("SSH password"), "temporary-secret");
    await user.click(screen.getByRole("button", { name: "Start onboarding" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Use an allowed internal IP address. Loopback, link-local, metadata, and public IPs are blocked.");
  });

  it("explains that IPv6 is not accepted by the default onboarding form", async () => {
    const user = userEvent.setup();
    const create = vi.fn(async () => onboarding());
    installApi({ createTrainingWorkerOnboarding: create });
    mount();
    await user.type(screen.getByRole("textbox", { name: "Target internal IP address" }), "0fc0::1");
    await user.type(screen.getByLabelText("SSH password"), "temporary-secret");
    await user.click(screen.getByRole("button", { name: "Start onboarding" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Enter an IPv4 address in a private network range. IPv6 is not supported by default.");
    expect(create).not.toHaveBeenCalled();
  });

  it("shows, copies, expires, and replaces the one-time command", async () => {
    const user = userEvent.setup();
    const first = onboarding({ mode: "command", state: "pending", nodeName: "gpu-node-command", labels: { zone: "e2e" }, maxParallelJobs: 3, bootstrapCodeExpiresAt: new Date(Date.now() + 15 * 60_000).toISOString(), installCommand: "curl -fsSL 'https://platform.test/install.sh?code=one-time' | sudo bash" });
    const second = onboarding({ id: "onboarding-2", mode: "command", state: "pending", nodeName: "gpu-node-command", labels: { zone: "e2e" }, maxParallelJobs: 3, bootstrapCodeExpiresAt: new Date(Date.now() + 15 * 60_000).toISOString(), installCommand: "curl -fsSL 'https://platform.test/install.sh?code=second' | sudo bash" });
    const statusView = (value: ReturnType<typeof onboarding>) => {
      const status = { ...value };
      delete status.installCommand;
      return status;
    };
    const create = vi.fn().mockResolvedValueOnce(first).mockResolvedValueOnce(second);
    const cancel = vi.fn(async () => onboarding({ state: "cancelled" }));
    installApi({ createTrainingWorkerOnboarding: create, getTrainingWorkerOnboarding: vi.fn(async (_wsId: string, id: string) => statusView(id === "onboarding-2" ? second : first)), cancelTrainingWorkerOnboarding: cancel });
    const clipboardDescriptor = Object.getOwnPropertyDescriptor(navigator, "clipboard");
    const writeText = vi.fn(async () => undefined);
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText } });
    try {
      const mounted = mount();
      await user.click(screen.getByRole("button", { name: "Command-line setup" }));
      await user.type(screen.getByRole("textbox", { name: "Node display name (optional)" }), "gpu-node-command");
      await user.click(screen.getByRole("button", { name: "Generate install command" }));
      expect(await screen.findByText(/code=one-time/)).toBeVisible();
      expect(mounted.client.getQueryData<{ installCommand?: string }>(trainingKeys.onboarding("workspace-1", "onboarding-1"))?.installCommand).toBeUndefined();
      expect(screen.getByText("Valid for 15 minutes and can be used once. Generate a new command after it expires.")).toBeVisible();
      await user.click(screen.getByRole("button", { name: "Copy command" }));
      expect(writeText).toHaveBeenCalledWith(first.installCommand);
      expect(await screen.findByRole("button", { name: "Copied" })).toBeVisible();
      await act(async () => { await new Promise(resolve => setTimeout(resolve, 2100)); });
      expect(screen.getByRole("button", { name: "Copy command" })).toBeVisible();

      await user.click(screen.getByRole("button", { name: "Generate new command" }));
      expect(cancel).not.toHaveBeenCalled();
      await user.click(screen.getByRole("button", { name: "Replace command" }));
      await waitFor(() => expect(cancel).toHaveBeenCalledWith("workspace-1", "onboarding-1"));
      expect(await screen.findByText(/code=second/)).toBeVisible();
      expect(create).toHaveBeenCalledTimes(2);
      expect(create).toHaveBeenNthCalledWith(2, "workspace-1", expect.objectContaining({ mode: "command", nodeName: "gpu-node-command", labels: { zone: "e2e" }, maxParallelJobs: 3 }), expect.any(AbortSignal));
    } finally {
      if (clipboardDescriptor) Object.defineProperty(navigator, "clipboard", clipboardDescriptor);
      else Reflect.deleteProperty(navigator, "clipboard");
    }
  });

  it("shows only one Close button on the initial form", () => {
    installApi();
    mount();
    expect(screen.getAllByRole("button", { name: "Close" })).toHaveLength(1);
  });

  it("expires a pending command in the UI and stops status polling", async () => {
    vi.useFakeTimers();
    const expiresAt = new Date(Date.now() + 1000).toISOString();
    const get = vi.fn(async () => onboarding({ mode: "command", state: "pending", bootstrapCodeExpiresAt: expiresAt }));
    installApi({ getTrainingWorkerOnboarding: get });
    mount("onboarding-1");

    await act(async () => { await vi.advanceTimersByTimeAsync(1); });
    expect(screen.getByText("This one-time install command is shown only when created and cannot be viewed again in this session.")).toBeVisible();
    expect(screen.getByText("Valid for 15 minutes and can be used once. Generate a new command after it expires.")).toBeVisible();
    expect(screen.getByText(/Expires/)).toBeVisible();
    const callsAtLoad = get.mock.calls.length;
    await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
    expect(screen.getByText("Bootstrap code expired")).toBeVisible();
    expect(screen.getByText("Generate a new command to continue. The expired code can no longer be used.")).toBeVisible();
    expect(get).toHaveBeenCalledTimes(callsAtLoad + 1);
    await act(async () => { await vi.advanceTimersByTimeAsync(60_000); });
    expect(get).toHaveBeenCalledTimes(callsAtLoad + 1);
  });

  it("shows command exchange as installation progress until a real Worker heartbeat is online", async () => {
    vi.useFakeTimers();
    const detail = onboarding({
      mode: "command",
      state: "succeeded",
      workerId: "worker-1",
      detectedHardware: { gpus: [], orderedIndices: [], availableIndices: [], p2pMatrix: [], hostMemoryBytes: 0, diskFreeBytes: 0, p2pSummary: "", pretrainedCache: [], recentError: "" },
      steps: [{ name: "register", state: "succeeded" }],
    });
    const pendingWorker = { id: "worker-1", state: "pending", last_heartbeat_at: null, hardware: { gpus: [] }, gpu_count: 0 };
    const onlineWorker = { ...pendingWorker, state: "active", last_heartbeat_at: new Date().toISOString(), hardware: { gpus: [{ index: 0 }, { index: 1 }] }, gpu_count: 2 };
    const getWorker = vi.fn(async () => getWorker.mock.calls.length === 1 ? pendingWorker : onlineWorker);
    installApi({ getTrainingWorkerOnboarding: vi.fn(async () => detail), getTrainingWorker: getWorker });
    mount("onboarding-1");

    await act(async () => { await vi.advanceTimersByTimeAsync(1); });
    expect(screen.getByText("The bootstrap code was exchanged. The target node is continuing installation and startup, including pulling or loading images and starting the Worker container.")).toBeVisible();
    expect(screen.getByText("Waiting for the Worker to start and send a recent heartbeat.")).toBeVisible();
    expect(screen.getByText("Register worker").parentElement).toHaveTextContent("Complete");
    expect(screen.queryByText(/0 GPUs detected/)).not.toBeInTheDocument();

    await act(async () => { await vi.advanceTimersByTimeAsync(5000); });
    expect(screen.getByText("Worker online · 2 GPUs detected")).toBeVisible();
    expect(getWorker).toHaveBeenCalledTimes(2);

    await act(async () => { await vi.advanceTimersByTimeAsync(65_000); });
    expect(screen.queryByText("Worker online · 2 GPUs detected")).not.toBeInTheDocument();
    expect(screen.getByText("Waiting for the Worker to start and send a recent heartbeat.")).toBeVisible();
    expect(getWorker.mock.calls.length).toBeGreaterThan(2);
  }, 10_000);

  it("recognizes a fresh Worker heartbeat when command exchange completes after 90 seconds", async () => {
    vi.useFakeTimers();
    const openedAt = Date.now();
    const exchangeAt = openedAt + 90_000;
    const pending = onboarding({
      mode: "command",
      state: "pending",
      createdAt: new Date(openedAt).toISOString(),
      bootstrapCodeExpiresAt: new Date(openedAt + 15 * 60_000).toISOString(),
    });
    const succeeded = onboarding({ mode: "command", state: "succeeded", workerId: "worker-delayed" });
    const getOnboarding = vi.fn(async () => Date.now() >= exchangeAt ? succeeded : pending);
    const getWorker = vi.fn(async () => ({
      id: "worker-delayed",
      state: "active",
      last_heartbeat_at: new Date(Date.now()).toISOString(),
      hardware: { gpus: [{ index: 0 }, { index: 1 }] },
      gpu_count: 2,
    }));
    installApi({ getTrainingWorkerOnboarding: getOnboarding, getTrainingWorker: getWorker });
    mount("onboarding-1");

    await act(async () => { await vi.advanceTimersByTimeAsync(1); });
    await act(async () => { await vi.advanceTimersByTimeAsync(90_500); });

    expect(getOnboarding).toHaveBeenCalled();
    expect(getWorker).toHaveBeenCalled();
    expect(screen.getByText("Worker online · 2 GPUs detected")).toBeVisible();
    expect(screen.queryByText("The Worker has not come online yet. Check image loading, container startup, and the node connection to the platform, then refresh its status.")).not.toBeInTheDocument();
  }, 10_000);

  it("stops Worker polling after the installation wait timeout and allows a manual refresh", async () => {
    vi.useFakeTimers();
    const detail = onboarding({ mode: "command", state: "succeeded", workerId: "worker-timeout" });
    const worker = { id: "worker-timeout", state: "pending", last_heartbeat_at: null, hardware: { gpus: [] }, gpu_count: 0 };
    let shouldComeOnline = false;
    const getWorker = vi.fn(async () => shouldComeOnline ? ({
      ...worker,
      state: "active",
      last_heartbeat_at: new Date(Date.now()).toISOString(),
      hardware: { gpus: [{ index: 0 }, { index: 1 }] },
      gpu_count: 2,
    }) : worker);
    installApi({ getTrainingWorkerOnboarding: vi.fn(async () => detail), getTrainingWorker: getWorker });
    mount("onboarding-1");

    await act(async () => { await vi.advanceTimersByTimeAsync(1); });
    for (let elapsed = 0; elapsed < 5 * 60_000; elapsed += 30_000) {
      await act(async () => { await vi.advanceTimersByTimeAsync(30_000); });
    }
    expect(screen.getByText("The Worker has not come online yet. Check image loading, container startup, and the node connection to the platform, then refresh its status.")).toBeVisible();
    expect(screen.getByRole("button", { name: "Refresh Worker status" })).toBeVisible();
    const callsAtTimeout = getWorker.mock.calls.length;
    await act(async () => { await vi.advanceTimersByTimeAsync(15_000); });
    expect(getWorker).toHaveBeenCalledTimes(callsAtTimeout);
    shouldComeOnline = true;
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Refresh Worker status" }));
      await vi.advanceTimersByTimeAsync(1);
    });
    expect(getWorker.mock.calls.length).toBe(callsAtTimeout + 1);
    expect(screen.getByText("Worker online · 2 GPUs detected")).toBeVisible();
    expect(screen.queryByText("The Worker has not come online yet. Check image loading, container startup, and the node connection to the platform, then refresh its status.")).not.toBeInTheDocument();
  }, 10_000);

  it("renders the six SSH steps in order and explains a failed GPU check", async () => {
    const detail = onboarding({
      state: "failed",
      currentStep: "preflight",
      errorCode: "gpu_missing",
      errorMessage: "No GPU was detected.",
      steps: [
        { name: "wait_heartbeat", state: "pending" },
        { name: "prepare_images", state: "pending" },
        { name: "preflight", state: "failed", errorCode: "gpu_missing" },
        { name: "register", state: "pending" },
        { name: "prepare_host", state: "pending" },
        { name: "start_worker", state: "pending" },
        { name: "vendor_check", state: "succeeded" },
      ],
    });
    installApi({ getTrainingWorkerOnboarding: vi.fn(async () => detail) });
    mount("onboarding-1");
    const progress = await screen.findByRole("list", { name: "Connection steps" });
    const items = within(progress).getAllByRole("listitem");
    expect(items.map(item => item.textContent)).toEqual([
      expect.stringContaining("Check host prerequisites"),
      expect.stringContaining("Register worker"),
      expect.stringContaining("Prepare host"),
      expect.stringContaining("Prepare worker images"),
      expect.stringContaining("Start worker"),
      expect.stringContaining("Wait for heartbeat"),
      expect.stringContaining("Unknown step: vendor_check"),
    ]);
    expect(screen.getAllByText("No supported GPU was detected. Check that the NVIDIA driver is installed and visible.")).toHaveLength(2);
    expect(screen.getByText("No GPU was detected.")).toBeVisible();
  });

  it("requires confirmation before cancelling an active onboarding", async () => {
    const user = userEvent.setup();
    let current = onboarding({ state: "running" });
    const cancel = vi.fn(async () => { current = onboarding({ state: "cancelled" }); return current; });
    installApi({ getTrainingWorkerOnboarding: vi.fn(async () => current), cancelTrainingWorkerOnboarding: cancel });
    const mounted = mount("onboarding-1");
    await user.click(await screen.findByRole("button", { name: "Cancel onboarding" }));
    const confirmation = await screen.findByRole("alertdialog", { name: "Confirm cancellation" });
    expect(confirmation).toHaveFocus();
    expect(within(confirmation).getByText("Cancel this onboarding? The current worker setup will be stopped.")).toBeVisible();
    expect(cancel).not.toHaveBeenCalled();
    fireEvent.keyDown(confirmation, { key: "Escape" });
    expect(screen.queryByRole("alertdialog", { name: "Confirm cancellation" })).not.toBeInTheDocument();
    expect(mounted.onOpenChange).not.toHaveBeenCalledWith(false);
    await user.click(screen.getByRole("button", { name: "Cancel onboarding" }));
    await user.click(screen.getByRole("button", { name: "Confirm cancellation" }));
    await waitFor(() => expect(cancel).toHaveBeenCalledWith("workspace-1", "onboarding-1"));
    expect(await screen.findByText("Cancelled")).toBeVisible();
  });

  it("returns failed SSH onboarding to the preserved form and retries with a new onboarding id", async () => {
    const user = userEvent.setup();
    const failed = onboarding({ id: "onboarding-failed", state: "failed", errorCode: "ssh_authentication_failed" });
    const pending = onboarding({ id: "onboarding-retry", state: "pending" });
    const create = vi.fn().mockResolvedValueOnce(failed).mockResolvedValueOnce(pending);
    const get = vi.fn(async (_wsId: string, id: string) => id === "onboarding-retry" ? pending : failed);
    installApi({ createTrainingWorkerOnboarding: create, getTrainingWorkerOnboarding: get });
    const mounted = mount(undefined);

    await user.type(screen.getByRole("textbox", { name: "Target internal IP address" }), "10.0.0.42");
    await user.clear(screen.getByRole("spinbutton", { name: "SSH port" }));
    await user.type(screen.getByRole("spinbutton", { name: "SSH port" }), "2222");
    await user.clear(screen.getByRole("textbox", { name: "SSH username" }));
    await user.type(screen.getByRole("textbox", { name: "SSH username" }), "root");
    await user.type(screen.getByLabelText("SSH password"), "temporary-secret");
    await user.type(screen.getByRole("textbox", { name: "Node display name (optional)" }), "gpu-node");
    await user.click(screen.getByRole("button", { name: "Start onboarding" }));
    await screen.findByRole("button", { name: "Back to edit and retry" });

    await user.click(screen.getByRole("button", { name: "Back to edit and retry" }));
    expect(screen.getByRole("textbox", { name: "Target internal IP address" })).toHaveValue("10.0.0.42");
    expect(screen.getByRole("spinbutton", { name: "SSH port" })).toHaveValue(2222);
    expect(screen.getByRole("textbox", { name: "SSH username" })).toHaveValue("root");
    expect(screen.getByLabelText("SSH password")).toHaveValue("temporary-secret");
    expect(screen.getByRole("textbox", { name: "Node display name (optional)" })).toHaveValue("gpu-node");
    expect(screen.getByText("Credentials are used only during this connection attempt. The platform does not save SSH passwords or private keys. The first connection automatically trusts the target host key (TOFU).")).toBeVisible();

    await user.click(screen.getByRole("button", { name: "Start onboarding" }));
    await waitFor(() => expect(get).toHaveBeenCalledWith("workspace-1", "onboarding-retry", expect.anything()));
    expect(create).toHaveBeenCalledTimes(2);
    expect(create).toHaveBeenLastCalledWith("workspace-1", expect.objectContaining({ targetPort: 2222, sshUser: "root", sshPassword: "temporary-secret", nodeName: "gpu-node" }), expect.any(AbortSignal));
    expect(JSON.stringify(mounted.client.getQueryCache().getAll().map(query => query.state.data))).not.toContain("temporary-secret");
  });

  it("does not create after a replacement session closes while cancellation is pending", async () => {
    const user = userEvent.setup();
    const first = onboarding({ mode: "command", state: "pending", bootstrapCodeExpiresAt: new Date(Date.now() + 15 * 60_000).toISOString(), installCommand: "one-time-command" });
    const create = vi.fn(async () => first);
    let finishCancel: (value: ReturnType<typeof onboarding>) => void = () => {};
    const cancel = vi.fn(() => new Promise<ReturnType<typeof onboarding>>(resolve => { finishCancel = resolve; }));
    const onOpenChange = vi.fn();
    installApi({ createTrainingWorkerOnboarding: create, getTrainingWorkerOnboarding: vi.fn(async () => ({ ...first, installCommand: undefined })), cancelTrainingWorkerOnboarding: cancel });
    const mounted = mount(undefined, "en", true, onOpenChange);
    const tree = (open: boolean) => <QueryClientProvider client={mounted.client}><TrainingWorkerOnboardingDialog wsId="workspace-1" open={open} onOpenChange={onOpenChange} /></QueryClientProvider>;

    await user.click(screen.getByRole("button", { name: "Command-line setup" }));
    await user.click(screen.getByRole("button", { name: "Generate install command" }));
    await screen.findByRole("button", { name: "Generate new command" });
    await user.click(screen.getByRole("button", { name: "Generate new command" }));
    await user.click(screen.getByRole("button", { name: "Replace command" }));
    await waitFor(() => expect(cancel).toHaveBeenCalledTimes(1));

    fireEvent.keyDown(screen.getByRole("alertdialog", { name: "Replace one-time command" }), { key: "Escape" });
    fireEvent.keyDown(screen.getByRole("dialog"), { key: "Escape" });
    expect(onOpenChange).not.toHaveBeenCalledWith(false);
    expect(create).toHaveBeenCalledTimes(1);

    mounted.rerender(tree(false));
    await waitFor(() => expect(screen.queryByRole("dialog")).not.toBeInTheDocument());
    finishCancel(onboarding({ ...first, state: "cancelled" }));
    await act(async () => { await Promise.resolve(); await Promise.resolve(); });
    expect(create).toHaveBeenCalledTimes(1);

    mounted.rerender(tree(true));
    expect(await screen.findByRole("button", { name: "SSH setup" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByRole("textbox", { name: "SSH username" })).toHaveValue("ubuntu");
    expect(screen.queryByText("one-time-command")).not.toBeInTheDocument();
  });

  it("aborts a pending onboarding creation when the dialog unmounts", async () => {
    const user = userEvent.setup();
    let signal: AbortSignal | undefined;
    const create = vi.fn((_wsId: string, _input: unknown, requestSignal?: AbortSignal) => {
      signal = requestSignal;
      return new Promise<ReturnType<typeof onboarding>>(() => undefined);
    });
    installApi({ createTrainingWorkerOnboarding: create });
    const mounted = mount();
    await user.click(screen.getByRole("button", { name: "Command-line setup" }));
    await user.click(screen.getByRole("button", { name: "Generate install command" }));
    await waitFor(() => expect(create).toHaveBeenCalledTimes(1));
    mounted.unmount();
    await waitFor(() => expect(signal?.aborted).toBe(true));
  });

  it("aborts the current status request when the dialog unmounts", async () => {
    let signal: AbortSignal | undefined;
    const get = vi.fn(async (_wsId: string, _id: string, requestSignal?: AbortSignal) => {
      signal = requestSignal;
      return new Promise<ReturnType<typeof onboarding>>(() => undefined);
    });
    installApi({ getTrainingWorkerOnboarding: get });
    const result = mount("onboarding-1");
    await waitFor(() => expect(get).toHaveBeenCalledTimes(1));
    result.unmount();
    await waitFor(() => expect(signal?.aborted).toBe(true));
    expect(get).toHaveBeenCalledTimes(1);
  });

  it("aborts the current status request when the dialog closes", async () => {
    const user = userEvent.setup();
    let signal: AbortSignal | undefined;
    const get = vi.fn(async (_wsId: string, _id: string, requestSignal?: AbortSignal) => {
      signal = requestSignal;
      return new Promise<ReturnType<typeof onboarding>>(() => undefined);
    });
    installApi({ getTrainingWorkerOnboarding: get });
    mount("onboarding-1");
    await waitFor(() => expect(get).toHaveBeenCalledTimes(1));
    await user.click(screen.getByRole("button", { name: "Close" }));
    await waitFor(() => expect(signal?.aborted).toBe(true));
    expect(get).toHaveBeenCalledTimes(1);
  });

  it("renders key onboarding copy in Chinese", () => {
    installApi();
    mount(undefined, "zh-Hans");
    expect(screen.getByRole("heading", { name: "接入训练节点" })).toBeVisible();
    expect(screen.getByRole("button", { name: "SSH 自动接入" })).toBeVisible();
    expect(screen.getByText("凭据仅用于本次接入过程。平台不会保存 SSH 密码或私钥。首次连接会自动信任目标主机密钥（TOFU）。")).toBeVisible();
  });
});
