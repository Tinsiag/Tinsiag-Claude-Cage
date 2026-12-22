import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { fileURLToPath } from "node:url";
import { createWorkbench } from "./workbench-fixture.mjs";

const output = new URL(
  process.env.CAGE_ENV_CAPTURE || "../../docs/test-reports/2026-10-31-environment/",
  import.meta.url,
);
await fs.mkdir(output, { recursive: true });
const launches = [];
const instance = { id: "a".repeat(24), browser_profile: true, browser_standalone: true,
  label: "浏览器", running: false, browser_only: true, generation: 1 };
const { browser, page, state, errors } = await createWorkbench({
  beforeNavigate: async (page, state) => {
    state.status.account_desktops_supported = true;
    await page.route("**/api/desktop-instances", route => route.fulfill({
      json: { supported: true, accounts: [], instances: [instance] },
    }));
    await page.route("**/api/claude-account-browsers", route => route.fulfill({ json: instance }));
    await page.route("**/api/desktop-instances/*/browser", route => {
      launches.push(state.settings.browser_home_url);
      instance.running = true;
      return route.fulfill({ json: { running: false } });
    });
    await page.route("**/api/desktop-instances/*/vnc-credentials", route => route.fulfill({
      json: { native_input: false, display_scale: 1 },
    }));
  },
});
const shot = (name) =>
  page.screenshot({
    path: fileURLToPath(new URL(name + ".png", output)),
    animations: "disabled",
  });
try {
  page.setDefaultTimeout(6000);
  assert.equal(
    await page.getByRole("button", { name: "添加项目", exact: true }).isDisabled(),
    false,
  );
  assert.equal(
    await page.getByRole("button", { name: /^打开浏览器/ }).isDisabled(),
    true,
  );
  assert.equal(await page.locator(".environment-shield.healthy").count(), 0);
  assert.equal(await page.locator(".recent-projects").count(), 0);
  await shot("stopped");
  await page
    .getByRole("button", { name: "启动 Cage 环境", exact: true })
    .click();
  await page.getByRole("heading", { name: "Cage 环境已就绪" }).waitFor();
  await page.getByText("环境运行正常", { exact: true }).waitFor();
  assert.equal(await page.locator(".environment-shield.healthy").count(), 2);
  await page.locator(".status-bar").getByRole("img", { name: "环境运行正常，网络检查通过" }).waitFor();
  assert.equal(state.saves.length, 0);
  const links = await page
    .getByRole("navigation", { name: "主导航" })
    .getByRole("button")
    .allTextContents();
  assert.ok(await page.getByRole("button", { name: "工作台", exact: true }).isVisible());
  assert.ok(links.some((text) => /浏览器/.test(text)));
  await shot("running");
  await page.getByRole("button", { name: /^打开浏览器/ }).click();
  await page.locator(".account-desktop-screen:visible").waitFor();
  assert.equal(launches[0], "https://www.bing.com/");
  const starts = state.requests.filter((r) => r.path === "/start").length;
  await page.getByRole("button", { name: "设置", exact: true }).click();
  const home = page.getByLabel("启动主页", { exact: true });
  await home.fill("https://example.com/start");
  await shot("settings");
  const save = page.locator(".settings-row").filter({ has: home }).getByRole("button", { name: "保存" });
  await save.click();
  await save.waitFor({ state: "hidden" });
  await page.locator("#settings-back").click();
  assert.equal(state.settings.browser_home_url, "https://example.com/start");
  assert.equal(state.requests.filter((r) => r.path === "/start").length, starts);
  instance.running = false;
  instance.generation++;
  await page.reload();
  await page.getByRole("heading", { name: "Cage 环境已就绪" }).waitFor();
  await page.getByRole("button", { name: /^打开浏览器/ }).click();
  await page.locator(".account-desktop-screen:visible").waitFor();
  assert.equal(launches[1], "https://example.com/start");
  state.status.safety.gate.until = new Date(Date.now() - 1000).toISOString();
  await page.getByText("离线可用", { exact: true }).waitFor();
  assert.equal(await page.locator(".environment-shield.healthy").count(), 0);
  await page.getByRole("button", { name: "工作台", exact: true }).click();
  await shot("offline");
  state.status.ready = false;
  state.status.vm_running = false;
  await page.getByRole("heading", { name: "Claude Cage" }).waitFor();
  assert.equal(await page.locator(".environment-shield.healthy").count(), 0);
  await page.setViewportSize({ width: 820, height: 558 });
  await shot("minimum");
  assert.equal(
    await page.evaluate(
      () => document.documentElement.scrollWidth > innerWidth,
    ),
    false,
  );
  await page.getByRole("button", { name: "收起侧栏" }).click();
  await page.setViewportSize({ width: 375, height: 812 });
  await shot("compact");
  assert.equal(
    await page.evaluate(
      () => document.documentElement.scrollWidth > innerWidth,
    ),
    false,
  );
  assert.deepEqual(errors, []);
  const result = {
    passed: true,
    checks: [
      "先启动环境，无需选择项目",
      "浏览器入口紧随工作台",
      "有效放行时显示绿色带对钩盾牌，过期及停止时撤销",
      "默认 Bing、自定义网站保存并刷新读回、下次打开生效",
      "默认网站保存无需重启",
      "820×558 和 375px 布局",
    ],
    scope: "Playwright + mock API; VM behavior is verified separately.",
  };
  await fs.writeFile(
    new URL("smoke-result.json", output),
    JSON.stringify(result, null, 2),
  );
  console.log(JSON.stringify(result));
} finally {
  await browser.close();
}
