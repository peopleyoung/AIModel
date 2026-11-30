// @vitest-environment node
import { createHash } from "crypto";
import { mkdir, mkdtemp, readFile, readdir, rm, writeFile } from "fs/promises";
import { tmpdir } from "os";
import { basename, dirname, join } from "path";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

const state = vi.hoisted(() => ({ root: "", failBinaryInstall: false }));
vi.mock("electron", () => ({ app: { getPath: () => state.root } }));
vi.mock("fs/promises", async (original) => {
  const fs = await original<typeof import("fs/promises")>();
  return {
    ...fs,
    rename: async (source: string, destination: string) => {
      if (state.failBinaryInstall && source.includes("multica-cli-install-") && basename(destination).startsWith("multica") && !source.endsWith("previous-binary")) {
        throw new Error("binary install blocked");
      }
      return fs.rename(source, destination);
    },
  };
});
vi.mock("child_process", () => ({
  execFile: (command: string, args: string[], _options: unknown, callback: (error: Error | null) => void) => {
    if (command !== "tar") { callback(null); return; }
    const target = args[args.indexOf("-C") + 1];
    const binary = process.platform === "win32" ? "multica.exe" : "multica";
    void (async () => {
      await mkdir(join(target, "harness-runtime"));
      await writeFile(join(target, "harness-runtime", "manifest.json"), "new-runtime");
      await writeFile(join(target, binary), "new-binary");
    })().then(() => callback(null), (error: Error) => callback(error));
  },
}));

import { ensureManagedCli, managedCliPath } from "./cli-bootstrap";

beforeEach(async () => {
  state.root = await mkdtemp(join(tmpdir(), "multica-bootstrap-test-"));
  state.failBinaryInstall = false;
  const target = managedCliPath();
  await mkdir(join(dirname(target), "harness-runtime"), { recursive: true });
  await writeFile(target, "old-binary");
  await writeFile(join(dirname(target), "harness-runtime", "manifest.json"), "old-runtime");
  const archive = "fake-release-archive";
  const digest = createHash("sha256").update(archive).digest("hex");
  const os = process.platform === "win32" ? "windows" : process.platform;
  const arch = process.arch === "x64" ? "amd64" : process.arch;
  const extension = process.platform === "win32" ? "zip" : "tar.gz";
  const asset = `multica-cli-1.2.3-${os}-${arch}.${extension}`;
  vi.stubGlobal("fetch", vi.fn(async (url: string) => new Response(url.endsWith("checksums.txt") ? `${digest}  ${asset}\n` : archive)));
});

afterEach(async () => {
  vi.unstubAllGlobals();
  await rm(state.root, { recursive: true, force: true });
});

it("installs the binary and runtime together on the destination filesystem", async () => {
  const target = await ensureManagedCli({ forceInstall: true });
  expect(await readFile(target, "utf8")).toBe("new-binary");
  expect(await readFile(join(dirname(target), "harness-runtime", "manifest.json"), "utf8")).toBe("new-runtime");
  expect((await readdir(dirname(target))).some((name) => name.startsWith("multica-cli-install-"))).toBe(false);
});

it("restores both installed artifacts when the binary replacement fails", async () => {
  state.failBinaryInstall = true;
  await expect(ensureManagedCli({ forceInstall: true })).rejects.toThrow("binary install blocked");
  const target = managedCliPath();
  expect(await readFile(target, "utf8")).toBe("old-binary");
  expect(await readFile(join(dirname(target), "harness-runtime", "manifest.json"), "utf8")).toBe("old-runtime");
});
