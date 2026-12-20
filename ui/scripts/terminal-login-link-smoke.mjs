// Click both link formats emitted by command-line tools in the production xterm.
import assert from "node:assert/strict";
import { startDisplay } from "./rfb-wire-fixture.mjs";
import { createWorkbench } from "./workbench-fixture.mjs";

for (const [format, base] of [
  ["printed", "https://claude.ai/oauth/authorize"],
  ["printed", "https://claude.com/cai/oauth/authorize"],
  ["OSC 8", "https://claude.com/cai/oauth/authorize"],
]) {
  const url = base + "?state=" + "fixture".repeat(22);
  const opened = [];
  const { browser, page, errors } = await createWorkbench({ mockWebSockets: false });
  try {
    await page.route("**/api/terminals/*/login-link", route => {
      opened.push(route.request().postDataJSON());
      return route.fulfill({ json: { id: "login-tab" } });
    });
    await page.routeWebSocket("**/api/**", socket => {
      if (!socket.url().includes("/terminals/")) return socket.close();
      socket.send(Buffer.from(format === "printed" ? url : `\x1b]8;;${url}\x07Open Claude\x1b]8;;\x07`));
    });
    await page.reload();
    await page.getByRole("button", { name: "启动 Cage 环境", exact: true }).click();
    await page.getByRole("button", { name: "新建终端", exact: true }).first().click();
    await page.getByRole("menuitem", { name: "普通终端", exact: true }).click();
    const row = page.locator(".xterm-rows > div").first();
    await row.filter({ hasText: format === "printed" ? new URL(url).host : "Open Claude" }).waitFor();
    const rect = await row.boundingBox();
    await page.mouse.move(rect.x + 20, rect.y + rect.height / 2);
    await page.waitForFunction(() => !!document.querySelector(".xterm-cursor-pointer"));
    assert.equal(opened.length, 0);
    await page.mouse.down();
    await page.mouse.up();
    await page.getByRole("tab", { name: /账号授权/ }).waitFor();
    assert.deepEqual(opened, [{ url }]);
    assert.equal(page.context().pages().length, 1);
    assert.deepEqual(errors, []);
  } finally { await browser.close(); }
}
console.log("Printed and OSC 8 authorization links open the guest login tab on click.");

// A native CLI can ask for a specific existing browser tab while the
// workbench is displaying settings. A repeated status poll must not steal
// focus again after the user has moved on.
const { browser, page, state, errors } = await createWorkbench();
try {
  await page.getByRole("button", { name: "启动 Cage 环境", exact: true }).click();
  const settings = page.getByRole("button", { name: "设置", exact: true });
  const groups = page.getByRole("navigation", { name: "设置分组" });
  await settings.click();
  await groups.waitFor();
  state.tabs.push({ id: "cli-login", kind: "web", title: "Claude", url: "https://claude.ai" });
  state.active = "cli-login";
  state.status.host_cli_browser = { id: "from-terminal", tab: "cli-login" };
  await groups.waitFor({ state: "hidden" });
  await page.getByRole("tab", { name: /Claude/, selected: true }).waitFor();
  await settings.click();
  await groups.waitFor();
  await page.waitForResponse(response => new URL(response.url()).pathname === "/api/browser/tabs");
  assert.ok(await groups.isVisible());
  state.tabs.push({ id: "cli-auth", kind: "web", title: "账号授权", url: "", login: true });
  state.active = "cli-auth";
  state.status.host_cli_browser = { id: "new-authorization" };
  await groups.waitFor({ state: "hidden" });
  await page.getByRole("tab", { name: /账号授权/, selected: true }).waitFor();
  assert.equal(page.context().pages().length, 1);
  assert.deepEqual(errors, []);
} finally { await browser.close(); }
console.log("Native CLI login focuses the guest tab once per request.");

