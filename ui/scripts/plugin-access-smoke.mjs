import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const server = [{ id: "main" }];
const views = [{ id: "main", title: "工具页", url: "/plugin-views/test/main/" }];
const plugins = [
  { name: "importer", display_name: "账号导入", loaded: true, permissions: ["files", "commands"], tools: [{ name: "preview_package", page_only: true }],
    contributes: { views, mcp_servers: server } },
  { name: "status", display_name: "系统状态", kind: "guest", loaded: true, tools: [{ name: "system_status" }, { name: "page_only", page_only: true }],
    contributes: { views: [{ ...views[0], presentation: "floating" }], mcp_servers: server } },
  { name: "notes", display_name: "笔记", contributes: { views, mcp_servers: [] } },
  { name: "editor", display_name: "编辑器", kind: "guest",
    contributes: { desktop_apps: [{ id: "editor", title: "编辑器" }], mcp_servers: [] } },
  { name: "clock", display_name: "时钟", contributes: { mcp_servers: server } },
].map(plugin => ({ enabled: true, supported: true, kind: "host", ...plugin }));
const entries = [
  { name: "market-import", display_name: "导入助手", contributes: { views, mcp_servers: server } },
  { name: "market-clock", display_name: "报时助手", contributes: { mcp_servers: server } },
].map(entry => ({ ...entry, supported: true, kind: "host", permissions: ["files"] }));

const { page, browser } = await createWorkbench({
  beforeNavigate(page, state) {
    state.status.local_vm_storage = true;
    return page.route("**/api/host-tools**", route => route.fulfill({ json: {
      directory: "/tmp/plugins", enabled: false, running: false, available: true, folders: [], plugins, entries, drafts: [],
    } }));
  },
});
try {
  await page.getByRole("button", { name: "插件", exact: true }).click();
  const sidebar = page.getByRole("complementary", { name: "插件", exact: true });
  const row = name => sidebar.getByRole("button", { name });
  const detail = page.locator(".plugin-page");
  await row(/账号导入/).waitFor();
  assert.doesNotMatch(await sidebar.innerText(), /插件不会运行/);
  assert.ok(await row("重新加载插件").isEnabled());
  for (const name of ["账号导入", "系统状态", "笔记", "编辑器"]) {
    const button = row(new RegExp(name));
    assert.match(await button.innerText(), /运行中|已启用/);
    await button.click();
    await detail.getByRole("heading", { name }).waitFor();
    assert.doesNotMatch(await detail.innerText(), /开启主机工具/);
    assert.equal((await detail.innerText()).includes("Claude 工具"), name === "系统状态");
    const tools = detail.getByRole("tab", { name: /工具/ });
    if (name === "系统状态") {
      await tools.click();
      assert.match(await detail.innerText(), /system_status/);
      assert.doesNotMatch(await detail.innerText(), /page_only/);
    } else {
      assert.equal(await tools.count(), 0);
      await detail.getByRole("tab", { name: /^权限/ }).click();
      assert.doesNotMatch(await detail.innerText(), /授权与权限|每次询问|始终允许|preview_package/);
      if (name === "账号导入") assert.match(await detail.innerText(), /读写文件/);
    }
  }
  await row(/插件市场/).click();
  for (const name of ["导入助手", "报时助手"]) {
    const card = page.locator("article.plugin-card-item").filter({ hasText: name });
    await card.getByRole("button", { name: "安装" }).click();
    const dialog = page.getByRole("dialog");
    const body = await dialog.innerText();
    assert.equal(body.includes("安装后始终允许"), name === "报时助手");
    assert.equal(body.includes("扩展页面可以自动执行"), name === "导入助手");
    await dialog.getByRole("button", { name: "取消" }).click();
  }
  await row(/时钟/).click();
  await detail.getByRole("button", { name: "开启主机工具" }).click();
  await page.getByRole("switch", { name: "允许 Claude 使用这台电脑" }).waitFor();
} finally {
  await browser.close();
}
