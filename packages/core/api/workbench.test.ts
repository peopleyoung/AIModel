// @vitest-environment node
import { afterEach, expect, it, vi } from "vitest";
import { ApiClient } from "./client";

afterEach(() => vi.unstubAllGlobals());

it.each([{}, { my_open_issues: -1 }, { unread_inbox: "12" }])("rejects malformed counts %j", async body => {
  vi.stubGlobal("fetch", async () => new Response(JSON.stringify(body)));
  await expect(new ApiClient("").getWorkbenchSummary("ws")).rejects.toThrow("Invalid workbench summary");
});
