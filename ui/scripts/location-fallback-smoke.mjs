import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const probes = [];
const { page, browser, state, errors } = await createWorkbench({
  beforeNavigate: async (page, state) => {
    state.settings.location_ipinfo_fallback = true;
    state.settings.timezone = "America/Los_Angeles";
    await page.route("**/api/settings/probe", (route) => {
      probes.push(route.request().postDataJSON());
      return route.fulfill({ json: { ip: "8.8.8.8", country: "United States", country_code: "US", source: "api.ip2location.io", timezone: "" } });
    });
  },
});

try {
  const open = async () => {
    await page.getByRole("button", { name: "设置", exact: true }).click();
    await page.getByRole("button", { name: "网络与代理", exact: true }).click();
    await page.locator("summary").filter({ hasText: "加密 DNS" }).click();
  };
  const ipinfo = page.getByRole("switch", { name: /ipinfo\.io/i });
  const ip2 = page.getByRole("switch", { name: /IP2Location\.io/i });
  const save = page.getByRole("button", { name: "保存设置", exact: true });
  await open();
  assert.equal(await ipinfo.isChecked(), true);
  await ip2.waitFor({ timeout: 3000 });
  assert.equal(await ip2.isChecked(), false);
  await ip2.check();
  await ip2.uncheck();
  assert.equal(await save.isVisible(), false, "turning a default-off option back off left unsaved changes");
  await ipinfo.uncheck();
  await ip2.check();
  await page.getByRole("button", { name: "检测当前出口" }).click();
  await page.getByText("United States", { exact: true }).first().waitFor({ timeout: 4000 });
  assert.match(await page.locator(".settings-exit-meta").filter({ hasText: "8.8.8.8" }).innerText(), /api\.ip2location\.io/);
  assert.equal(probes.at(-1).location_ip2location_fallback, true);
  assert.equal(probes.at(-1).location_ipinfo_fallback, false);
  await save.click();
  await save.waitFor({ state: "hidden", timeout: 5000 });
  assert.equal(state.saves.at(-1).timezone, "America/Los_Angeles");
  await open();
  assert.equal(await ipinfo.isChecked(), false);
  assert.equal(await ip2.isChecked(), true);
  await ip2.uncheck();
  await save.click();
  await save.waitFor({ state: "hidden", timeout: 5000 });
  assert.equal(state.saves.at(-1).location_ip2location_fallback, false);
  assert.deepEqual(errors, []);
  console.log("Independent location opt-ins, probe, time zone retention, save, reload and opt-out passed");
} finally {
  await browser.close();
}
