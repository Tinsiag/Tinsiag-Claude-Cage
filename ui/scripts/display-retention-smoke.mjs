// Moves between a browser, the default Claude Desktop and a terminal. A display
// that was open a moment ago must return without another handshake.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";
import { startDisplay } from "./rfb-wire-fixture.mjs";

const frames = new Map();
const display = await startDisplay(process.env.CAGE_UI_URL || "http://127.0.0.1:5198", {
  rejectFrameReuse: true,
  onFrameRequest(path) { frames.set(path, (frames.get(path) || 0) + 1); },
});
const instance = {
  id: "1234567890abcdef12345678", account_id: "1".repeat(24), number: 1, label: "个人", generation: 1,
  url: "https://example.org/", browser_profile: true, browser_standalone: true, browser_only: true, running: true,
};
const { page, browser, errors } = await createWorkbench({
  url: display.url, mockWebSockets: false,
  beforeNavigate: async (page, state) => {
    await page.clock.install();
    state.status.vm_running = state.status.ready = state.status.account_desktops_supported = true;
    state.terminals = [{ id: "one", kind: "shell", title: "切换终端", workspace: state.settings.workspace, generation: 1 }];
    await page.route("**/api/desktop-instances", route => route.fulfill({ json: {
      supported: true, redirects: {},
      instances: [{ id: "default", label: "默认 Desktop", running: true }, instance],
      accounts: [{ id: instance.account_id, label: instance.label, number: 1 }],
    } }));
    await page.route("**/api/desktop-instances/*/browser", route => route.fulfill({ json: { running: false } }));
    await page.route("**/api/desktop-instances/*/vnc-credentials", route =>
      route.fulfill({ json: { native_input: false, display_scale: 1 } }));
    await page.route("**/api/claude-desktop", route =>
      route.fulfill({ json: { installed: true, running: true, managed: true, version: "fixture" } }));
    await page.route("**/api/claude-desktop/vnc-credentials", route => route.fulfill({ json: { password: "fixture" } }));
  },
});
try {
  page.setDefaultTimeout(6000);
  const viewers = [];
  page.on("websocket", socket => {
    const url = new URL(socket.url());
    if (url.pathname.endsWith("/vnc")) viewers.push([url.pathname, url.searchParams.get("frames"), Date.now()]);
  });
  const paths = { browser: "/api/desktop-instances/" + instance.id + "/vnc", desktop: "/api/claude-desktop/vnc" };
  const links = {
    browser: page.locator(".browser-nav .sidebar-link").first(),
    desktop: page.locator(".account-desktop-nav:not(.browser-nav) .sidebar-link").first(),
    terminal: page.locator(".sidebar-tab", { hasText: "切换终端" }).getByRole("tab"),
  };
  const panes = { browser: page.locator("#desktop-pane-" + instance.id), desktop: page.locator("#desktop-pane-default") };
  const show = async name => {
    await links[name].click();
    await panes[name].locator("canvas").waitFor();
    await panes[name].locator(".account-desktop-message, .view-overlay").waitFor({ state: "hidden" });
    assert.equal(await page.locator(".account-desktop-pane:visible").count(), 1);
    return panes[name].locator("canvas").elementHandle();
  };
  const same = async (canvas, name) => {
    await show(name);
    assert.ok(await canvas.isVisible(), "returning to the " + name + " replaced its display");
  };
  const quiet = async name => {
    await page.waitForTimeout(150);
    const seen = frames.get(paths[name]);
    await page.waitForTimeout(250);
    assert.equal(frames.get(paths[name]), seen, "the hidden " + name + " kept requesting frames");
  };

  // The environment cannot reuse frames. The ordinary stream follows at once,
  // without the pause that an interrupted connection needs.
  const original = { browser: await show("browser") };
  assert.deepEqual(viewers.map(([path, mode]) => [path, mode]), [[paths.browser, "copy"], [paths.browser, null]]);
  assert.ok(viewers[1][2] - viewers[0][2] < 700, "the ordinary stream waited for a retry delay");

  original.desktop = await show("desktop");
  await quiet("browser");
  await same(original.browser, "browser");
  await quiet("desktop");
  await same(original.desktop, "desktop");
  const resumed = frames.get(paths.desktop);
  await page.waitForTimeout(300);
  assert.ok(frames.get(paths.desktop) > resumed, "the Desktop did not resume drawing");
  // Work in a terminal for a few minutes, with both displays behind it.
  await links.terminal.click();
  await original.desktop.waitForElementState("hidden");
  await quiet("desktop");
  await page.clock.fastForward("04:00");
  await same(original.browser, "browser");
  await same(original.desktop, "desktop");
  assert.equal(viewers.length, 3, "switching views repeated a display handshake");

  // Both are released after a longer absence. The browser remembers which
  // stream worked.
  await links.terminal.click();
  await page.clock.fastForward("05:30");
  for (const name of ["browser", "desktop"])
    await page.waitForFunction(canvas => !canvas.isConnected && !canvas.width, original[name]);
  await show("browser");
  assert.deepEqual(viewers.slice(3).map(([path, mode]) => [path, mode]), [[paths.browser, null]]);
  assert.deepEqual(errors, []);
  console.log("PASS: browser, Claude Desktop and terminal round trips keep their displays");
} finally {
  await browser.close();
  await display.close();
}

