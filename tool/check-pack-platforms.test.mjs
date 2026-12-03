import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";

const guard = fileURLToPath(new URL("./check-pack-platforms.mjs", import.meta.url));

function makePackage(t, binFiles) {
  const root = mkdtempSync(join(tmpdir(), "pi-switch-pack-guard-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  mkdirSync(join(root, "bin"), { recursive: true });
  writeFileSync(
    join(root, "package.json"),
    `${JSON.stringify({ name: "pack-guard-fixture", version: "0.0.0", files: ["bin/"] }, null, 2)}\n`
  );
  for (const file of binFiles) writeFileSync(join(root, "bin", file), "");
  return root;
}

function runGuard(root) {
  return spawnSync(process.execPath, [guard], { cwd: root, encoding: "utf8" });
}

function reportedViolations(stderr) {
  return stderr
    .split("\n")
    .filter((line) => line.startsWith("  bin/"))
    .map((line) => line.trim());
}

test("accepts a package that only carries Linux binaries", (t) => {
  const root = makePackage(t, [
    "pi-switch.js",
    "pi-switch",
    "pi-switch-linux-amd64",
    "pi-switch-linux-arm64",
  ]);
  const result = runGuard(root);
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /all bin\/ entries are Linux-only/);
  assert.equal(result.stderr, "");
});

test("rejects darwin and windows binaries and leaves them in place", (t) => {
  const offending = [
    "pi-switch-darwin-amd64",
    "pi-switch-darwin-arm64",
    "pi-switch-windows-amd64.exe",
    "pi-switch-windows-arm64.exe",
  ];
  const root = makePackage(t, [
    "pi-switch.js",
    "pi-switch",
    "pi-switch-linux-amd64",
    "pi-switch-linux-arm64",
    ...offending,
  ]);
  const result = runGuard(root);
  assert.equal(result.status, 1);
  assert.deepEqual(
    reportedViolations(result.stderr).sort(),
    offending.map((file) => `bin/${file}`).sort()
  );
  assert.match(result.stderr, /先清理 bin\/pi-switch-darwin-\* 与 bin\/pi-switch-windows-\* 后再打包/);
  for (const file of offending) {
    assert.ok(existsSync(join(root, "bin", file)), `${file} must not be deleted by the guard`);
  }
});
