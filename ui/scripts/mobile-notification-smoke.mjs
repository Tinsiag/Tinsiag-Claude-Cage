// Run against the mobile Vite entry with paired-computer responses isolated.
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const playwright = require(process.env.CAGE_PLAYWRIGHT_MODULE || "playwright");
const engine = process.env.CAGE_TEST_BROWSER || "webkit";
const browser = await playwright[engine].launch();
try {
  const page = await browser.newPage({viewport: {width: 390, height: 844}, isMobile: true, userAgent: "CageMobile/1"});
  page.setDefaultTimeout(5000);
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  const id = "a6744768-5b44-4baf-9378-df5ec1b20f6b";
  const second = "f1b9acae-e7af-4072-9031-db7932664230";
  const session = {id, title: "已核对的会话", workspace: "/lib", generation: id, revision: 1,
    turns: [{id, text: "可见的会话内容", status: "completed"}]};
  const projects = [{name: "第一个项目", path: "/first"}, {name: "原项目", path: "/second", folders: ["/lib"]}];
  let inspections = 0, denied = false, reads = 0;
  const invalid = [];
  await page.route("**/api/**", route => {
    const req = route.request();
    const path = new URL(req.url()).pathname;
    if (denied) return route.fulfill({status: 423});
    if (path.endsWith("/projects")) return route.fulfill({json: {ready: true, projects}});
    if (path.endsWith("/sessions")) return route.fulfill({json: {sessions: [session]}});
    if (path.endsWith("/" + id) && req.method() === "GET") {
      reads++;
      return route.fulfill({json: session});
    }
    if (path.endsWith("/" + id + "/account") && req.postDataJSON().action === "inspect") {
      inspections++;
      return route.fulfill({json: {session, supported: false, candidates: []}});
    }
    invalid.push(path);
    return route.fulfill({status: 404});
  });
  await page.clock.install();
  await page.addInitScript(value => {window.__cagePendingSession = value;}, id);
  const inspected = () => page.waitForResponse(response => response.url().endsWith("/account"));
  const firstInspection = inspected();
  await page.goto((process.env.CAGE_UI_URL || "http://127.0.0.1:5399") + "/mobile.html");
  await firstInspection;
  await page.getByText("可见的会话内容").waitFor();
  await page.waitForFunction(() => history.state?.cageCLI?.project === "/second");
  assert.equal(await page.evaluate(() => location.search), "");
  assert.ok(inspections > 0 && reads > 0);

  const visible = value => page.evaluate(show => {
    Object.defineProperty(document, "hidden", {configurable: true, value: !show});
    document.dispatchEvent(new Event("visibilitychange"));
  }, value);
  await visible(false);
  await page.clock.runFor(200);
  const prior = {reads, inspections};
  await page.clock.fastForward(30000);
  await page.clock.runFor(200);
  assert.deepEqual({reads, inspections}, prior, "hidden chat continued polling");

  await Promise.all([inspected(), visible(true)]);
  const tap = value => page.evaluate(detail => window.dispatchEvent(new CustomEvent("cage-open-session", {detail})), value);
  await tap(second);
  await page.getByText("提醒中的会话已不可用，请重新选择。").waitFor();
  assert.equal(await page.evaluate(() => history.state.cageCLI.session), id);
  denied = true;
  await tap(id);
  await page.getByText(/已锁定/).first().waitFor();
  assert.equal(await page.getByText("可见的会话内容").count(), 0);
  assert.deepEqual(invalid, []);
  assert.deepEqual(errors, []);
  console.log("Verified notification tap, current grants, account lock and hidden chat polling");
} finally {
  await browser.close();
}
