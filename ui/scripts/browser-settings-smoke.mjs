import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

let installed = false;
let engine = "firefox";
const { browser, page, errors } = await createWorkbench({
  beforeNavigate: async (page, state) => {
    state.status.vm_running = state.status.ready = true;
    await page.route("**/api/browser/preferences", route => {
      if (route.request().method() === "POST") {
        const body = route.request().postDataJSON();
        if (body.browser_home_url) state.settings.browser_home_url = body.browser_home_url;
        else {
          assert.ok(installed || body.browser_engine === "firefox");
          engine = body.browser_engine;
        }
        return route.fulfill({ json: body });
      }
      return route.fulfill({ json: {
        browser_home_url: state.settings.browser_home_url,
        browser_engine: engine, chrome_available: installed,
      } });
    });
  },
});
try {
  page.setDefaultTimeout(6000);
  const settings = page.getByRole("button", { name: "设置", exact: true });
  const group = page.getByRole("group", { name: "账号浏览器" });
  const chrome = group.getByRole("button", { name: "Chrome" });
  const firefox = group.getByRole("button", { name: "Firefox" });
  const home = page.getByLabel("启动主页", { exact: true });
  await settings.click();
  await group.locator('[aria-pressed="true"]').waitFor();
  assert.equal(await firefox.getAttribute("aria-pressed"), "true");
  assert.ok(await chrome.isDisabled());
  installed = true;
  await page.locator("#settings-back").click();
  await settings.click();
  await group.getByRole("button", { name: "Firefox", pressed: true }).waitFor();
  await page.evaluate(() => Promise.all(document.getAnimations().filter(a => Number.isFinite(a.effect?.getTiming().iterations)).map(a => a.finished.catch(() => {}))));
  const before = await home.boundingBox();
  await chrome.press("Enter");
  await group.getByRole("button", { name: "Chrome", pressed: true }).waitFor();
  assert.equal(engine, "chrome");
  assert.deepEqual(await home.boundingBox(), before);
  await home.fill("https://example.com/start");
  await page.locator(".settings-row").filter({ has: home }).getByRole("button", { name: "保存" }).click();
  await page.locator(".settings-row").filter({ has: home }).getByRole("button", { name: "保存" }).waitFor({ state: "hidden" });
  await page.locator("#settings-back").click();
  await settings.click();
  await group.getByRole("button", { name: "Chrome", pressed: true }).waitFor();
  assert.equal(await home.inputValue(), "https://example.com/start");
  await firefox.click();
  await group.getByRole("button", { name: "Firefox", pressed: true }).waitFor();
  assert.equal(engine, "firefox");
  assert.deepEqual(errors, []);
  console.log("Browser selection, plugin availability and homepage persistence passed.");
} finally {
  await browser.close();
}
