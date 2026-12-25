// Updating packages takes minutes. The settings page must say so at once,
// follow the operation, and keep clicks ahead of slow environment reads.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const { browser, page, state, errors } = await createWorkbench();
const counts = { versions: 0, desktop: 0, jobs: 0 };
let releaseTools, versionsDelay = 0;
await page.route("**/api/environment/versions", async route => {
  counts.versions++;
  if (versionsDelay) await new Promise(resolve => setTimeout(resolve, versionsDelay));
  await route.fulfill({ json: {
    vm_running: true, controller: { version: "0.2.0" }, components: { status: "current", update_required: false },
    tools: { claude: { current: "1.0.0", required: "1.0.0" } }, tools_update_allowed: true,
  } });
});
await page.route("**/api/claude-desktop", route => { counts.desktop++; return route.fulfill({ json: { installed: true, running: false, version: "4.4212.0" } }); });
await page.route("**/api/agent/jobs/**", route => { counts.jobs++; return route.fulfill({ json: state.status.job }); });
const job = (id, kind, message) => ({ id, kind, running: true, message, log: "Get:1 package\n" });
await page.route("**/api/environment/tools", async route => {
  await new Promise(resolve => { releaseTools = resolve; });
  state.status.job = job("tools-1", "environment-tools", "正在更新 Firefox、编辑器和开发工具，工作台终端与磁盘保持运行…");
  await route.fulfill({ json: state.status.job });
});
await page.route("**/api/claude-desktop/update", route => {
  state.status.job = job("desktop-1", "claude-desktop-update", "正在关闭 Claude Desktop…");
  return route.fulfill({ json: state.status.job });
});
try {
  state.status.vm_running = state.status.ready = true;
  state.status.guest_system = "debian-13";
  await page.getByRole("button", { name: /^设置/ }).click();
  await page.getByRole("button", { name: "环境与恢复", exact: true }).click();
  const section = page.getByRole("region", { name: "环境版本" });
  const tools = section.getByRole("button", { name: "更新环境工具", exact: true });
  const progress = section.getByRole("status");
  await section.getByText("v4.4212.0", { exact: true }).waitFor();
  assert.equal(await progress.count(), 0);
  const reads = counts.versions;

  await tools.click();
  await page.getByRole("dialog").getByRole("button", { name: "更新工具", exact: true }).click();
  // The controller has not answered yet.
  await progress.getByText("正在处理…", { exact: true }).waitFor({ timeout: 1000 });
  assert.equal(await tools.isDisabled(), true);
  releaseTools();
  await progress.getByText(/正在更新 Firefox/).waitFor({ timeout: 1000 });
  state.status.job = { ...state.status.job, message: "正在重启浏览器与编辑器组件，工作台终端保持运行…" };
  await progress.getByText(/正在重启浏览器/).waitFor({ timeout: 4000 });
  assert.equal(counts.versions, reads, "the versions were read while the update started");
  await progress.getByRole("button", { name: "查看进度", exact: true }).click();
  await page.getByText("Get:1 package").first().waitFor();
  await page.keyboard.press("Escape");
  state.status.job = { ...state.status.job, running: false, error: "测试：下载失败" };
  await section.getByRole("alert").filter({ hasText: "下载失败" }).waitFor({ timeout: 4000 });
  await page.waitForTimeout(400);
  assert.equal(await section.getByRole("alert").filter({ hasText: "下载失败" }).count(), 1, "reading the versions removed the reason");
  assert.equal(await progress.count(), 0);
  assert.equal(counts.versions, reads + 1, "one read after the update");

  await section.getByRole("button", { name: "更新 Claude Desktop", exact: true }).click();
  await progress.getByText("正在关闭 Claude Desktop…", { exact: true }).waitFor({ timeout: 1000 });
  assert.equal(await section.getByRole("alert").count(), 0);
  state.status.job = { ...state.status.job, running: false, message: "已完成" };
  await progress.waitFor({ state: "detached", timeout: 4000 });
  assert.equal(counts.jobs, 0, "the workbench status already follows the operation");
  assert.deepEqual(errors, []);
  console.log("PASS: update feedback, progress, failure reason, one version read");
} finally {
  await browser.close();
}
