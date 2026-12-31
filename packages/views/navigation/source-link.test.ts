// @vitest-environment node
import { expect, it } from "vitest";
import { withSource, workspaceSource } from "./source-link";

it("round-trips a workspace path including nested filters and fragment", () => {
  const source = "/acme/assets?name=a%20b&status=published#files";
  const url = new URL(withSource("/acme/chat?agent=one", source), "https://app.example");
  expect(workspaceSource(url.searchParams.get("from"), url.pathname)).toBe(source);
});

it.each([null, "https://evil.example", "//evil.example", "/other/chat", "/acme/../other", "/acme/%2e%2e/other", "/acme/%2Fother", "/acme/\\host"])("ignores invalid source %s", value => {
  expect(workspaceSource(value, "/acme/chat")).toBeNull();
});
