import { fireEvent, screen, within } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

import { SidebarProvider, useSidebar } from "@multica/ui/components/ui/sidebar";
import { renderWithI18n } from "../../test/i18n";

const stub = vi.hoisted(() => (name: string) => () => ({
  [name]: () => <div>{name}</div>,
}));
vi.mock("./account-tab", stub("AccountTab"));
vi.mock("./workspace-tab", stub("WorkspaceTab"));
vi.mock("./members-tab", stub("MembersTab"));
vi.mock("./notifications-tab", stub("NotificationsTab"));
vi.mock("./labels-tab", stub("LabelsTab"));
vi.mock("./issue-statuses-tab", stub("IssueStatusesTab"));
vi.mock("./properties-tab", stub("PropertiesTab"));
vi.mock("./mcp-tab", stub("McpTab"));
vi.mock("./models-tab", stub("ModelsTab"));
vi.mock("./wakeups-tab", stub("WakeupsTab"));

const shell = vi.hoisted(() => ({
  role: "owner" as "owner" | "admin" | "member",
}));

vi.mock("@multica/core/paths", () => ({
  useCurrentWorkspace: () => ({ id: "ws-1", name: "Acme" }),
}));
vi.mock("@multica/core/workspace/avatar-url", () => ({
  resolvePublicFileUrl: (url: string | null | undefined) => url ?? null,
}));
vi.mock("@multica/core/permissions", () => ({
  useCurrentMember: () => ({ role: shell.role, isLoading: false }),
}));
vi.mock("@multica/core/auth", () => {
  const state = { user: { id: "user-1", name: "Ada Lovelace", avatar_url: null } };
  const useAuthStore = Object.assign(
    (selector?: (s: typeof state) => unknown) =>
      selector ? selector(state) : state,
    { getState: () => state },
  );
  return { useAuthStore };
});

const replace = vi.fn();
const push = vi.fn();
const navigationState = { search: "" };
vi.mock("../../navigation/context", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../navigation/context")>()),
  useNavigation: () => ({
    searchParams: new URLSearchParams(navigationState.search),
    hash: "",
    pathname: "/acme/settings",
    replace,
    push,
  }),
}));

const layout = { compact: true };
vi.mock("@multica/ui/hooks/use-mobile", () => ({
  useIsMobile: () => layout.compact,
  useIsCompact: () => layout.compact,
}));

import { SettingsPage } from "./settings-page";

function NavStateProbe() {
  const { openMobile } = useSidebar();
  return <div data-testid="nav-open">{String(openMobile)}</div>;
}

function trigger() {
  return screen.getByRole("button", { name: "Toggle left sidebar" });
}

function nav() {
  return screen.getByRole("navigation", { name: "Settings" });
}

beforeEach(() => {
  layout.compact = true;
  navigationState.search = "";
  shell.role = "owner";
  replace.mockClear();
  push.mockClear();
});

describe("SettingsPage nav trigger", () => {
  it("opens the nav from settings at compact widths", () => {
    renderWithI18n(
      <SidebarProvider>
        <NavStateProbe />
        <SettingsPage />
      </SidebarProvider>,
    );

    expect(screen.getByTestId("nav-open").textContent).toBe("false");
    fireEvent.click(trigger());
    expect(screen.getByTestId("nav-open").textContent).toBe("true");
  });

  it("hides the trigger only where the nav is a permanent column", () => {
    renderWithI18n(
      <SidebarProvider>
        <SettingsPage />
      </SidebarProvider>,
    );

    expect(trigger().className).toContain("xl:hidden");
  });

  it("still renders standalone, without a sidebar around it", () => {
    renderWithI18n(<SettingsPage />);

    expect(
      screen.queryByRole("button", { name: "Toggle left sidebar" }),
    ).not.toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Settings" })).toBeInTheDocument();
  });
});

