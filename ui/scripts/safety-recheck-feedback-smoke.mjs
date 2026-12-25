import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const { browser, page, state, errors } = await createWorkbench();
page.setDefaultTimeout(8000);
const panel = page.getByRole("dialog", { name: "网络与隔离检查" });
const recheck = panel.getByRole("button", { name: "重新检测", exact: true });
const checking = panel.getByRole("button", { name: "检查进行中", exact: true });
let releaseCheck, releaseTabs;
let checkGate = new Promise(resolve => { releaseCheck = resolve; });
const tabsGate = new Promise(resolve => { releaseTabs = resolve; });
let checks = 0, stalledTabs = 0, reply;
try {
  Object.assign(state.status, {
    ready: true, vm_running: true, job: { id: "earlier", kind: "start", running: false },
    safety: { gate: { mode: "closed", reason: "代理节点无法连接" } },
  });
  state.terminals = [
    { id: "one", kind: "shell", title: "终端甲", workspace: state.settings.workspace, generation: 1 },
    { id: "two", kind: "shell", title: "终端乙", workspace: state.settings.workspace, generation: 2 },
  ];
  await page.route("**/api/safety/check", async route => {
    checks++;
    await checkGate;
    await route.fulfill(reply);
  });
  await page.reload();
  // Row actions appear on hover, so role queries skip them.
  const pin = page.locator(".sidebar-tab", { hasText: "终端甲" }).locator('button[aria-label="置顶"]');
  await pin.waitFor({ state: "attached" });
  await page.locator(".status-bar").getByRole("button", { name: "外网已关闭" }).click();

  // The click shows at once, before the controller answers. Further clicks
  // send nothing.
  reply = { status: 503, contentType: "text/plain; charset=utf-8", body: "测试请求失败" };
  await recheck.evaluate(button => { button.click(); button.click(); button.click(); });
  await checking.waitFor({ timeout: 300 });
  assert.equal(await checking.isDisabled(), true);
  assert.equal(checks, 1, "repeated clicks sent more than one request");
  releaseCheck();
  await panel.getByText("测试请求失败", { exact: true }).waitFor();
  assert.equal(await recheck.isEnabled(), true, "a failed request must allow a retry");

  // Progress keeps arriving while the browser tab list does not answer.
  await page.route("**/api/browser/tabs", async route => {
    stalledTabs++;
    await tabsGate;
    await route.fulfill({ json: { tabs: [], active: "" } });
  });
  await page.reload();
  await page.locator(".status-bar").getByRole("button", { name: "外网已关闭" }).click();
  await recheck.waitFor();
  assert.equal(stalledTabs, 1);
  const job = { id: "check", kind: "safety", running: true, message: "正在检查代理出口和环境隔离…" };
  reply = { json: job };
  checkGate = new Promise(resolve => { releaseCheck = resolve; });
  // An idle status requested before the job was accepted arrives after it.
  let releaseStatus, sawStatus;
  const statusGate = new Promise(resolve => { releaseStatus = resolve; });
  const statusRequested = new Promise(resolve => { sawStatus = resolve; });
  const idle = structuredClone(state.status);
  await page.route("**/api/status", async route => {
    sawStatus();
    await statusGate;
    await route.fulfill({ json: idle });
  }, { times: 1 });
  await statusRequested;
  await recheck.click();
  await checking.waitFor({ timeout: 300 });
  state.status.job = { ...job, message: "正在核验静态 IP 或动态地区范围…" };
  const accepted = page.waitForResponse("**/api/safety/check");
  releaseCheck();
  await accepted;
  await panel.locator(".save-note").getByText(job.message, { exact: true }).waitFor({ timeout: 300 });
  const started = Date.now();
  releaseStatus();
  await panel.locator(".save-note").getByText(state.status.job.message, { exact: true }).waitFor({ timeout: 1000 });
  assert.ok(Date.now() - started < 1000, "progress waited for the next poll");
  assert.equal(await checking.isDisabled(), true, "an older idle status ended the check");
  assert.equal(stalledTabs, 1, "a second tab request started while the first was pending");
  releaseTabs();

  // A network check leaves local edits and open terminals available.
  await panel.getByRole("button", { name: "关闭" }).first().click();
  await page.getByRole("heading", { name: "检查联网条件", exact: true }).waitFor();
  assert.equal(await pin.isEnabled(), true, "pinning a terminal needs no environment operation");
  state.status.job = { id: "proxy", kind: "proxy", running: true, message: "正在应用代理节点…" };
  await page.getByRole("heading", { name: "正在准备 Cage 环境", exact: true }).waitFor();
  assert.equal(await pin.isDisabled(), true, "other operations still lock the sidebar");

  state.status.job = { id: "proxy", kind: "proxy", running: false };
  await page.getByRole("heading", { name: "Cage 环境已就绪", exact: true }).waitFor();
  assert.deepEqual(errors, []);
  console.log("PASS: immediate feedback; one request for repeated clicks; retry after failure; progress during a stalled tab list and a stale status; local edits during a network check.");
} finally {
  releaseCheck();
  releaseTabs();
  await browser.close();
}
