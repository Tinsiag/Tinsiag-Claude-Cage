import assert from "node:assert/strict";
import test from "node:test";
import { usageDelay, usageTime, usageWindow } from "./mobile-cli/usage-window.mjs";

const now = Date.UTC(2026, 11, 31, 4) / 1000;

test("a limit shows its reading until the window resets", () => {
  const window = { used_percentage: 41.26, resets_at: now + 60, observed_at: now - 30 };
  assert.deepEqual(usageWindow(window, now), { percent: 41.3, reset: now + 60, seen: now - 30, old: false, level: "" });
  assert.deepEqual(usageWindow(window, now + 60), { expired: true });
  assert.equal(usageWindow(undefined, now), null);
  assert.equal(usageWindow({ used_percentage: 0, resets_at: 0, observed_at: now }, now).percent, 0);
});

test("an old or nearly full limit is marked", () => {
  const at = (used_percentage, age = 0) => usageWindow({ used_percentage, resets_at: now + 60, observed_at: now - age }, now);
  assert.deepEqual([at(79.9).level, at(80).level, at(95).level], ["", "high", "full"]);
  assert.deepEqual([at(1, 900).old, at(1, 901).old], [false, true]);
  assert.equal(usageWindow({ used_percentage: 1, resets_at: 0 }, now).old, true);
});

test("a running check is followed for a short time only", () => {
  assert.deepEqual([0, 1, 5, 6].map(usageDelay), [60000, 4000, 4000, 60000]);
});

test("the date appears only for another day", () => {
  assert.match(usageTime(now, now, "zh-CN"), /^\d\d:\d\d$/);
  assert.match(usageTime(now + 3 * 86400, now, "zh-CN"), /^\d+\/\d+ \d\d:\d\d$/);
});