describe("SettingsPage streamlined information architecture", () => {
  it("groups core personal and workspace pages while hiding non-core clutter", () => {
    renderWithI18n(<SettingsPage />);
    const personal = within(nav()).getByRole("region", { name: /Personal/ });
    expect(within(personal).getByRole("link", { name: "Profile" })).toBeInTheDocument();
    expect(within(personal).getByRole("link", { name: "Notifications" })).toBeInTheDocument();
    expect(within(personal).queryByRole("link", { name: "Preferences" })).toBeNull();
    expect(within(personal).queryByRole("link", { name: "API Tokens" })).toBeNull();
    expect(within(personal).queryByRole("link", { name: "Keyboard Shortcuts" })).toBeNull();

    const workspace = within(nav()).getByRole("region", { name: /Acme/ });
    expect(within(workspace).getByRole("link", { name: "General" })).toBeInTheDocument();
    expect(within(workspace).getByRole("link", { name: "Members" })).toBeInTheDocument();
    expect(within(workspace).getByRole("link", { name: "Models" })).toBeInTheDocument();

    const issues = within(workspace).getByRole("group", { name: "Issues & workflow" });
    expect(within(issues).getByRole("link", { name: "Issue Statuses" })).toBeInTheDocument();
    expect(within(issues).getByRole("link", { name: "Wakeups" })).toBeInTheDocument();
    expect(within(issues).getByRole("link", { name: "Labels" })).toBeInTheDocument();
    expect(within(issues).getByRole("link", { name: "Properties" })).toBeInTheDocument();
    expect(within(issues).queryByRole("link", { name: "Quick Actions" })).toBeNull();

    const connections = within(workspace).getByRole("group", {
      name: "Connections & extensions",
    });
    expect(within(connections).getByRole("link", { name: "MCP servers" })).toBeInTheDocument();
    expect(within(connections).queryByRole("link", { name: "Code" })).toBeNull();
    expect(within(connections).queryByRole("link", { name: "Messaging" })).toBeNull();
    expect(within(connections).queryByRole("link", { name: "Plugins" })).toBeNull();
  });

  it("redirects legacy preferences and billing URLs to profile and workspace general", () => {
    navigationState.search = "tab=preferences";
    const first = renderWithI18n(<SettingsPage />);
    expect(screen.getByText("AccountTab")).toBeInTheDocument();
    first.unmount();

    navigationState.search = "tab=billing";
    renderWithI18n(<SettingsPage />);
    expect(screen.getByText("WorkspaceTab")).toBeInTheDocument();
  });

  it("marks pages a member can only view", () => {
    shell.role = "member";
    renderWithI18n(<SettingsPage />);
    const general = screen.getByRole("link", { name: /^General/ });
    expect(
      within(general).getByLabelText("Only owners and admins can change this"),
    ).toBeInTheDocument();
    const labels = screen.getByRole("link", { name: "Labels" });
    expect(within(labels).queryByLabelText(/Only owners/)).toBeNull();
  });

  it("places platform settings in a device group", () => {
    renderWithI18n(
      <SettingsPage
        extraDeviceTabs={[
          {
            value: "updates",
            label: "Updates",
            icon: () => null,
            content: <div>Device updates</div>,
          },
        ]}
      />,
    );
    const device = screen.getByRole("region", { name: "This device" });
    expect(within(device).getByRole("link", { name: "Updates" })).toBeInTheDocument();
  });

  it("navigates from the compact selector and clears the old detail", () => {
    navigationState.search = "tab=workspace&section=name&keep=1";
    renderWithI18n(<SettingsPage />);
    fireEvent.change(
      screen.getByRole("combobox", { name: "Go to settings page" }),
      { target: { value: "mcp" } },
    );
    expect(push).toHaveBeenCalledWith("/acme/settings?tab=mcp&keep=1");
  });
});

describe("SettingsPage search", () => {
  it("finds merged personal preferences under Profile and opens the chosen anchor", () => {
    renderWithI18n(<SettingsPage />);
    const input = screen.getByRole("searchbox", { name: "Search settings" });

    fireEvent.change(input, { target: { value: "time zone" } });

    const results = screen.getByRole("listbox", { name: "Search settings" });
    const option = within(results).getByRole("option", { name: /Time zone/ });
    expect(option).toHaveTextContent("Personal › Profile");

    fireEvent.click(option);
    expect(push).toHaveBeenCalledWith(
      "/acme/settings?tab=profile&section=timezone",
    );
  });

  it("opens the highlighted result from the keyboard and clears on Escape", () => {
    renderWithI18n(<SettingsPage />);
    const input = screen.getByRole("searchbox", { name: "Search settings" });

    fireEvent.change(input, { target: { value: "mcp" } });
    fireEvent.keyDown(input, { key: "Enter" });
    expect(push).toHaveBeenCalledWith("/acme/settings?tab=mcp");

    fireEvent.keyDown(input, { key: "Escape" });
    expect(input).toHaveValue("");
    expect(screen.queryByRole("listbox")).toBeNull();
  });

  it("does not offer hidden pages in search", () => {
    renderWithI18n(<SettingsPage />);
    fireEvent.change(
      screen.getByRole("searchbox", { name: "Search settings" }),
      { target: { value: "plugins" } },
    );
    expect(screen.getByText("No matching settings")).toBeInTheDocument();
  });
});
