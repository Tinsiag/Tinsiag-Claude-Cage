import assert from "node:assert/strict";
import { fileURLToPath } from "node:url";
import { createServer } from "vite";
import { createWorkbench } from "./workbench-fixture.mjs";

const root = fileURLToPath(new URL("..", import.meta.url));
const vite = await createServer({ root, configFile: `${root}/vite.config.js`, server: { host: "127.0.0.1", port: 0 } });
await vite.listen();
const url = `http://127.0.0.1:${vite.httpServer.address().port}`;
const gone = ["报告", "code", "test", "题库", "录音"].map(name => `C:\\Users\\me\\Desktop\\${name}`);
const healthy = "C:\\Work\\healthy", blocked = "C:\\Work\\blocked", restored = "E:\\restored";
const failure = (path, extra) => ({ path, message: "项目目录不存在或无法访问", ...extra });
try {
  const { browser, page, state, errors } = await createWorkbench({ url,
    clientContext: { mode: "local", connection_id: "local", client_platform: "windows", server_platform: "windows", connection: { state: "disconnected" } },
    beforeNavigate: async (_page, state) => {
      Object.assign(state.status, {
        ready: true, vm_running: true, projects: [...gone, healthy, blocked, restored],
        project_error: "部分项目文件夹尚未连接，环境和浏览器可继续使用。",
        project_errors: [...gone.map(path => failure(path, { missing: true })), failure(blocked, { message: "项目目录无法访问：拒绝访问" }), failure(restored, { missing: true })],
      });
      state.settings.workspace = gone[0];
      state.restoredProjects = [restored];
    },
  });
  try {
    const sent = () => state.requests.filter(item => item.path === "/projects/remove-missing");
    const notice = page.getByRole("alert").filter({ hasText: "部分项目文件夹尚未连接" });
    const clear = notice.getByRole("button", { name: "清除失效项目", exact: true });
    const dialog = page.getByRole("dialog", { name: "清除失效项目？", exact: true });
    await clear.waitFor();
    assert.equal(await notice.getByRole("listitem").count(), 7);
    if (process.env.CAGE_SMOKE_SCREENSHOT) await page.screenshot({ path: `${process.env.CAGE_SMOKE_SCREENSHOT}-notice.png` });

    await clear.click();
    await dialog.getByText(/6 个已不存在的文件夹：报告、code、test、题库、录音、restored。/).waitFor();
    if (process.env.CAGE_SMOKE_SCREENSHOT) await page.screenshot({ path: `${process.env.CAGE_SMOKE_SCREENSHOT}-confirm.png` });
    await dialog.getByRole("button", { name: "取消", exact: true }).click();
    await dialog.waitFor({ state: "detached" });
    assert.equal(sent().length, 0);

    state.failRemove = true;
    await clear.click();
    await dialog.getByRole("button", { name: "清除失效项目", exact: true }).click();
    await dialog.getByRole("alert").waitFor();
    assert.equal(state.status.projects.length, 8);
    state.failRemove = false;
    await dialog.getByRole("button", { name: "清除失效项目", exact: true }).click();
    await dialog.waitFor({ state: "detached" });
    assert.deepEqual(sent().at(-1).body, { paths: [...gone, restored] });
    await page.getByText("1 个文件夹已恢复，未清除。请重新连接项目。", { exact: true }).waitFor();
    assert.deepEqual(state.status.projects, [healthy, blocked, restored]);
    assert.equal(await notice.getByRole("listitem").count(), 2);
    await page.getByRole("region", { name: "项目 code", exact: true }).waitFor({ state: "detached" });
    await page.getByRole("region", { name: "项目 healthy", exact: true }).waitFor();

    state.restoredProjects = [];
    await clear.click();
    await dialog.getByRole("button", { name: "清除失效项目", exact: true }).click();
    await page.getByText("已清除失效项目", { exact: true }).waitFor();
    // A folder that exists but cannot be shared is never offered for clearing.
    await clear.waitFor({ state: "detached" });
    assert.equal(await notice.getByRole("listitem").count(), 1);
    assert.deepEqual(state.status.projects, [healthy, blocked]);
    assert.deepEqual(errors, []);
    console.log("PASS clear missing projects: cancel, failure and retry, restored folder kept, other failures untouched");
  } finally { await browser.close(); }
} finally { await vite.close(); }
