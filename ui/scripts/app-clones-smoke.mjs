import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const platform = process.env.CAGE_TEST_PLATFORM || "darwin";
const clientContext = {
  mode: "local", desktop_gateway: true, connection_id: "local",
  client_platform: platform, server_platform: platform, connection: { state: "connected" },
};
const clones = [];
const requests = [];
const { browser, page, state, errors } = await createWorkbench({
  clientContext,
  waitForReady: false,
  beforeNavigate: async (page, fixture) => {
    Object.assign(fixture.status, { local_vm_storage: true, ready: true, vm_running: true });
    await page.route("**/api/environment/storage", route => route.fulfill({ json: { directory: "/preview/state" } }));
    await page.route("**/api/environment/guest-systems", route => route.fulfill({ json: { fresh: true, available: false } }));
    await page.route("**/api/app-clones", route => {
      if (route.request().method() === "GET")
        return route.fulfill({ json: { clones, current: "", can_copy_proxy: true } });
      const input = route.request().postDataJSON();
      requests.push(input);
      if (input.action === "create") clones.push({ name: input.name, id: "1234567890" });
      return route.fulfill({ json: clones[0] });
    });
  },
});
try {
  page.setDefaultTimeout(6000);
  const button = name => page.getByRole("button", { name, exact: true });
  await button("设置").waitFor();
  assert.equal(await page.getByRole("button", { name: /应用分身/ }).count(), 0);
  await button("设置").click();
  await button("环境与恢复").click();
  const manage = page.getByRole("button", { name: /应用分身/ });
  const dialog = page.getByRole("dialog", { name: "应用分身" });
  await manage.press("Enter");
  await dialog.waitFor();
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "hidden" });
  assert.equal(await manage.evaluate(element => element === document.activeElement), true);
  await manage.click();
  await dialog.getByRole("textbox", { name: "名称" }).fill("独立环境");
  await button("创建并打开").click();
  await dialog.waitFor({ state: "hidden" });
  await manage.click();
  await button("独立环境").click();
  await dialog.waitFor({ state: "hidden" });
  assert.deepEqual(requests, [
    { action: "create", name: "独立环境", copy_proxy: false },
    { action: "open", id: "1234567890" },
  ]);
  state.initialization = { required: true, tracked: true, started: false };
  state.status.ready = state.status.vm_running = false;
  await page.reload();
  await page.getByRole("region", { name: "环境存储目录" }).waitFor();
  assert.equal(await manage.count(), 0);
  assert.deepEqual(errors, []);
  console.log("Application clones are managed only in Environment & Recovery:", platform);
} finally {
  await browser.close();
}
