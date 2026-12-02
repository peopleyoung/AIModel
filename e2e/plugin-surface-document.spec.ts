import { expect, test } from "@playwright/test";
import { buildSurfaceFrameDocument } from "../packages/views/plugins/surface-document";

const contentOrigin = "https://plugin-content.example.test";

test.describe("hosted plugin surface document", () => {
  test.beforeEach(async ({ page }) => {
    await page.setContent(`
      <script>
        window.surfaceMessages = [];
        window.addEventListener("message", (event) => {
          if (event.source === document.querySelector("#surface").contentWindow) {
            window.surfaceMessages.push(event.data.type);
          }
        });
      </script>
      <iframe id="surface" sandbox="allow-scripts allow-same-origin"></iframe>
    `);
  });

  test("a host-authored replacement starts a fresh bridge", async ({ page }) => {
    await page.route(`${contentOrigin}/plugin-surfaces/*`, async (route) => {
      const challenge = new URL(route.request().url()).pathname.split("/").at(-1);
      await route.fulfill({
        contentType: "text/html",
        body: `<!doctype html><script>
          const channel = new MessageChannel();
          parent.postMessage({
            type: "multica:plugin-bridge-connect",
            version: 2,
            challenge: ${JSON.stringify(challenge)}
          }, "*", [channel.port1]);
          window.addEventListener("pagehide", () => {
            parent.postMessage({ type: "multica:plugin-surface-navigated" }, "*");
          });
        </script>`,
      });
    });

    const frame = page.locator("#surface");
    const messages = () => page.evaluate(() => (window as Window & { surfaceMessages?: string[] }).surfaceMessages);
    const first = buildSurfaceFrameDocument({ url: `${contentOrigin}/plugin-surfaces/first`, bridgeToken: "first" });
    await frame.evaluate((frame, srcdoc) => { (frame as HTMLIFrameElement).srcdoc = srcdoc; }, first);
    await expect.poll(messages).toEqual(["multica:plugin-bridge-connect"]);

    const replacement = buildSurfaceFrameDocument({ url: `${contentOrigin}/plugin-surfaces/replacement`, bridgeToken: "replacement" });
    await frame.evaluate((frame, srcdoc) => { (frame as HTMLIFrameElement).srcdoc = srcdoc; }, replacement);
    await expect.poll(messages).toEqual(["multica:plugin-bridge-connect", "multica:plugin-bridge-connect"]);
  });

  test("relays the guest's one-shot bootstrap error to the listening host", async ({ page }) => {
    const url = `${contentOrigin}/plugin-surfaces/failure`;
    await page.route(url, async (route) => {
      await route.fulfill({
        contentType: "text/html",
        body: `<!doctype html><script>
          window.addEventListener("error", () => {
            parent.postMessage({ type: "multica:plugin-surface-error" }, "*");
          }, { once: true });
          throw new Error("plugin failed during bootstrap");
        </script>`,
      });
    });

    const wrapper = buildSurfaceFrameDocument({ url, bridgeToken: "failure" });
    await page.locator("#surface").evaluate((frame, srcdoc) => {
      (frame as HTMLIFrameElement).srcdoc = srcdoc;
    }, wrapper);

    await expect.poll(() => page.evaluate(() => (window as Window & { surfaceMessages?: string[] }).surfaceMessages))
      .toEqual(["multica:plugin-surface-error"]);
  });
});
