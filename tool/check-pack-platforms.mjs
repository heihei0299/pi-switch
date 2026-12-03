import { spawnSync } from "node:child_process";
import { pathToFileURL } from "node:url";

export const allowedBinFiles = new Set([
  "bin/pi-switch",
  "bin/pi-switch.js",
  "bin/pi-switch-linux-amd64",
  "bin/pi-switch-linux-arm64",
]);

export function unexpectedBinFiles(paths) {
  return paths.filter((path) => path.startsWith("bin/") && !allowedBinFiles.has(path));
}

export function packFilePaths(report) {
  return report.flatMap((entry) => entry.files || []).map((entry) => entry.path);
}

function readPackFiles() {
  const pack = spawnSync("npm", ["pack", "--dry-run", "--json"], { encoding: "utf8" });
  if (pack.error || pack.status !== 0) {
    process.stderr.write(pack.stderr || pack.error?.message || "npm pack --dry-run failed\n");
    process.exit(pack.status || 1);
  }
  try {
    return packFilePaths(JSON.parse(pack.stdout));
  } catch (error) {
    process.stderr.write(`cannot parse npm pack output: ${error.message}\n`);
    process.exit(1);
  }
}

function main() {
  const files = readPackFiles();
  const unsupported = unexpectedBinFiles(files);
  if (unsupported.length) {
    process.stderr.write("npm package contains unsupported platform binaries:\n");
    for (const file of unsupported) process.stderr.write(`  ${file}\n`);
    process.stderr.write(
      "Only bin/pi-switch, bin/pi-switch.js, bin/pi-switch-linux-amd64 and bin/pi-switch-linux-arm64 may be packed.\n"
    );
    process.stderr.write(
      "先清理 bin/pi-switch-darwin-* 与 bin/pi-switch-windows-* 后再打包；守卫不会删除这些被 gitignore 的构建产物。\n"
    );
    process.exit(1);
  }
  console.log(`validated ${files.length} packed paths: all bin/ entries are Linux-only`);
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) main();
