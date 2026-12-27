import assert from "node:assert/strict";
import test from "node:test";
import { fileURLToPath, pathToFileURL } from "node:url";

const { CAGE_BROWSER_TEST_PLAYWRIGHT, CAGE_BROWSER_TEST_CHROMIUM } = process.env;
const css = (name) => fileURLToPath(new URL(`../src/${name}`, import.meta.url));

// The real workbench interactions are exercised by desktop-tabs-smoke.mjs.
// Stress the CSS at the minimum split width with an unbroken account name.
test("the temporary Desktop identity fits without covering input in a narrow pane in either direction", {
  skip: !CAGE_BROWSER_TEST_PLAYWRIGHT || !CAGE_BROWSER_TEST_CHROMIUM,
}, async (t) => {
  const { chromium } = await import(pathToFileURL(CAGE_BROWSER_TEST_PLAYWRIGHT));
  const browser = await chromium.launch({ executablePath: CAGE_BROWSER_TEST_CHROMIUM });
  t.after(() => browser.close());
  const page = await browser.newPage({ viewport: { width: 220, height: 160 } });
  for (const dir of ["ltr", "rtl"]) {
    await page.setContent(`<section dir="${dir}" class="account-desktop-pane" style="position:absolute;inset:0">
      <div class="desktop-identify" data-single="true" aria-hidden="true">
        <span><svg width="20" height="20"></svg><span class="account-desktop-label">${"long".repeat(30)}</span></span>
      </div>
      <div class="account-desktop-screen"></div>
    </section>`);
    await page.addStyleTag({ path: css("style.css") });
    await page.addStyleTag({ path: css("claude-desktop.css") });
    const screen = await page.locator(".account-desktop-screen").boundingBox();
    assert.deepEqual(screen, { x: 0, y: 0, width: 220, height: 160 });
    const label = await page.locator(".account-desktop-label").boundingBox();
    assert.ok(label.width > 0 && label.x >= 0 && label.x + label.width <= screen.width);
    assert.ok(await page.evaluate(() => document.elementFromPoint(110, 80).matches(".account-desktop-screen")));
  }
});
