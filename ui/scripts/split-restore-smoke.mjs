import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";
import { encodeStoredTerminalLayout, terminalLayoutScope } from "../src/workspace-layout-state.mjs";
import { splitTerminal } from "../src/terminal-splits.mjs";

// Another window saved a split, but the first response in this one predates B.
let key, saved;
const { page, state, browser, errors } = await createWorkbench({
  beforeNavigate: async (page, state) => {
    state.status.ready = state.status.vm_running = true;
    state.terminals = ["a", "c"].map(id => ({ id, title: id, workspace: state.settings.workspace }));
    const scope = terminalLayoutScope(state.status, "cage-terminal-splits");
    key = "cage-terminal-splits:" + encodeURIComponent(scope);
    saved = encodeStoredTerminalLayout(scope, splitTerminal([], "terminal:a", "terminal:b", "right", "peer"));
    await page.addInitScript(({ key, saved }) => {
      localStorage.setItem(key, saved);
      localStorage.setItem("cage-active", "terminal:a");
    }, { key, saved });
    await page.clock.install();
  },
});
const tab = name => page.getByRole("tab", { name, exact: true });
const poll = () => Promise.all([page.waitForResponse("**/api/terminals"), page.clock.fastForward(4000)]);
const groups = () => page.evaluate(key => JSON.parse(localStorage.getItem(key)).groups.length, key);
page.setDefaultTimeout(6000);
try {
  await tab("a").waitFor();
  await page.evaluate(() => window.dispatchEvent(new Event("focus")));
  await tab("c").click();
  await tab("a").click();
  state.terminals.push({ id: "b", title: "b", workspace: state.settings.workspace });
  await poll();
  await tab("b").waitFor();
  assert.equal(await groups(), 1, "focus and tab changes must not erase another window's split");
  await page.locator('[data-terminal-pane="terminal:b"]:visible').waitFor();
  state.terminals.pop();
  await poll();
  await page.waitForFunction(key => JSON.parse(localStorage.getItem(key)).groups.length === 0, key);

  // A peer write arriving *during* a request must outlive its old response.
  const started = Promise.withResolvers(), resume = Promise.withResolvers();
  await page.route("**/api/terminals", async route => {
    started.resolve();
    await resume.promise;
    await route.fulfill({ json: state.terminals });
  }, { times: 1 });
  const inFlight = poll();
  await started.promise;
  await page.evaluate(({ key, saved }) => {
    localStorage.setItem(key, saved);
    window.dispatchEvent(new StorageEvent("storage", { key, newValue: saved }));
  }, { key, saved });
  await tab("c").click();
  resume.resolve();
  await inFlight;
  await tab("a").click();
  assert.equal(await groups(), 1);
  // Even an unchanged list is conclusive when the request began after the write.
  await poll();
  await page.waitForFunction(key => JSON.parse(localStorage.getItem(key)).groups.length === 0, key);
  assert.deepEqual(errors, []);
  console.log("Peer split survived a stale list and focus changes, then closed with the terminal");
} finally { await browser.close(); }
