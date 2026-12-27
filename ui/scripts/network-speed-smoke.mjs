// The workbench only needs rates in the status bar. Exercise the real container
// query by resizing the window; no live proxy or browsing history is needed.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const requests = [];
let mode = "rates";
const { browser, page, errors } = await createWorkbench({
  viewport: { width: 1320, height: 800 },
  waitForReady: false,
  async beforeNavigate(page, state) {
    Object.assign(state.status, { vm_running: true, ready: true });
    await page.route("**/api/proxy/connections*", route => {
      const compact = new URL(route.request().url()).searchParams.get("speed") === "1";
      requests.push(compact);
      if (!compact || mode === "legacy") {
        return route.fulfill({ json: { uploadTotal: requests.length * 100, downloadTotal: requests.length * 200, connections: [] } });
      }
      const rates = mode === "unavailable" ? { up: null, down: null } : { up: mode === "resumed" ? 4096 : 2048, down: 0 };
      return route.fulfill({ json: rates });
    });
  },
});
try {
  const speed = page.locator(".status-network-speed");
  page.setDefaultTimeout(6000);
  await speed.getByText(/B\/s/).first().waitFor();
  await page.setViewportSize({ width: 760, height: 800 });
  await speed.waitFor({ state: "hidden" });
  await page.evaluate(() => new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve))));
  const before = requests.length;
  await page.waitForTimeout(2250);
  console.log(process.env.CAGE_TEST_BROWSER, "requests while hidden:", requests.length - before);
  assert.equal(requests.length, before);
  mode = "resumed";
  await page.setViewportSize({ width: 1320, height: 800 });
  await speed.getByText("4.0 KiB/s").waitFor();
  assert.ok(requests.length > before && requests.every(Boolean));
  await speed.getByText("0 B/s", { exact: true }).waitFor();
  mode = "unavailable";
  await speed.getByText("—", { exact: true }).first().waitFor();
  assert.equal(await speed.getByText("—", { exact: true }).count(), 2);
  // Controllers predating the compact response ignore unknown query arguments.
  mode = "legacy";
  await speed.getByText(/^\d+ B\/s$/).first().waitFor();
  assert.deepEqual(errors, []);
  console.log("Live rates resumed and older controller totals still work.");
} finally {
  await browser.close();
}
