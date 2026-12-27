import assert from "node:assert/strict";
import test from "node:test";
import { hasDesktopSteps, phasePercent, progressPercent } from "./job-progress.mjs";

test("the position comes from what is known about the operation", () => {
  assert.equal(progressPercent(), null);
  assert.equal(progressPercent({ job: { running: true } }), null);
  assert.equal(progressPercent({ job: { percent: 42 } }), 42);
  assert.equal(progressPercent({ job: { percent: 400 } }), 99);
  assert.equal(progressPercent({ job: { percent: 42 }, done: 3, total: 4 }), 75);
  assert.equal(progressPercent({ done: 0, total: 0 }), null);
  assert.equal(progressPercent({ done: 9, total: 4 }), 100);
});

test("an installation only measures the current file", () => {
  assert.equal(progressPercent({ job: { percent: 12, setup_progress: { received: 25, total: 100 } } }), 25);
  assert.equal(progressPercent({ job: { percent: 12, setup_progress: { received: 25 } } }), null);
  assert.equal(progressPercent({ job: { percent: 12, setup_progress: { label: "正在安装 Python" } } }), null);
});

test("Claude Desktop jobs keep the steps of their page", () => {
  for (const kind of ["claude-desktop-install", "claude-desktop-stop", "desktop-instance-start"]) assert.equal(hasDesktopSteps({ kind }), true);
  for (const kind of ["start", "desktop-instance-browser", "desktop-app-install"]) assert.equal(hasDesktopSteps({ kind }), false);
  assert.equal(hasDesktopSteps(), false);
});

test("connection phases may carry a percentage", () => {
  assert.equal(phasePercent("mac_download_7"), 7);
  assert.equal(phasePercent("cloud_upload_100"), 100);
  assert.equal(phasePercent("cloud_install"), null);
  assert.equal(phasePercent(), null);
});
