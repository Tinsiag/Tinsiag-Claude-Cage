// Exercise the real workbench and noVNC over isolated, local RFB sockets.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";
import { startDisplay } from "./rfb-wire-fixture.mjs";

const display = await startDisplay(process.env.CAGE_UI_URL || "http://127.0.0.1:5198", { frameInterval: 300 });
const instances = ["default", "1234567890abcdef12345678", "1234567890abcdef12345679", "1234567890abcdef1234567a"]
  .map((id, i) => ({ id, label: ["设计", "开发", "测试", "文档"][i], number: i + 1,
    account_id: String(i + 1).repeat(24), running: true, generation: 1, browser_profile: i > 0 }));
const accounts = instances.map(({ account_id: id, label, number }) => ({ id, label, number }));
const stops = [], starts = [];
instances[2].running = false;
let failLaunch = true;
const { page, browser, errors } = await createWorkbench({
  url: display.url, mockWebSockets: false, viewport: { width: 1460, height: 940 },
  beforeNavigate: async (page, state) => {
    state.status.vm_running = state.status.ready = state.status.account_desktops_supported = true;
    page.on("request", req => { if (req.url().endsWith("/stop")) stops.push(req.url()); });
    await page.route("**/api/desktop-instances", route => route.fulfill({ json: { supported: true, instances, accounts } }));
    await page.route("**/api/claude-desktop", route => route.fulfill({ json: { installed: true, running: true, managed: true } }));
    await page.route("**/api/**/vnc-credentials", route => route.fulfill({ json: { display_scale: 1, native_input: false } }));
    await page.route("**/api/desktop-instances/*/start", route => {
      const id = new URL(route.request().url()).pathname.split("/").at(-2);
      starts.push(id);
      const instance = instances.find(item => item.id === id);
      if (!instance.running && failLaunch) return route.fulfill({ json: { running: false, error: "窗口切换失败" } });
      if (!instance.running) instance.generation++;
      instance.running = true;
      return route.fulfill({ json: { running: false } });
    });
  },
});
try {
  page.setDefaultTimeout(15000);
  const nav = page.getByRole("navigation", { name: "主导航" });
  await nav.getByRole("button", { name: "Claude Desktop", exact: true }).click();
  const row = i => nav.locator(".account-desktop-nav:not(.browser-nav) .account-desktop-list .sidebar-link").nth(i);
  const pane = i => page.locator("#desktop-pane-" + instances[i].id);
  await row(0).click();
  await pane(0).locator("canvas").waitFor();
  await row(1).hover();
  await nav.getByRole("group", { name: /开发 的操作/ }).getByRole("button", { name: "并排打开" }).click();
  await pane(1).locator("canvas").waitFor();
  await pane(1).locator(".account-desktop-message").waitFor({ state: "hidden" });
  const badge = i => pane(i).locator(".desktop-identify");
  const screen = i => pane(i).locator(i ? ".account-desktop-screen" : ".claude-desktop-view");
  for (const i of [0, 1]) {
    assert.deepEqual(await screen(i).boundingBox(), await pane(i).boundingBox(),
      "a single tab should not use a row or a side rail, even with a browser profile");
    assert.equal(await pane(i).locator("header, [role=tab], .desktop-tab-handle").count(), 0);
  }
  const actions = i => row(i).locator("..").getByRole("group");
  const close = async i => {
    await row(i).hover();
    await actions(i).getByRole("button", { name: "移出工作区，保持运行" }).click();
    await pane(i).waitFor({ state: "hidden" });
  };
  const visible = page.locator(".account-desktop-pane:visible");
  const preview = page.locator('.desktop-preview[data-target="true"]');
  const drag = async (source, target, x, y, cancel = false) => {
    const start = await source.boundingBox(), dest = await pane(target).boundingBox();
    await page.mouse.move(start.x + start.width * 0.4, start.y + start.height / 2);
    await page.mouse.down();
    await page.mouse.move(dest.x + x * dest.width, dest.y + y * dest.height, { steps: 8 });
    await preview.waitFor();
    assert.deepEqual(await pane(target).boundingBox(), dest, "hover changed the live viewport");
    const expected = await preview.boundingBox();
    if (cancel) await capture("preview");
    if (cancel) await page.keyboard.press("Escape");
    await page.mouse.up();
    await preview.waitFor({ state: "hidden" });
    return expected;
  };
  const place = async (source, i, target, x, y) => {
    const expected = await drag(source, target, x, y);
    await pane(i).locator("canvas").waitFor();
    await pane(i).locator(".account-desktop-message").waitFor({ state: "hidden" });
    await page.waitForFunction(({ id, expected }) => {
      const box = document.getElementById("desktop-pane-" + id)?.getBoundingClientRect();
      return box && Object.keys(expected).every(key => Math.abs(box[key] - expected[key]) < 1);
    }, { id: instances[i].id, expected });
  };
  const capture = async name => {
    if (process.env.CAGE_TEST_CAPTURE) await page.screenshot({ path: process.env.CAGE_TEST_CAPTURE + name + ".png" });
  };
  const startCount = starts.length;
  const canvas = await pane(1).locator("canvas").elementHandle();
  await row(0).hover();
  await badge(0).waitFor();
  await row(1).click();
  await screen(0).hover();
  await badge(1).waitFor();
  assert.equal(await row(1).getAttribute("aria-pressed"), "true");
  assert.equal(await pane(1).getAttribute("data-focused"), "true");
  await capture("identify");
  await row(1).click();
  await badge(1).waitFor({ state: "hidden" });
  await row(0).press("Enter");
  assert.equal(await pane(1).getAttribute("data-focused"), "true");
  await row(0).press("Escape");
  await badge(0).waitFor({ state: "hidden" });
  assert.equal(starts.length, startCount, "identifying a pane activated an account");
  const scan = nav.getByRole("button", { name: "识别所有分屏" });
  await scan.hover();
  for (const i of [0, 1]) await badge(i).waitFor();
  await screen(1).hover();
  await badge(0).waitFor({ state: "hidden" });
  assert.ok(await canvas.isVisible());
  await drag(row(2), 1, .5, .9, true);
  assert.ok(!starts.includes(instances[2].id), "canceling a preview started the instance");
  await drag(row(2), 1, .5, .9);
  await page.getByText("窗口切换失败", { exact: true }).first().waitFor();
  assert.equal(await visible.count(), 2, "a failed start changed the split");
  failLaunch = false;
  await place(row(2), 2, 1, .5, .9);
  const left = await pane(0).boundingBox(), right = await pane(1).boundingBox(), below = await pane(2).boundingBox();
  assert.ok(left.height > right.height && right.x === below.x && right.y < below.y);
  await capture("three");
  await place(row(3), 3, 0, .5, .9);
  assert.equal(await visible.count(), 4);
  const original = await pane(2).locator("canvas").elementHandle();
  await capture("four");
  const sidebarBox = await nav.boundingBox();
  const restore = i => actions(i).getByRole("button", { name: "还原分屏" });
  const hint = page.getByRole("tooltip").filter({ hasText: "还原分屏" });
  await row(0).hover();
  await actions(0).getByRole("button", { name: "放大到工作区" }).click();
  await pane(2).waitFor({ state: "hidden" });
  await row(1).click();
  await pane(1).waitFor();
  assert.equal(await visible.count(), 1);
  assert.deepEqual(await nav.boundingBox(), sidebarBox);
  assert.equal(await restore(1).count(), 1, "restore belongs on the zoomed instance row");
  assert.equal(await nav.getByRole("button", { name: "还原分屏" }).count(), 1);
  await restore(1).hover();
  await hint.waitFor();
  assert.deepEqual(await nav.boundingBox(), sidebarBox);
  await screen(1).hover();
  await hint.waitFor({ state: "hidden" });
  await row(1).press(process.env.CAGE_TEST_BROWSER === "webkit" ? "Alt+Tab" : "Tab");
  await hint.waitFor();
  await restore(1).press("Enter");
  await pane(0).waitFor();
  const mask = value => page.evaluate(hidden => {
    localStorage.setItem("cage-hide-claude-account-names", hidden ? "1" : "0");
    window.dispatchEvent(new StorageEvent("storage", { key: "cage-hide-claude-account-names" }));
  }, value);
  await mask(true);
  await scan.hover();
  await badge(2).getByText(/Claude 账号/).waitFor();
  assert.doesNotMatch(await page.locator(".desktop-canvas").innerHTML(), /设计|开发|测试|文档/);
  await mask(false);
  await scan.hover();
  await badge(2).getByText("测试").waitFor();
  await capture("all");
  const grid = await Promise.all(instances.map((_, i) => pane(i).boundingBox()));
  const start = await row(2).boundingBox();
  await page.mouse.move(start.x + 30, start.y + 16);
  await page.mouse.down();
  await page.mouse.move(grid[2].x + 150, grid[2].y + 100, { steps: 8 });
  await page.locator(".desktop-ghost canvas").waitFor();
  const zone = await page.locator(".desktop-zoom-target").boundingBox();
  await page.mouse.move(zone.x + zone.width / 2, zone.y + zone.height / 2, { steps: 6 });
  await preview.waitFor();
  await page.mouse.up();
  await pane(1).waitFor({ state: "hidden" });
  assert.equal(await visible.count(), 1);
  assert.ok(await original.isVisible());
  await row(2).hover();
  await restore(2).click();
  await pane(1).waitFor();
  assert.deepEqual(await Promise.all(instances.map((_, i) => pane(i).boundingBox())), grid);
  // The viewer scales its canvas asynchronously after the pane becomes visible.
  await pane(1).locator("canvas").waitFor();
  assert.ok(await canvas.isVisible(), "zoom disconnected another account");
  await place(row(3), 3, 2, .5, .5);
  assert.equal(await visible.count(), 4);
  assert.deepEqual(await pane(2).boundingBox(), grid[3]);
  assert.ok(await original.isVisible(), "a swap remounted the viewer");
  await place(row(3), 3, 2, .5, .5);
  await place(row(3), 3, 2, .95, .5);
  await close(3);
  await place(row(2), 2, 1, .9, .5);
  const widths = await visible.evaluateAll(nodes => nodes.map(node => node.getBoundingClientRect().width));
  assert.equal(widths.length, 3);
  assert.ok(Math.max(...widths) - Math.min(...widths) <= 1);
  await capture("columns");
  const divider = page.locator(".desktop-canvas .terminal-divider").first();
  const before = await pane(0).boundingBox();
  await divider.press("ArrowRight");
  assert.ok((await pane(0).boundingBox()).width > before.width);
  const grip = await divider.boundingBox();
  await page.mouse.move(grip.x + grip.width / 2, grip.y + 50);
  await page.mouse.down();
  await page.mouse.move(grip.x - 35, grip.y + 50, { steps: 4 });
  await page.mouse.up();
  await page.waitForFunction(width => document.getElementById("desktop-pane-default").getBoundingClientRect().width < width, before.width);
  await place(row(1), 1, 0, .5, .9);
  await place(row(2), 2, 1, .5, .9);
  const heights = await visible.evaluateAll(nodes => nodes.map(node => node.getBoundingClientRect().height));
  assert.equal(heights.length, 3);
  assert.ok(Math.max(...heights) - Math.min(...heights) <= 1);
  await capture("rows");
  await close(1);
  await close(2);
  await close(0);
  await visible.waitFor({state: "hidden"});
  await row(3).click();
  await pane(3).locator("canvas").waitFor();
  await place(row(1), 1, 3, .5, .5);
  assert.equal(await visible.count(), 1);
  await place(row(3), 3, 1, .92, .5);
  await page.evaluate(() => window.cageWorkbenchAction("closeTab"));
  await pane(3).waitFor({ state: "hidden" });
  assert.ok(await pane(1).isVisible());
  assert.deepEqual(stops, []);
  assert.deepEqual(errors, []);
  console.log("PASS: four Desktop displays, preview, cancel, nested layout, swap, zoom, resize, focus, masking and view-only close");
} finally {
  await browser.close();
  await display.close();
}
