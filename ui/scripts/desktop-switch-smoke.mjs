// Exercise the real sidebar, input and noVNC lifecycle. Both accounts have
// Desktop and Firefox sharing a display. Guest activation still owns focus.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";
import { startDisplay } from "./rfb-wire-fixture.mjs";

const frames = new Map();
const display = await startDisplay(process.env.CAGE_UI_URL, {
  onFrameRequest(path) { frames.set(path, (frames.get(path) || 0) + 1); },
});
const instances = ["1234567890abcdef12345678", "1234567890abcdef12345679"].map((id, i) => ({
  id, account_id: String(i + 1).repeat(24), number: i + 1, label: ["个人", "工作"][i],
  generation: i + 10, browser_profile: true, running: true,
}));
const accounts = instances.map(({ account_id: id, label, number }) => ({ id, label, number }));
const activations = [];
let failed = false;
let holdCatalog;
let delayedReads = 0;
const { page, browser, errors, state } = await createWorkbench({
  url: display.url, mockWebSockets: false,
  beforeNavigate: async (page, state) => {
    state.status.vm_running = state.status.ready = state.status.account_desktops_supported = true;
    await page.route("**/api/desktop-instances", async route => {
      const snapshot = structuredClone(instances);
      if (holdCatalog) {
        delayedReads++;
        snapshot[0].generation--; // stale data must not replace the live canvas
        await holdCatalog;
      }
      await route.fulfill({ json: { supported: true, instances: snapshot, accounts, redirects: {} } });
    });
    await page.route("**/api/desktop-instances/*/vnc-credentials", route =>
      route.fulfill({ json: { native_input: false, display_scale: 1 } }));
    for (const action of ["start", "browser"]) {
      await page.route("**/api/desktop-instances/*/" + action, route => {
        activations.push(new URL(route.request().url()).pathname);
        return route.fulfill({ json: { running: true, id: "switch" } });
      });
    }
    await page.route("**/api/agent/jobs/switch*", route => route.fulfill({
      json: { running: false, error: failed ? "窗口切换失败" : "" },
    }));
  },
});
try {
  page.setDefaultTimeout(6000);
  const nav = page.getByRole("navigation", { name: "主导航" });
  await nav.getByRole("button", { name: "Claude Desktop", exact: true }).click();
  const rows = nav.locator(".account-desktop-nav:not(.browser-nav) .account-desktop-list .sidebar-link[aria-label]");
  const pane = i => page.locator("#desktop-pane-" + instances[i].id);
  const show = async i => {
    await rows.nth(i).click();
    await pane(i).locator("canvas").waitFor();
    await pane(i).locator(".account-desktop-message").waitFor({ state: "hidden" });
    assert.equal(await page.locator(".account-desktop-pane:visible").count(), 1);
  };
  await show(0);
  const first = await pane(0).locator("canvas").elementHandle();
  await pane(0).locator("textarea").focus();
  await page.keyboard.down("ArrowLeft");
  await show(1);
  await page.keyboard.up("ArrowLeft");
  const path = "/api/desktop-instances/" + instances[0].id + "/vnc";
  const paused = frames.get(path);
  await page.waitForTimeout(250);
  assert.equal(frames.get(path), paused);
  assert.deepEqual(display.stats.keys.filter(k => k.symbol === 0xff51).map(k => k.down), [true, false]);
  failed = true;
  await rows.first().click();
  await page.getByText("窗口切换失败", { exact: true }).first().waitFor();
  assert.ok(await pane(1).isVisible(), "failed activation replaced the active display");
  failed = false;
  await show(0);
  assert.ok(await first.isVisible(), "the original Desktop canvas was discarded");
  assert.equal(display.stats.connections, 2);
  assert.deepEqual(activations, [0, 1, 0, 0].map(i => "/api/desktop-instances/" + instances[i].id + "/start"));
  await page.waitForTimeout(250);
  assert.ok(frames.get(path) > paused, "restored Desktop never resumed");
  await show(1);
  instances[0].generation++;
  state.status.desktop_catalog_revision = 1;
  await page.waitForFunction(canvas => !canvas.isConnected && !canvas.width, first);
  await show(0);
  assert.equal(display.stats.connections, 3, "replacement Desktop reused an obsolete connection");
  await nav.getByRole("button", { name: "浏览器", exact: true }).click();
  const browserRow = nav.getByRole("button", { name: "#01 个人", exact: true });
  await browserRow.click();
  await page.waitForFunction(row => row.getAttribute("aria-current") === "page", await browserRow.elementHandle());
  assert.equal(activations.at(-1), path.replace("/vnc", "/browser"));
  await rows.first().click();
  await page.waitForFunction(row => !row.hasAttribute("aria-current"), await browserRow.elementHandle());
  assert.equal(activations.at(-1), path.replace("/vnc", "/start"));
  assert.equal(display.stats.connections, 3, "raising another window reconnected its display");
  // A slow ownership check must not serialize clicks or accumulate one
  // inspection per click. Read the latest generation after the burst.
  const active = await pane(0).locator("canvas").elementHandle();
  let release;
  holdCatalog = new Promise(resolve => { release = resolve; });
  const requested = page.waitForRequest("**/api/desktop-instances");
  await show(1);
  await requested;
  const hidden = await pane(1).locator("canvas").elementHandle();
  await show(0);
  await show(1);
  await show(0);
  instances[1].generation++;
  holdCatalog = null;
  release();
  assert.equal(delayedReads, 1, "switches piled up behind a slow catalog");
  await page.waitForFunction(canvas => !canvas.isConnected && !canvas.width, hidden);
  assert.ok(await active.isVisible(), "stale inspection discarded the active display");
  assert.equal(display.stats.connections, 3);
  assert.deepEqual(errors, []);
  console.log("PASS: Desktop focus, paused frames, failed activation and generation replacement");
} finally {
  await browser.close();
  await display.close();
}
