// Two windows can change the same archive while a confirmation is open.
import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const sessions = ["alpha-ui", "beta-ui"].map(worktree => ({
  id: worktree, workspace: "/project", title: "检查接口", archived: true, worktree,
  updated_at: "2026-11-08T00:00:00Z",
}));
const purged = [];
let reads = 0;
const { browser, page, errors } = await createWorkbench({
  beforeNavigate: async (page, state) => {
    state.status.ready = state.status.vm_running = true;
    await page.clock.install();
  },
  cliRequest: async (route, path) => {
    if (path === "/cli/sessions") {
      const archived = new URL(route.request().url()).searchParams.get("archived") === "true";
      if (archived) reads++;
      return route.fulfill({ json: { sessions: archived ? sessions : [] } });
    }
    if (path.endsWith("/purge")) purged.push(path);
    return route.fulfill({ json: {} });
  },
});
const visible = value => page.evaluate(value => {
  window.cageWindowVisible = value;
  window.dispatchEvent(new Event("cage-window-visibility"));
}, value);
const archiveRead = () => page.waitForResponse("**/api/cli/sessions?archived=true");
page.setDefaultTimeout(6000);
try {
  await page.getByRole("button", { name: "设置", exact: true }).click();
  await page.getByRole("navigation", { name: "设置分组" }).getByRole("button", { name: "已归档会话" }).click();
  const panel = page.getByRole("region", { name: "已归档会话" });
  await panel.getByRole("checkbox", { name: "全选当前筛选结果" }).check();
  const remove = panel.getByRole("button", { name: "批量删除", exact: true });
  await remove.click();
  const confirm = panel.getByRole("group", { name: "确认批量永久删除会话" });
  await confirm.waitFor();
  sessions.shift();
  await Promise.all([archiveRead(), page.clock.fastForward(5500)]);
  await panel.getByText("已选择 1 个会话", { exact: true }).waitFor();
  assert.equal(await confirm.count(), 0, "a restored session must invalidate the pending confirmation");
  assert.deepEqual(purged, []);
  await remove.click();
  assert.match(await confirm.innerText(), /beta-ui/);
  await confirm.getByRole("button", { name: "取消", exact: true }).click();
  await panel.getByRole("searchbox").fill("BETA-ui");
  assert.equal(await panel.getByRole("article").count(), 1);
  assert.match(await panel.getByRole("article").innerText(), /beta-ui/);

  await visible(false);
  await page.locator(".status-latency:disabled").waitFor();
  const before = reads;
  await Promise.all([page.waitForResponse("**/api/account"), page.clock.fastForward(32000)]);
  assert.equal(reads, before, "a hidden archive must not poll");
  await Promise.all([archiveRead(), visible(true)]);
  assert.equal(reads, before + 1);
  await panel.getByRole("checkbox", { name: "全选当前筛选结果" }).check();
  await remove.click();
  await confirm.getByRole("button", { name: "永久删除所选会话" }).click();
  await panel.getByRole("status").filter({ hasText: "已永久删除" }).waitFor();
  assert.deepEqual(purged, ["/cli/sessions/beta-ui/purge"]);
  assert.deepEqual(errors, []);
  console.log("Archive selection, worktree search, visibility and purge targets passed");
} finally { await browser.close(); }
