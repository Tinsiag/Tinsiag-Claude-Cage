import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";
import { startDisplay } from "./rfb-wire-fixture.mjs";

// The display can accept input and resize requests before sending pixels.
// Exercise the actual RFB parser, including a metadata-only framebuffer update.
for (const independent of [false, true]) {
  let stall = false, pending = false;
  const display = await startDisplay(process.env.CAGE_UI_URL || "http://127.0.0.1:5198", {
    onFrameRequest() {}, // Send pixels only while the viewer requests updates.
    // Only the stalled read reaches this server. Observe cancellation on
    // the wire instead of just checking that the UI ignored a late result.
    onCredentials(response) {
      pending = true;
      response.once("close", () => { pending = false; });
    },
  });
  display.pauseFrames(true);
  const account = { id: "1234567890abcdef12345678", account_id: "a".repeat(24), number: 1, label: "工作账号", running: true };
  const prefix = independent ? "/api/desktop-instances" : "/api/claude-desktop";
  const screen = independent ? ".account-desktop-screen" : ".claude-desktop-view .remote-canvas";
  const actions = [];
  let fixture;
  try {
    fixture = await createWorkbench({
      mockWebSockets: false, url: display.url,
      async beforeNavigate(page, state) {
        await page.clock.install();
        state.status.vm_running = state.status.ready = true;
        state.status.account_desktops_supported = independent;
        state.status.desktop_catalog_revision = 1;
        return page.route(`**${prefix}**`, route => {
          const path = new URL(route.request().url()).pathname;
          if (path.endsWith("/vnc-credentials")) return stall ? route.continue() : route.fulfill({ json: { password: "fixture" } });
          if (path.endsWith("/resize")) return route.fulfill({ json: { ok: true } });
          if (route.request().method() === "POST") actions.push(path);
          if (independent) return route.fulfill({ json: { supported: true, instances: [account], accounts: [], redirects: {} } });
          return route.fulfill({ json: { installed: true, running: true, managed: true, version: "fixture" } });
        });
      },
    });
    const { page, errors } = fixture;
    page.setDefaultTimeout(5000);
    await page.getByRole("button", { name: "Claude Desktop", exact: true }).click();
    const canvas = page.locator(screen + " canvas");
    const waitWidth = width => page.waitForFunction(({ screen, width }) =>
      document.querySelector(screen + " canvas")?.width === width, { screen, width });
    await waitWidth(640);
    display.resetVideo();
    display.copyPixel(0, 0, 1, 1);
    display.resize({ width: 704, height: 480 });
    await waitWidth(704);
    await page.clock.fastForward(30000);
    const retry = page.getByRole("button", { name: independent ? "重新连接" : "重新连接画面", exact: true });
    assert.equal(display.stats.frames, 0);
    assert.equal(display.stats.connections, 1);
    await retry.waitFor().catch(() => assert.fail("handshake and resize alone left a blank pane without a reconnect button"));
    if (independent) {
      const offset = await page.locator(".account-desktop-connection").evaluate(message => {
        const box = message.getBoundingClientRect(), pane = message.parentElement.getBoundingClientRect();
        return [box.x + box.width / 2 - pane.x - pane.width / 2, box.y + box.height / 2 - pane.y - pane.height / 2].map(Math.abs);
      });
      assert.ok(Math.max(...offset) < 2, "the connection state is not in the middle of the pane");
    }
    const oldCanvas = await canvas.elementHandle();
    await retry.click();
    await oldCanvas.waitForElementState("hidden");
    await waitWidth(704);
    // A black data rect is a real update. No color heuristic or periodic
    // traffic should be required to dismiss the overlay.
    display.sendPixel(0, 0, [0, 0, 0]);
    await retry.waitFor({ state: "hidden" });
    display.sendPixel(0, 0, [23, 44, 55]);
    await page.waitForFunction(screen => {
      const canvas = document.querySelector(screen + " canvas");
      return canvas?.width && canvas.getContext("2d").getImageData(0, 0, 1, 1).data[0] > 0;
    }, screen);
    await page.clock.fastForward(30000);
    assert.ok(await canvas.isVisible());
    assert.equal(display.stats.connections, 2);
    assert.equal(display.stats.closed, 1);
    const visible = value => page.evaluate(value => {
      window.cageWindowVisible = value;
      window.dispatchEvent(new Event("cage-window-visibility"));
    }, value);
    const waitPending = async expected => {
      for (let i = 0; i < 80 && pending !== expected; i++) await page.waitForTimeout(20);
      assert.equal(pending, expected, expected ? "no credential request" : "hidden pane kept its credential request open");
    };
    // A quick space change keeps the existing pixels but stops requesting
    // more. Coming back cancels expiry, even when we hide again soon.
    const kept = await canvas.elementHandle();
    await page.locator(screen + " textarea").focus();
    await page.keyboard.down("ArrowLeft");
    display.pauseFrames(false);
    await visible(false);
    await page.waitForTimeout(200); // allow the outstanding frame to arrive
    await page.keyboard.up("ArrowLeft");
    await page.keyboard.press("ArrowRight");
    const paused = display.stats.frames;
    await page.clock.fastForward(59000);
    await page.waitForTimeout(150);
    assert.deepEqual(display.stats.keys.filter(k => k.symbol === 0xff51).map(k => k.down), [true, false]);
    assert.ok(!display.stats.keys.some(k => k.symbol === 0xff53), "hidden Desktop accepted input");
    assert.equal(display.stats.frames, paused, "hidden Desktop kept receiving frames");
    assert.ok(await kept.evaluate(c => c.isConnected && c.width === 704), "hidden Desktop lost its canvas");
    await visible(true);
    for (let i = 0; i < 50 && display.stats.frames === paused; i++) await page.waitForTimeout(20);
    assert.ok(display.stats.frames > paused, "returning did not resume updates");
    assert.equal(display.stats.connections, 2, "quick return repeated the handshake");
    display.pauseFrames(true);

    await visible(false);
    await page.waitForTimeout(100);
    await page.clock.fastForward(2000);
    assert.ok(await kept.evaluate(c => c.isConnected), "the previous expiry closed the new session");
    await page.clock.fastForward(58000);
    await canvas.waitFor({ state: "detached" });
    assert.equal(await kept.evaluate(c => c.width), 0, "expired display retained its backing store");
    stall = true;
    await visible(true);
    await waitPending(true);
    await visible(false);
    await waitPending(false);
    stall = false;
    await visible(true);
    await waitWidth(704);
    display.sendPixel(0, 0, [89, 0, 0]);
    await page.waitForFunction(screen =>
      document.querySelector(screen + " canvas")?.getContext("2d").getImageData(0, 0, 1, 1).data[0] === 89, screen);
    await page.clock.fastForward(10000);
    assert.equal(display.stats.connections, 3, "the cancelled request retried over the new view");
    assert.equal(display.stats.closed, 2);
    assert.ok(!await retry.isVisible());
    await visible(false);
    await page.waitForTimeout(100);
    display.disconnectViewer(independent ? prefix + "/" + account.id + "/vnc" : prefix + "/vnc");
    await canvas.waitFor({ state: "detached" });
    await page.clock.fastForward(10000);
    assert.equal(display.stats.connections, 3, "hidden Desktop reconnected without a viewer");
    display.pauseFrames(false);
    await visible(true);
    await waitWidth(704);
    assert.equal(display.stats.connections, 4);
    assert.deepEqual(actions, independent ? [prefix + "/" + account.id + "/start"] : []);
    assert.deepEqual(errors, []);
    console.log(independent ? "Account" : "Default", "Desktop recovered pixels after manual reconnect and cancelled pending credentials before resuming with fresh pixels.");
  } finally {
    await fixture?.browser.close();
    await display.close();
  }
}
