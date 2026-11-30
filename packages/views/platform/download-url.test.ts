import { afterEach, describe, expect, it, vi } from "vitest";
import { downloadURL } from "./download-url";
const bridgeWindow = window as unknown as { desktopAPI?: { downloadURL: (url: string) => Promise<void> } };
afterEach(() => { delete bridgeWindow.desktopAPI; vi.restoreAllMocks(); });
describe("native download dispatch", () => {
  it("uses the Electron save pipeline without creating a renderer navigation", async () => {
    const native = vi.fn().mockResolvedValue(undefined);
    bridgeWindow.desktopAPI = { downloadURL: native };
    const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => undefined);
    await downloadURL("https://api.example.test/signed-content?sig=short");
    expect(native).toHaveBeenCalledWith("https://api.example.test/signed-content?sig=short");
    expect(click).not.toHaveBeenCalled();
  });
  it("uses a temporary no-referrer anchor on the web", async () => {
    const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(function(this: HTMLAnchorElement) {
      expect(this.download).toBe("");
      expect(this.referrerPolicy).toBe("no-referrer");
      expect(this.rel).toContain("noreferrer");
      expect(this.isConnected).toBe(true);
    });
    await downloadURL("/api/signed-content?sig=short");
    expect(click).toHaveBeenCalledTimes(1);
    expect(document.querySelector('a[href*="sig=short"]')).toBeNull();
  });
  it("surfaces native save errors to the requesting control", async () => {
    bridgeWindow.desktopAPI = { downloadURL: vi.fn().mockRejectedValue(new Error("save denied")) };
    await expect(downloadURL("https://api.example.test/signed-content")).rejects.toThrow("save denied");
  });
});
