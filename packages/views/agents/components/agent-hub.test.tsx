import { screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { NavigationProvider } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";
import { AgentHub, AgentListRedirect } from "./agent-hub";

vi.mock("@multica/core/paths", async orig => {
  const real = await orig<typeof import("@multica/core/paths")>();
  return { ...real, useWorkspacePaths: () => real.paths.workspace("lab") };
});
vi.mock("./agents-page", () => ({ AgentsPage: () => <div>agents</div> }));
vi.mock("../../squads/components/squads-page", () => ({ SquadsPage: () => <div>squads</div> }));
vi.mock("../../skills/components/skills-page", () => ({ default: () => <div>skills</div> }));
vi.mock("../../runtimes/components/runtimes-page", () => ({ RuntimesPage: () => <div>runtimes</div> }));

function navigation(pathname: string, query: string) {
  return { pathname, searchParams: new URLSearchParams(query), hash: "",
    push: vi.fn(), back: vi.fn(), replace: vi.fn(), getShareableUrl: (url: string) => url };
}

it.each(["agents", "skills", "squads", "runtimes"])("restores the %s tab from the URL", tab => {
  renderWithI18n(<NavigationProvider value={navigation("/lab/agents", "tab=" + tab)}><AgentHub /></NavigationProvider>);
  expect(screen.getByText(tab)).toBeVisible();
});

it.each(["skills", "squads", "runtimes"] as const)("replaces the old %s list but keeps its query", tab => {
  const nav = navigation("/lab/" + tab, "q=example");
  renderWithI18n(<NavigationProvider value={nav}><AgentListRedirect tab={tab} /></NavigationProvider>);
  expect(nav.replace).toHaveBeenCalledWith("/lab/agents?q=example&tab=" + tab);
});
