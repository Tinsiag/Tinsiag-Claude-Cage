import assert from "node:assert/strict";
import { createWorkbench } from "./workbench-fixture.mjs";

const { page, browser } = await createWorkbench();
try {
  let connected = false;
  let tunnel = "utun4/" + "a".repeat(32);
  await page.route("**/api/host/interfaces", route =>
    route.fulfill({ json: { interfaces: [
      { name: "Ethernet", up: true, ipv4: true },
      { name: "Wi-Fi", up: connected, ipv4: connected },
      ...(tunnel ? [{ name: "utun4", up: true, ipv4: true, selection: tunnel, tunnel_ipv4: "10.0.0.9" }] : []),
    ] } }),
  );
  await page.getByRole("button", { name: "设置", exact: true }).click();
  await page.getByRole("button", { name: "网络与代理", exact: true }).click();
  const control = page.getByRole("combobox", { name: "出口网卡" });
  await control.scrollIntoViewIfNeeded();
  const wifi = page.getByRole("option", { name: /^Wi-Fi/ });
  await control.click();
  await wifi.waitFor();
  assert.equal(await wifi.getAttribute("aria-disabled"), "true");
  await control.press("Escape");
  assert.ok(await control.evaluate(el => el === document.activeElement));
  const adjacent = page.locator(".egress-interface-row + .settings-row");
  const before = await adjacent.boundingBox();
  connected = true;
  await control.press("Enter");
  await page.getByRole("option", { name: "Wi-Fi", exact: true, disabled: false }).waitFor({ timeout: 3000 });
  assert.deepEqual(await adjacent.boundingBox(), before);
  await control.press("ArrowDown");
  await control.press("ArrowDown");
  await control.press("Enter");
  assert.equal(await control.innerText(), "Wi-Fi");
  assert.deepEqual(await adjacent.boundingBox(), before);
  await control.click();
  assert.equal(await wifi.getAttribute("aria-selected"), "true");
  await control.press("Escape");
  assert.ok(await control.evaluate(el => el === document.activeElement));
  await control.press("Enter");
  const option = page.getByRole("option", { name: "utun4 · 10.0.0.9", exact: true });
  await option.waitFor({ timeout: 3000 });
  await control.press("ArrowDown");
  await control.press("Enter");
  assert.equal(await control.innerText(), "utun4 · 10.0.0.9");
  assert.deepEqual(await adjacent.boundingBox(), before);
  tunnel = "utun4/" + "b".repeat(32);
  await control.click();
  const stale = page.getByRole("option", { name: "utun4（请重新选择）" });
  await stale.waitFor({ timeout: 3000 });
  assert.equal(await stale.getAttribute("aria-disabled"), "true");
  assert.equal(await option.getAttribute("aria-selected"), "false");
  assert.deepEqual(await adjacent.boundingBox(), before);
  await control.press("Escape");
  assert.equal(await control.innerText(), "utun4（请重新选择）");
  assert.ok(await control.evaluate(el => el === document.activeElement));
  await control.press("Enter");
  await option.click();
  assert.equal(await control.innerText(), "utun4 · 10.0.0.9");
  assert.deepEqual(await adjacent.boundingBox(), before);
  await control.press("Enter");
  assert.equal(await option.getAttribute("aria-selected"), "true");
  await control.press("Escape");
  tunnel = "";
  await control.click();
  const missing = page.getByRole("option", { name: "utun4（不存在）" });
  await missing.waitFor({ timeout: 3000 });
  assert.equal(await missing.getAttribute("aria-disabled"), "true");
  await control.press("Escape");
  assert.ok(await control.evaluate(el => el === document.activeElement));
  assert.deepEqual(await adjacent.boundingBox(), before);
  console.log("Wi-Fi reconnect, explicit tunnel selection, stale tunnel, keyboard focus and layout passed", before);
} finally {
  await browser.close();
}
