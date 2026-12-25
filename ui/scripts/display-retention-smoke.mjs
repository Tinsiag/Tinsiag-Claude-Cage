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
