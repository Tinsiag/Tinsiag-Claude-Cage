import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";
import { startDisplay } from "./rfb-wire-fixture.mjs";

const requests = new Map();
const display = await startDisplay(process.env.CAGE_UI_URL || "http://127.0.0.1:5198", {
  onFrameRequest(path) {
    requests.set(path, (requests.get(path) || 0) + 1);
  },

});
const instances = ["1234567890abcdef12345678", "1234567890abcdef12345679", "1234567890abcdef1234567a"].map((id, i) => ({
  id, account_id: String(i + 1).repeat(24), number: i + 1, label: ["个人", "工作", "测试"][i], generation: 1,
  url: "https://" + ["personal", "work", "test"][i] + ".example.org/",
  browser_profile: true, browser_standalone: true, browser_only: true, running: true,
}));
const accounts = instances.map(({ account_id: id, label, number }) => ({ id, label, number }));
let registered = true;
const starts = [];
const favorites = [];
const { page, browser, errors, state } = await createWorkbench({
  url: display.url, mockWebSockets: false,
  favoritesRequest: () => ({ json: { folders: [], items: [{ id: "saved", title: "旧收藏", url: instances[0].url }] } }),
  beforeNavigate: async (page, state) => {
    await page.clock.install();
    await page.route("**/api/desktop-instances/*/browser-new", route => {
      favorites.push([new URL(route.request().url()).pathname, route.request().postDataJSON()]);
      return route.fulfill({ json: { running: false } });
    });
    state.status.vm_running = state.status.ready = state.status.account_desktops_supported = true;
    state.terminals = [{ id: "switch", kind: "shell", title: "切换终端", workspace: state.settings.workspace, generation: 1 }];
    await page.route("**/api/desktop-instances", route => route.fulfill({ json: {
      supported: true, instances: registered ? instances : instances.slice(1), accounts, redirects: {},
    }}));
    await page.route("**/api/claude-account-browsers", route => {
      assert.deepEqual(route.request().postDataJSON(), { account_id: accounts[0].id });
      registered = true;
      return route.fulfill({ json: instances[0] });
    });
    await page.route("**/api/desktop-instances/*/browser", route => {
      starts.push(route.request().url());
      if (starts.length === 1) return route.fulfill({ json: { id: "failed-start", running: true } });
      instances[0].running = true;
      instances[0].generation++;
      return route.fulfill({ json: { running: false } });
    });
    await page.route("**/api/agent/jobs/failed-start", route => route.fulfill({ json: {
      running: false, error: "浏览器未能打开，请检查 Firefox 和环境网络。",
    }}));
    await page.route("**/api/desktop-instances/*/vnc-credentials",
      route => route.fulfill({ json: { native_input: false, display_scale: 1 } }));
  },
});
try {
  page.setDefaultTimeout(6000);
  const nav = page.getByRole("navigation", { name: "主导航" });
  const header = nav.getByRole("button", { name: "浏览器", exact: true });
  assert.equal((await header.innerText()).trim(), "浏览器");
  await header.click();
  async function select(i) {
    const pane = page.locator("#desktop-pane-" + instances[i].id);
    await nav.getByRole("button", { name: "#0" + (i + 1) + " " + instances[i].label, exact: true }).click();
    await pane.locator("canvas").waitFor();
    await pane.locator(".account-desktop-message").waitFor({ state: "hidden" });
    assert.equal(await page.locator(".account-desktop-pane:visible").count(), 1);
    assert.equal(await pane.locator(".address-bar, .browser-tabs, .browser-headers").count(), 0);
    return pane.locator("canvas").elementHandle();
  }
  const original = await select(0);
  // A terminal, the home page or the settings in front of the display pauses
  // it. Coming back must not repeat the handshake.
  const firstPath = "/api/desktop-instances/" + instances[0].id + "/vnc";
  const settings = page.getByRole("region", { name: "设置", exact: true });
  for (const [name, leave, back] of [
    ["terminal", () => page.locator(".sidebar-tab", { hasText: "切换终端" }).getByRole("tab").click(), () => select(0)],
    ["home", () => page.getByRole("button", { name: "工作台", exact: true }).click(), () => select(0)],
    ["settings", () => page.getByRole("button", { name: /^设置/ }).click(), () => page.keyboard.press("Escape")],
  ]) {
    await leave();
    await (name === "settings" ? settings.waitFor() : original.waitForElementState("hidden"));
    await page.waitForTimeout(200);
    const hiddenRequests = requests.get(firstPath);
    await page.waitForTimeout(300);
    assert.equal(requests.get(firstPath), hiddenRequests, "a display behind the " + name + " kept requesting frames");
    await back();
    await settings.waitFor({ state: "hidden" });
    await page.waitForFunction(canvas => canvas.isConnected && canvas.offsetWidth, original);
    assert.equal(display.stats.connections, 1, "returning from the " + name + " reconnected the display");
  }
  // The isolated server changes the pixel value on every update. Measure
  // presented frames, not just received packets, through a sustained scroll.
  const scroll = await original.evaluate(async canvas => {
    const ctx = canvas.getContext("2d");
    const { x, y } = canvas.getBoundingClientRect();
    const start = performance.now();
    let last = start, color;
    const gaps = [];
    while (performance.now() - start < 1500) {
      await new Promise(requestAnimationFrame);
      canvas.dispatchEvent(new WheelEvent("wheel", {
        clientX: x + 50, clientY: y + 50, deltaY: 60, bubbles: true, cancelable: true,
      }));
      const next = ctx.getImageData(0, 0, 1, 1).data[0];
      if (next === color) continue;
      const now = performance.now();
      gaps.push(now - last);
      color = next;
      last = now;
    }
    gaps.push(performance.now() - last);
    gaps.sort((a, b) => a - b);
    return { changes: gaps.length - 2, p95GapMs: Math.round(gaps[Math.floor(gaps.length * .95)]), maxGapMs: Math.round(gaps.at(-1)) };
  });
  console.log({ scroll, wheelPresses: display.stats.wheelPresses });
  assert.ok(display.stats.wheelPresses > 1, "continuous wheel input did not reach the display");
  assert.ok(scroll.changes >= 10 && scroll.maxGapMs < 500, "display stalled during sustained wheel input");
  await page.evaluate(() => window.cageWorkbenchAction("newTab"));
  await page.evaluate(() => window.cageWorkbenchAction("closeTab"));
  await page.waitForTimeout(100);
  for (const key of ["t", "w"]) {
    assert.deepEqual(display.stats.keys.filter(k => k.symbol === key.charCodeAt(0)).map(k => k.down), [true, false]);
  }
  await page.locator(".account-desktop-screen textarea").focus();
  await page.keyboard.down("ArrowLeft");
  await select(1);
  await page.keyboard.up("ArrowLeft");
  assert.ok(!(await original.isVisible()));
  const shown = page.locator(".account-desktop-pane:visible");
  await nav.getByRole("button", { name: "#02 工作", exact: true }).click({ button: "right" });
  await page.getByRole("menuitem", { name: "收藏夹" }).click();
  await page.getByText("旧收藏", { exact: true }).click();
  await page.getByRole("dialog", { name: "收藏夹" }).waitFor({ state: "hidden" });
  assert.deepEqual(favorites, [["/api/desktop-instances/" + instances[1].id + "/browser-new", { url: instances[0].url }]]);
  assert.deepEqual(display.stats.keys.filter(k => k.symbol === 0xff51).map(k => k.down), [true, false],
    "the previous account must release held keys on switch");
  await page.evaluate(id => document.addEventListener("click", () => {
    const start = performance.now();
    requestAnimationFrame(function measure() {
      const canvas = document.querySelector("#desktop-pane-" + id + " canvas");
      if (canvas?.offsetWidth) window.switchTime = performance.now() - start;
      else requestAnimationFrame(measure);
    });
  }, { capture: true, once: true }), instances[0].id);
  await select(0);
  await page.waitForFunction(() => window.switchTime !== undefined);
  console.log({ firstAnimationFrameMs: await page.evaluate(() => window.switchTime) });
  console.log({ starts: starts.length, connections: display.stats.connections });
  assert.equal(starts.length, 0, "selecting a running browser launched another job");
  assert.equal(display.stats.connections, 2, "switching back reconnected the display");
  assert.ok(await original.isVisible(), "the original canvas was discarded");
  await shown.locator("canvas").click();
  await page.waitForFunction(() => document.activeElement.closest(".account-desktop-pane[data-focused=true] .account-desktop-screen") !== null);
  // Work for longer than the former 5s window, then return via a third account.
  const secondPath = "/api/desktop-instances/" + instances[1].id + "/vnc";
  const backgroundRequests = requests.get(secondPath);
  await page.waitForTimeout(5200);
  assert.equal(requests.get(secondPath), backgroundRequests, "a hidden account continued requesting frames");
  await select(1);
  const deadline = Date.now() + 2000;
  while (requests.get(secondPath) === backgroundRequests && Date.now() < deadline) await page.waitForTimeout(20);
  assert.ok(requests.get(secondPath) > backgroundRequests, "a restored account did not resume drawing");
  const stale = await select(2);
  await select(0);
  console.log({ threeAccounts: display.stats.connections });
  assert.equal(display.stats.connections, 3, "returning to an open account repeated the display handshake");
  assert.ok(await original.isVisible());
  await select(1);
  assert.ok(await original.evaluate(canvas => canvas.isConnected));
  // Each idle display must release its canvas independently. Switching
  // between the other accounts must not extend its lifetime.
  await page.clock.fastForward("03:00");
  await select(0);
  await select(1);
  assert.ok(await stale.evaluate(canvas => canvas.isConnected), "a display was released after a few minutes");
  await page.clock.fastForward("02:30");
  await page.waitForFunction(canvas => !canvas.isConnected && (!canvas.width || !canvas.height), stale, { timeout: 10000 });
  assert.ok(await original.evaluate(canvas => canvas.isConnected), "a recent display was evicted with the idle one");
  // A guest lifecycle event invalidates the hidden display. Selecting a
  // stopped instance must still invoke the normal startup job.
  instances[0].running = false;
  registered = false;
  state.status.desktop_catalog_revision = 1;
  await page.locator("#desktop-pane-" + instances[0].id + " canvas").waitFor({ state: "detached", timeout: 4000 });
  assert.ok(!(await original.evaluate(canvas => canvas.isConnected)));
  // A failed cold start must show the failure and let the user retry immediately.
  await nav.getByRole("button", { name: "#01 个人", exact: true }).click();
  await page.getByText("浏览器未能打开，请检查 Firefox 和环境网络。", { exact: true }).first().waitFor();
  await select(0);
  assert.equal(registered, true, "selecting a legacy account must resolve its own display");
  assert.equal(starts.length, 2);
  assert.ok(starts[0].endsWith("/" + instances[0].id + "/browser"));
  assert.equal(display.stats.connections, 4);
  // A transient transport failure can use the standard encoder for recovery.
  // Once that connection has drawn, the next session must be eligible again.
  page.on("console", message => {
    // The browser reports the forced socket loss. Viewer errors are unexpected.
    if (message.type() === "error" && message.text().includes("RFB")) errors.push(message.text());
  });
  const path = "/api/desktop-instances/" + instances[0].id + "/vnc";
  for (const expected of [null, "copy"]) {
    const next = page.waitForEvent("websocket", ws => new URL(ws.url()).pathname === path);
    display.disconnectViewer(path);
    assert.equal(new URL((await next).url()).searchParams.get("frames"), expected);
    await page.locator("#desktop-pane-" + instances[0].id + " .account-desktop-message").waitFor({ state: "hidden" });
  }
  assert.deepEqual(errors, [], "display recovery must release the previous viewer cleanly");
} finally {
  await browser.close();
  await display.close();
}
