import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { runInNewContext } from "node:vm";

for (const launcher of ["./claude-desktop-session.sh", "../workbench/linux-account-desktop.sh"]) {
  test(`${launcher} identifies account events without blocking on screenshots`, () => {
    const source = readFileSync(new URL(launcher, import.meta.url), "utf8");
    const [, pattern] = source.match(/\bDEBUG='([^']+)'/);
    // Desktop applies the wildcard filter as an unanchored regexp to each log message.
    const filter = new RegExp(pattern.replaceAll("*", ".*"), "i");
    for (const action of ["Setting", "Resetting"]) {
      assert.ok(filter.test(`[debug] [DATAPROVIDER] ${action} "current-account" to: {`));
    }
    const screenshot = "[claude-in-chrome] Bridge received " + Buffer.alloc(128 * 1024).toString("base64");
    assert.equal(runInNewContext("filter.test(screenshot)", { filter, screenshot }, { timeout: 1000 }), false);
  });
}
