import { execFileSync } from "node:child_process";
import { mkdir, cp, readFile, writeFile, mkdtemp, rm, readdir, chmod } from "node:fs/promises";
import { tmpdir } from "node:os";
import { dirname, join, resolve, relative } from "node:path";
import { existsSync } from "node:fs";
import { fileURLToPath } from "node:url";

const packageRoot = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const target = process.env.MULTICA_HARNESS_PLATFORM ?? process.platform;
const arch = process.env.MULTICA_HARNESS_ARCH ?? process.arch;
const output = resolve(process.argv[2] ?? join(packageRoot, "dist", `${target}-${arch}`));
const platforms = { linux: "linux", darwin: "darwin", win32: "win" };
if (!(target in platforms) || !["x64", "arm64"].includes(arch)) throw new Error("Unsupported Harness target");
if (target !== process.platform || arch !== process.arch) throw new Error("Build Harness on the target host to select matching native dependencies");
const within = relative(packageRoot, output);
if (!within || within === ".." || !within.startsWith("dist/") && !within.startsWith("dist\\")) throw new Error("Harness output must be inside packages/harness-runtime/dist");
// On Windows npm.cmd cannot be spawned directly. Execute npm's own JS CLI
// with the host Node so paths and arguments never pass through a shell.
const npmCli = join(dirname(process.execPath), "node_modules/npm/bin/npm-cli.js");
const npm = (args, options) => process.platform === "win32"
  ? execFileSync(process.execPath, [npmCli, ...args], options)
  : execFileSync("npm", args, options);
if (process.platform === "win32" && !existsSync(npmCli)) throw new Error("Install Node with npm before packaging Harness");
const scratch = await mkdtemp(join(tmpdir(), "multica-harness-package-"));
try {
  // A dedicated npm lock builds a portable, flat production tree. No workspace
  // links, user plugin discovery or dependency installation happens at launch.
  await mkdir(output, { recursive: true });
  await cp(join(packageRoot, "package.json"), join(output, "package.json"));
  await cp(join(packageRoot, "package-lock.json"), join(output, "package-lock.json"));
  npm(["ci", "--omit=dev", "--ignore-scripts", "--workspaces=false", "--no-audit", "--no-fund"], { cwd: output, stdio: "inherit" });
  const raw = npm(["pack", `node-${platforms[target]}-${arch}@24.9.0`, "--json", "--pack-destination", scratch], { encoding: "utf8", cwd: scratch });
  const [{ filename }] = JSON.parse(raw);
  execFileSync("tar", ["-xzf", join(scratch, filename), "-C", scratch]);
  await rm(join(output, "node"), { recursive: true, force: true });
  await cp(join(scratch, "package"), join(output, "node"), { recursive: true });
  await cp(join(packageRoot, "plugins"), join(output, "plugins"), { recursive: true });
  const node = join(output, "node/bin", target === "win32" ? "node.exe" : "node");
  if (execFileSync(node, ["--version"], { encoding: "utf8" }).trim() !== "v24.9.0") throw new Error("Unexpected bundled Node version");
  const dsh = JSON.parse(await readFile(join(output, "node_modules/@deepseek-ai/dsh/package.json"), "utf8"));
  if (dsh.version !== "0.2.2-alpha.2") throw new Error("Unexpected Harness version");
  // Upstream ships native helpers but their executable bit can be stripped by
  // npm. Run only this known, pinned repair script with the packaged Node.
  execFileSync(node, [join(output, "node_modules/@deepseek-ai/dsh-subprocess-local/scripts/ensure-spawn-helper.mjs")], { cwd: output, stdio: "inherit" });
  await removeBinLinks(join(output, "node_modules"));
  await writeFile(join(output, "manifest.json"), JSON.stringify({ harness_version: dsh.version, node_version: "24.9.0", protocol: 1, platform: target, arch }, null, 2) + "\n");
  await chmod(node, 0o755);
} finally {
  await rm(scratch, { recursive: true, force: true });
}

async function removeBinLinks(directory) {
  for (const entry of await readdir(directory, { withFileTypes: true })) {
    const path = join(directory, entry.name);
    if (entry.name === ".bin") await rm(path, { recursive: true, force: true });
    else if (entry.isDirectory()) await removeBinLinks(path);
  }
}