// The actual workbench focuses the same xterm after automatic authorization
// or a manual return. A login completed after leaving the browser stays put.
for (const kind of ["shell", "claude"]) {
  const id = "1234567890abcdef12345678";
  const display = await startDisplay(process.env.CAGE_UI_URL || "http://127.0.0.1:5198", {
    sharedClipboard: true,
    onTabs(_id, send) {
      send(Buffer.from(JSON.stringify({ active: "auth", tabs: [{ id: "auth", kind: "web",
        title: "授权", url: "https://claude.com/" }] }) + "\n"));
      return () => {};
    },
  });
  const instance = { id, account_id: id, label: "项目", number: 1, generation: 3,
    browser_profile: true, browser_only: true, running: true };
  const { browser, page, state, errors } = await createWorkbench({
    url: display.url, mockWebSockets: false,
    beforeNavigate: async (page, state) => {
      state.status.vm_running = state.status.ready = state.status.account_desktops_supported = true;
      await page.addInitScript(() => {
        window.EventSource = class extends EventSource {
          constructor(url, options) {
            super(url, options);
            if (url.includes("/browser/events")) window.browserEvents = this;
          }
        };
      });
      await page.route("**/api/desktop-instances", route =>
        route.fulfill({ json: { supported: true, instances: [instance], accounts: [], redirects: {} } }));
      await page.route("**/api/desktop-instances/*/vnc-credentials", route =>
        route.fulfill({ json: { native_input: false, display_scale: 1, browser_tabs: true } }));
      await page.route("**/api/terminals", route => {
        if (route.request().method() !== "POST") return route.fallback();
        const terminal = { id: "source", kind, generation: 2, title: "原终端", workspace: state.settings.workspace };
        state.terminals = [terminal];
        return route.fulfill({ json: terminal });
      });
      const result = request => ({ desktop_instance_id: id, terminal_id: "source", login_request: request });
      await page.route("**/api/browser/open-link", route =>
        route.fulfill({ json: result(route.request().postDataJSON().id) }));
      await page.route("**/api/terminals/source/login-link", route => route.fulfill({ json: result("manual") }));
    },
  });
  try {
    page.setDefaultTimeout(9000);
    await page.getByRole("button", { name: /^在 .* 新建终端$/ }).first().click();
    await page.getByRole("menuitem", { name: "普通终端", exact: true }).click();
    await page.getByText("Terminal clipboard ready").first().waitFor();
    display.terminalOutput("\r\nhttps://claude.com/cai/oauth/authorize?state=example");
    const row = page.locator(".xterm-rows > div").filter({ hasText: "claude.com" }).first();
    await row.waitFor();
    const input = await page.locator(".xterm-helper-textarea").elementHandle();
    const back = page.getByRole("button", { name: "返回原终端" });
    const returned = async () => {
      await page.locator('[data-terminal-pane="terminal:source"] .xterm').waitFor();
      await page.waitForFunction(node => node === document.activeElement, input);
    };
    const open = async token => {
      await page.evaluate(token => window.browserEvents.dispatchEvent(new MessageEvent("browser-link",
        { data: JSON.stringify({ id: token }) })), token);
      await back.waitFor();
    };
    const rect = await row.boundingBox();
    await page.mouse.move(rect.x + 20, rect.y + rect.height / 2);
    await page.waitForFunction(() => !!document.querySelector(".xterm-cursor-pointer"));
    await page.mouse.click(rect.x + 20, rect.y + rect.height / 2);
    await back.click();
    await returned();
    await open("automatic");
    state.terminals[0].login_return = "automatic";
    await returned();
    await open("later");
    const nav = page.getByRole("navigation", { name: "主导航" });
    await nav.getByRole("button", { name: "Claude 账号管理", exact: true }).click();
    state.terminals[0].login_return = "later";
    await page.waitForResponse(r => new URL(r.url()).pathname === "/api/terminals");
    await page.getByRole("main", { name: "Claude 账号管理", exact: true }).waitFor();
    assert.deepEqual(errors, []);
    console.log(kind, "returned with keyboard focus and respected navigation");
  } catch (error) {
    console.error(errors, (await page.locator("body").innerText()).slice(0, 320));
    throw error;
  } finally { await browser.close(); await display.close(); }
}
