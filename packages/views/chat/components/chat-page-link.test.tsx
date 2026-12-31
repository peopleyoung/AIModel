import { fireEvent, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { NavigationProvider } from "../../navigation";
import { renderWithI18n } from "../../test/i18n";
import { ChatPageLink } from "./chat-page-link";

vi.mock("@multica/core/paths", async original => {
  const actual = await original<typeof import("@multica/core/paths")>();
  return { ...actual, useWorkspacePaths: () => actual.paths.workspace("lab") };
});

it.each([
  ["s1", "/lab/chat?session=s1&"],
  [null, "/lab/chat?"],
])("opens the full chat from the floating window with session %s", (sessionId, target) => {
  const nav = {
    pathname: "/lab/training", searchParams: new URLSearchParams("status=active"), hash: "",
    push: vi.fn(), replace: vi.fn(), back: vi.fn(), getShareableUrl: (path: string) => path,
  };
  renderWithI18n(
    <NavigationProvider value={nav}><ChatPageLink sessionId={sessionId} /></NavigationProvider>,
  );
  fireEvent.click(screen.getByRole("link", { name: "Open chat page" }));
  expect(nav.push).toHaveBeenCalledWith(target + "from=%2Flab%2Ftraining%3Fstatus%3Dactive");
});
