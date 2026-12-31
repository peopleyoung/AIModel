import { fireEvent, screen, within } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { renderWithI18n } from "../test/i18n";
import { useCursorPage, usePagedRows, useWindowPage } from "./pagination";

const rows = Array.from({ length: 27 }, (_, i) => i + 1);
const click = (name: string) => fireEvent.click(screen.getByRole("button", { name }));
const visible = () => screen.getByTestId("items").textContent?.split(",").map(Number) ?? [];
function List({ cursor }: { cursor: boolean }) {
  const local = usePagedRows(rows);
  const remote = useCursorPage("workspace");
  const offset = Number(remote.cursor ?? 0);
  const end = offset + remote.size;
  const items = cursor ? rows.slice(offset, end) : local.items;
  return <><div data-testid="items">{items.join(",")}</div>
    {cursor ? remote.controls(end < rows.length ? String(end) : undefined) : local.controls}</>;
}

it("keeps the next-page and page-size controls in the space clear of the chat launcher", () => {
  renderWithI18n(<List cursor={false} />, { locale: "zh-Hans" });

  const nav = screen.getByRole("navigation", { name: "分页" });
  expect(within(nav).getByRole("button", { name: "下一页" })).toBeEnabled();
  expect(within(nav).getByRole("combobox", { name: "每页条数" })).toBeEnabled();
  expect(nav.firstElementChild).toHaveClass(
    "flex-wrap",
    "max-md:pe-chat-launcher",
    "md:@min-[26rem]/pagination:pe-[calc(var(--chat-launcher-clearance)+9rem)]",
    "md:@max-[26rem]/pagination:pb-chat-launcher",
  );
});

it.each([true, false])("covers 27 rows once and resets on size change (cursor %s)", cursor => {
  renderWithI18n(<List cursor={cursor} />);
  const all = visible();
  click("Next page");
  all.push(...visible());
  click("Next page");
  all.push(...visible());
  expect(all).toEqual(rows);
  expect(screen.getByRole("button", { name: "Next page" })).toBeDisabled();
  click("Previous page");
  expect(visible()).toEqual(rows.slice(10, 20));
  click("Page 3");
  click("Page 1");
  fireEvent.change(screen.getByLabelText("Page size"), { target: { value: "20" } });
  expect(visible()).toEqual(rows.slice(0, 20));
});

it("keeps short filtered cursor boundaries on back and forward", () => {
  const load = vi.fn();
  function Cached({ count }: { count: number }) {
    const page = useWindowPage(rows.slice(0, count), "team", { load, hasMore: count < 27 });
    return <><div data-testid="items">{page.items.join(",")}</div>{page.controls}</>;
  }
  const view = renderWithI18n(<Cached count={7} />);
  click("Next page");
  expect(load).toHaveBeenCalledOnce();
  view.rerender(<Cached count={27} />);
  expect(visible()).toEqual(rows.slice(7, 17));
  click("Previous page");
  expect(visible()).toEqual(rows.slice(0, 7));
});
