import { spawnSync } from "node:child_process";
import { pathToFileURL } from "node:url";

export const allowedBinFiles = new Set([
  "bin/pi-switch",
  "bin/pi-switch.js",
  "bin/pi-switch-linux-amd64",
  "bin/pi-switch-linux-arm64",
]);

const platformToken = /(^|[/._-])(darwin|windows)([/._-]|$)/i;
const archToken = /(^|[/._-])(amd64|arm64|x64|x86_64|aarch64)([/._-]|$)/i;
const windowsExecutable = /\.exe$/i;

function looksLikePlatformBinary(path) {
  return platformToken.test(path) && (archToken.test(path) || windowsExecutable.test(path));
}

export function unsupportedPackFiles(paths) {
  return paths.filter(
    (path) => (path.startsWith("bin/") && !allowedBinFiles.has(path)) || looksLikePlatformBinary(path)
  );
}

export function packFilePaths(report) {
  if (!Array.isArray(report) || report.length === 0) {
    throw new Error("npm pack did not return a package entry");
  }
  const files = [];
  for (const entry of report) {
    if (!entry || !Array.isArray(entry.files)) {
      throw new Error("package entry has no files array");
    }
    for (const file of entry.files) {
      if (!file || typeof file.path !== "string" || file.path === "") {
        throw new Error("file entry has no path");
      }
      files.push(file.path);
    }
  }
  if (files.length === 0) throw new Error("package entry lists no files");
  return files;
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
    process.stderr.write(`cannot read npm pack file list: ${error.message}\n`);
    process.exit(1);
  }
}

function main() {
  const files = readPackFiles();
  const unsupported = unsupportedPackFiles(files);
  if (unsupported.length) {
    process.stderr.write("npm package contains unsupported platform binaries:\n");
    for (const file of unsupported) process.stderr.write(`  ${file}\n`);
    process.stderr.write(
      "Only bin/pi-switch, bin/pi-switch.js, bin/pi-switch-linux-amd64 and bin/pi-switch-linux-arm64 may be packed; darwin/windows binaries are rejected anywhere in the package.\n"
    );
    process.stderr.write("先清理包内的 darwin/windows 二进制后再打包；守卫不会删除任何文件。\n");
    process.exit(1);
  }
  console.log(`validated ${files.length} packed paths: all bin/ entries are Linux-only`);
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) main();
