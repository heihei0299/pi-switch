import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { chmodSync, existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import test from "node:test";

const guard = fileURLToPath(new URL("./check-pack-platforms.mjs", import.meta.url));

const packagedDirs = [
  "bin/",
  "vendor/",
  "dist/",
  "tools/",
  "docs/",
  "README-windows.md",
  "lock_windows.go",
];

function makePackage(t, binFiles = [], extraFiles = {}) {
  const root = mkdtempSync(join(tmpdir(), "pi-switch-pack-guard-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  writeFileSync(
    join(root, "package.json"),
    `${JSON.stringify({ name: "pack-guard-fixture", version: "0.0.0", files: packagedDirs }, null, 2)}\n`
  );
  mkdirSync(join(root, "bin"), { recursive: true });
  for (const file of binFiles) writeFileSync(join(root, "bin", file), "");
  for (const [relative, content] of Object.entries(extraFiles)) {
    const path = join(root, relative);
    mkdirSync(dirname(path), { recursive: true });
    writeFileSync(path, content);
  }
  return root;
}

function makeFakeNpm(t, output) {
  const fakeBin = mkdtempSync(join(tmpdir(), "pi-switch-fake-npm-"));
  t.after(() => rmSync(fakeBin, { recursive: true, force: true }));
  const payload = join(fakeBin, "pack.json");
  writeFileSync(payload, output);
  const npm = join(fakeBin, "npm");
  writeFileSync(npm, `#!/bin/sh\ncat ${JSON.stringify(payload)}\n`);
  chmodSync(npm, 0o755);
  return fakeBin;
}

function runGuard(root, fakeBin) {
  const env = { ...process.env };
  if (fakeBin) env.PATH = `${fakeBin}:${env.PATH}`;
  return spawnSync(process.execPath, [guard], { cwd: root, encoding: "utf8", env });
}

function reportedViolations(stderr) {
  return stderr
    .split("\n")
    .filter((line) => line.startsWith("  ") && line.trim() !== "")
    .map((line) => line.trim());
}

test("accepts a package that only carries Linux binaries", (t) => {
  const root = makePackage(
    t,
    ["pi-switch.js", "pi-switch", "pi-switch-linux-amd64", "pi-switch-linux-arm64"],
    { "README.md": "readme\n", LICENSE: "MIT\n" }
  );
  const result = runGuard(root);
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /all bin\/ entries are Linux-only/);
  assert.equal(result.stderr, "");
});

test("accepts documentation and source paths that mention windows or darwin", (t) => {
  const root = makePackage(t, ["pi-switch.js", "pi-switch-linux-amd64"], {
    "docs/windows.md": "# Windows\n",
    "docs/darwin.md": "# Darwin\n",
    "README-windows.md": "# Windows\n",
    "lock_windows.go": "package fileconfig\n",
  });
  const result = runGuard(root);
  assert.equal(result.status, 0, result.stderr);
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
  assert.match(result.stderr, /先清理包内的 darwin\/windows 二进制后再打包/);
  for (const file of offending) {
    assert.ok(existsSync(join(root, "bin", file)), `${file} must not be deleted by the guard`);
  }
});

test("rejects darwin and windows binaries outside bin/", (t) => {
  const offending = [
    "vendor/pi-switch-darwin-amd64",
    "vendor/pi-switch-windows-amd64.exe",
    "tools/helper-darwin-arm64",
  ];
  const root = makePackage(
    t,
    ["pi-switch.js", "pi-switch-linux-amd64"],
    Object.fromEntries(offending.map((file) => [file, ""]))
  );
  const result = runGuard(root);
  assert.equal(result.status, 1);
  assert.deepEqual(reportedViolations(result.stderr).sort(), offending.sort());
  assert.match(result.stderr, /unsupported platform binaries/);
});

const malformedReports = [
  ["an empty array", "[]"],
  ["an empty object", "{}"],
  ["an entry without files", '[{"name":"fixture"}]'],
  ["a non-array files field", '[{"files":{"path":"bin/pi-switch.js"}}]'],
  ["an empty files list", '[{"files":[]}]'],
];

for (const [label, output] of malformedReports) {
  test(`fails when npm pack returns ${label}`, (t) => {
    const root = makePackage(t);
    const fakeBin = makeFakeNpm(t, output);
    const result = runGuard(root, fakeBin);
    assert.notEqual(result.status, 0, `expected a non-zero exit for ${output}`);
    assert.match(result.stderr, /cannot read npm pack file list/);
    assert.doesNotMatch(result.stdout, /validated 0 packed paths/);
  });
}
