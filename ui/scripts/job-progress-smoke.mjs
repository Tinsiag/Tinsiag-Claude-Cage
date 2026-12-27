// Every long operation shows a bar: with a percentage once the controller
// knows one, and moving without one until then.
import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { createWorkbench } from "./workbench-fixture.mjs";

const { browser, page, state, errors } = await createWorkbench();
const capture = process.env.CAGE_TEST_CAPTURE;
const screenshot = async name => {
  if (!capture) return;
  await mkdir(capture, { recursive: true });
  await page.screenshot({ path: join(capture, `${name}.png`) });
};
const job = (percent, message, extra = {}) => ({ id: "job-1", kind: "settings", running: true, message, log: "start\n", ...(percent && { percent }), ...extra });
const value = bar => bar.getAttribute("aria-valuenow");
const reaches = async (bar, wanted) => {
  for (let i = 0; i < 40 && await value(bar) !== wanted; i++) await page.waitForTimeout(100);
  assert.equal(await value(bar), wanted);
};
try {
  const card = page.locator(".start-project-box");
  const bar = card.getByRole("progressbar");
  await card.waitFor();
  assert.equal(await bar.count(), 0, "an idle home page has no progress");
  const top = (await card.boundingBox()).y;

  state.status.job = job(0, "正在停止 Cage 环境…");
  await bar.waitFor({ timeout: 5000 });
  assert.equal(await value(bar), null, "an unknown position must stay indeterminate");
  state.status.job = job(37, "设置已保存，正在启动本机环境与共享文件…");
  await reaches(bar, "37");
  await card.getByText("37%", { exact: true }).waitFor();
  assert.equal((await card.boundingBox()).y, top, "the card moved");
  const box = await bar.boundingBox();
  assert.ok(box.width > 300 && box.height >= 4, JSON.stringify(box));
  await screenshot("home");
  await page.setViewportSize({ width: 560, height: 620 });
  assert.ok(await bar.evaluate(node => node.getBoundingClientRect().right <= innerWidth));
  await screenshot("home-small");
  await page.setViewportSize({ width: 1280, height: 850 });
  await page.getByRole("button", { name: "查看操作详情", exact: true }).click();
  await reaches(page.getByRole("dialog").getByRole("progressbar"), "37");
  await screenshot("details");
  await page.keyboard.press("Escape");

  // The settings page covers the home page and repeats the position.
  await page.getByRole("button", { name: /^设置/ }).click();
  const footer = page.locator(".settings-footer");
  await footer.getByText("37%", { exact: true }).waitFor();
  assert.equal(await footer.getByRole("progressbar").count(), 0, "the repeated bar is not read aloud");
  await screenshot("settings");
  state.status.job = { ...job(), running: false, message: "已完成" };
  await footer.waitFor({ state: "detached", timeout: 5000 });

  // Next to a terminal the status bar shows the position, and the panel
  // follows the check.
  state.status.vm_running = state.status.ready = true;
  state.status.safety = { gate: { mode: "closed", reason: "代理节点无法连接" } };
  state.terminals = [{ id: "one", kind: "shell", title: "终端甲", workspace: state.settings.workspace, generation: 1 }];
  await page.reload();
  await page.locator(".sidebar-tab", { hasText: "终端甲" }).click();
  const statusBar = page.locator(".status-bar");
  await statusBar.waitFor();
  assert.equal(await page.locator(".status-progress").count(), 0);
  state.status.job = job(64, "正在通过固定检测通道检查代理与 DNS…", { id: "job-2", kind: "safety" });
  await statusBar.getByText("64%", { exact: true }).waitFor();
  assert.ok(await statusBar.evaluate(node => node.scrollWidth <= node.clientWidth), "the status bar overflows");
  await screenshot("status-bar");
  await statusBar.getByRole("button").first().click();
  await reaches(page.getByRole("dialog", { name: "网络与隔离检查" }).getByRole("progressbar"), "64");
  await screenshot("safety");
  assert.deepEqual(errors, []);
  console.log("PASS: home, details, settings, status bar and safety progress; unknown positions stay indeterminate; the card keeps its place");
} catch (error) {
  await screenshot("failure");
  console.error(JSON.stringify({ job: state.status.job, errors }));
  throw error;
} finally {
  await browser.close();
}
