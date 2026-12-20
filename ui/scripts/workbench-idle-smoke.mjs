import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

// A native shell may report an occluded window while the page still has
// document.visibilityState === "visible". Keep time under the test's control.
const { browser, page, state, errors } = await createWorkbench({
  beforeNavigate: async (page, state) => {
    state.status.ready = state.status.vm_running = true;
    await page.clock.install();
    await page.addInitScript(() => {
      window.EventSource = class extends EventTarget {
        constructor(url) {
          super();
          if (url.includes("/browser/events")) window.browserEvents = this;
          queueMicrotask(() => this.onopen?.());
        }
        close() {}
      };
    });
  },
});
const visible = value => page.evaluate(value => {
  window.cageWindowVisible = value;
  window.dispatchEvent(new Event("cage-window-visibility"));
}, value);
const vault = () => state.requests.filter(r => r.path === "/vault/browser");
const probes = () => state.requests.filter(r => r.path === "/proxy/delay");
const latency = page.locator(".status-latency");
page.setDefaultTimeout(6000);
async function showTabs(...tabs) {
  await page.evaluate(tabs => {
    window.browserEvents.onmessage({ data: JSON.stringify({ tabs, active: tabs[0].id }) });
  }, tabs);
  await Promise.all([page.waitForResponse("**/api/account"), page.clock.fastForward(3000)]);
}
try {
  await latency.filter({ hasText: "延迟不可用" }).waitFor();
  assert.equal(probes().length, 1);
  await visible(false);
  await page.locator(".status-latency:disabled").waitFor();
  await Promise.all([page.waitForResponse("**/api/account"), page.clock.fastForward(32000)]);
  assert.equal(probes().length, 1, "a hidden status bar must not measure the proxy");
  assert.equal(vault().length, 0, "the idle workbench has no page that can fill passwords");
  await Promise.all([page.waitForResponse("**/api/proxy/delay"), visible(true)]);
  assert.equal(probes().length, 2, "refresh an overdue measurement when the window returns");
  await latency.filter({ hasText: "延迟不可用" }).waitFor();
  await visible(false);
  await page.locator(".status-latency:disabled").waitFor();
  await page.clock.fastForward(2000);
  await visible(true);
  await latency.filter({ hasText: "延迟不可用" }).waitFor();
  await Promise.all([page.waitForResponse("**/api/account"), page.clock.fastForward(5000)]);
  assert.equal(probes().length, 2, "a short interruption must preserve the measurement deadline");
  await Promise.all([page.waitForResponse("**/api/proxy/delay"), latency.click()]);
  assert.equal(probes().length, 3, "a manual check must bypass the automatic interval");
  const editor = { id: "editor", title: "Project", kind: "editor", workspace: state.settings.workspace, url: "http://127.0.0.1:18080/" };
  await showTabs(editor);
  await showTabs({ id: "login", kind: "web", login: true, url: "https://login.example.test" });
  await showTabs({ id: "private", kind: "web", incognito: true, url: "https://private.example.test" });
  assert.equal(vault().length, 0, "editor, sign-in and private tabs must not request passwords");
  // Older controllers can still expose ordinary web tabs. They need the
  // existing lease, including while a different tab is briefly in front.
  const web = { id: "web", kind: "web", url: "https://mail.example.test" };
  await Promise.all([page.waitForResponse("**/api/vault/browser"), showTabs(web)]);
  assert.ok(vault().some(r => r.body?.action === "status" && r.body.tab === "web"));
  await Promise.all([page.waitForResponse("**/api/vault/browser"), showTabs(editor, web)]);
  assert.ok(vault().some(r => r.body?.tab === "editor"));
  await showTabs(editor);
  const closed = vault().length;
  await Promise.all([page.waitForResponse("**/api/account"), page.clock.fastForward(5000)]);
  assert.equal(vault().length, closed, "closing the last web tab must stop lease renewal");
  assert.deepEqual(errors, []);
} finally {
  await browser.close();
}
