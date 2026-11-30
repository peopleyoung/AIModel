/** Keep large downloads in the native browser/Electron streaming pipeline. */
export async function downloadURL(url: string): Promise<void> {
  if (typeof window === "undefined") throw new Error("Downloads need a browser");
  const bridge = (window as unknown as { desktopAPI?: { downloadURL?: (url: string) => Promise<void> | void } }).desktopAPI;
  if (bridge?.downloadURL) {
    await bridge.downloadURL(url);
    return;
  }
  const anchor = document.createElement("a");
  anchor.href = url;
  anchor.download = "";
  anchor.rel = "noopener noreferrer";
  anchor.referrerPolicy = "no-referrer";
  anchor.hidden = true;
  document.body.appendChild(anchor);
  try { anchor.click(); } finally { anchor.remove(); }
}
