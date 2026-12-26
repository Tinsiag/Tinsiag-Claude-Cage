import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { createWorkbench } from "./workbench-fixture.mjs";

const { browser, page, state, errors } = await createWorkbench();
const desktop = { installed: false, running: false, version: "", failed: false };
const capture = process.env.CAGE_TEST_CAPTURE;
let count = 0;
await page.route("**/api/claude-desktop**", async route => {
  const path = new URL(route.request().url()).pathname;
  if (path.endsWith("/vnc-credentials")) return route.fulfill({ json: { password: "fixture-only" } });
  if (route.request().method() === "GET") return route.fulfill({ json: desktop });
  if (path.endsWith("/resize")) return route.fulfill({ json: { ok: true } });
  const action = path.split("/").at(-1);
  state.status.job = {
    id: `desktop-${++count}`, kind: `claude-desktop-${action}`, running: true,
    message: action === "install" ? "正在下载并安装 Claude Desktop，可在操作详情查看进度…" : "正在打开 Claude Desktop…",
  };
  return route.fulfill({ json: state.status.job });
});
const view = page.locator(".claude-desktop-view");
const bar = view.getByRole("progressbar");
const percent = async () => Number(await bar.getAttribute("aria-valuenow"));
const report = (name, value = 0) => { state.status.job = { ...state.status.job, step: { name, percent: value } }; };
const screenshot = async name => {
  if (!capture) return;
  await mkdir(capture, { recursive: true });
  await page.screenshot({ path: join(capture, `${name}.png`) });
};
try {
  state.status.vm_running = state.status.ready = true;
  await page.reload();
  await page.getByRole("button", { name: "Claude Desktop", exact: true }).click();
  const install = page.getByRole("button", { name: "下载并安装", exact: true });
  await install.waitFor();
  assert.equal(await bar.count(), 0, "an idle page has no progress");

  await install.click();
  // The status feed is read every three seconds while idle. The bar must not
  // wait for it.
  await bar.waitFor({ timeout: 1000 });
  assert.equal(await install.count(), 0);
  assert.ok(await percent() < 3);
  report("download", 40);
  await view.getByText("正在下载 Claude Desktop…", { exact: true }).waitFor();
  await page.waitForTimeout(400);
  assert.equal(await percent(), 49);
  await screenshot("download");
  await page.setViewportSize({ width: 560, height: 620 });
  await screenshot("download-small");
  assert.ok(await bar.evaluate(node => node.getBoundingClientRect().right <= innerWidth));
  await page.setViewportSize({ width: 1280, height: 850 });
  report("install", 50);
  await view.getByText("正在安装 Claude Desktop…", { exact: true }).waitFor();
  await page.waitForTimeout(400);
  assert.equal(await percent(), 90);

  // The installed application opens by itself, as a new job.
  Object.assign(desktop, { installed: true, version: "4.4212.0" });
  state.status.job = { ...state.status.job, running: false, message: "已完成" };
  await view.getByText("正在打开 Claude Desktop…", { exact: true }).waitFor();
  report("window");
  const seen = [];
  for (let i = 0; i < 10; i++) {
    seen.push(await percent());
    await page.waitForTimeout(300);
  }
  assert.deepEqual(seen, seen.toSorted((a, b) => a - b), "the bar moved back");
  assert.ok(seen.at(-1) > 50 && seen.at(-1) < 99, String(seen));
  await screenshot("open");
  // The buttons must not come back between the end of the job and the display.
  await page.evaluate(() => {
    window.buttonsShown = 0;
    new MutationObserver(() => { if (document.querySelector(".desktop-actions")) window.buttonsShown++; })
      .observe(document.body, { childList: true, subtree: true });
  });
  desktop.running = true;
  state.status.job = { ...state.status.job, running: false, message: "已完成" };
  await page.locator(".claude-desktop-view .remote-canvas").waitFor();
  assert.equal(await page.evaluate(() => window.buttonsShown), 0);
  assert.equal(await bar.count(), 0, "a running display has no progress");
  assert.deepEqual(errors, []);
  console.log("PASS: immediate progress, real download and install percentages, opening, no flash before the display");
} catch (error) {
  console.error(JSON.stringify({ job: state.status.job, desktop, errors, view: await view.innerText().catch(() => "") }));
  throw error;
} finally {
  await browser.close();
}