// Enlarging one pane of a split hides the others for as long as it lasts. The
// default Desktop then waits like an account's, without frames or a new
// handshake, also after the time a display behind another view is kept.
{
  const frames = { default: 0 };
  const display = await startDisplay(process.env.CAGE_UI_URL || "http://127.0.0.1:5198", {
    frameInterval: 300,
    onFrameRequest(path) { if (path.startsWith("/api/claude-desktop/")) frames.default++; },
  });
  const instances = ["default", "1234567890abcdef12345678"].map((id, i) => ({
    id, label: ["设计", "开发"][i], number: i + 1, account_id: String(i + 1).repeat(24),
    running: true, generation: 1, browser_profile: i > 0,
  }));
  const { page, browser, errors } = await createWorkbench({
    url: display.url, mockWebSockets: false,
    beforeNavigate: async (page, state) => {
      await page.clock.install();
      state.status.vm_running = state.status.ready = state.status.account_desktops_supported = true;
      await page.route("**/api/desktop-instances", route => route.fulfill({ json: {
        supported: true, instances, accounts: instances.map(({ account_id: id, label, number }) => ({ id, label, number })),
      } }));
      await page.route("**/api/claude-desktop", route => route.fulfill({ json: { installed: true, running: true, managed: true } }));
      await page.route("**/api/**/vnc-credentials", route => route.fulfill({ json: { display_scale: 1, native_input: false } }));
      await page.route("**/api/desktop-instances/*/start", route => route.fulfill({ json: { running: false } }));
    },
  });
  try {
    page.setDefaultTimeout(8000);
    let handshakes = 0;
    page.on("websocket", socket => { if (new URL(socket.url()).pathname === "/api/claude-desktop/vnc") handshakes++; });
    const nav = page.getByRole("navigation", { name: "主导航" });
    await nav.getByRole("button", { name: "Claude Desktop", exact: true }).click();
    const row = i => nav.locator(".account-desktop-nav:not(.browser-nav) .account-desktop-list .sidebar-link").nth(i);
    const pane = i => page.locator("#desktop-pane-" + instances[i].id);
    const action = async (i, name) => {
      await row(i).hover();
      await row(i).locator("..").getByRole("group").getByRole("button", { name }).click();
    };
    await row(0).click();
    await pane(0).locator("canvas").waitFor();
    await action(1, "并排打开");
    await pane(1).locator("canvas").waitFor();
    await pane(1).locator(".account-desktop-message").waitFor({ state: "hidden" });
    const canvas = await pane(0).locator("canvas").elementHandle();
    assert.equal(handshakes, 1);
    await action(1, "放大到工作区");
    await pane(0).waitFor({ state: "hidden" });
    await page.waitForTimeout(400);
    const seen = frames.default;
    await page.waitForTimeout(900);
    assert.equal(frames.default, seen, "the hidden default Desktop kept requesting frames");
    await page.clock.fastForward("06:00");
    await page.waitForTimeout(300);
    await action(1, "还原分屏");
    await pane(0).waitFor();
    assert.ok(await canvas.isVisible(), "enlarging another pane replaced the default Desktop");
    await page.waitForTimeout(700);
    assert.ok(frames.default > seen, "the default Desktop did not resume drawing");
    assert.equal(handshakes, 1, "restoring the split repeated a display handshake");
    assert.deepEqual(errors, []);
    console.log("PASS: a split keeps the default Desktop while another pane is enlarged");
  } finally {
    await browser.close();
    await display.close();
  }
}
