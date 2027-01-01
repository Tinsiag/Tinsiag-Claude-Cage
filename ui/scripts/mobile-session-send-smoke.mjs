// Run against the mobile Vite entry. A stand-in computer runs one session,
// first in Claude Desktop and later in a terminal of its own.
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const playwright = require(process.env.CAGE_PLAYWRIGHT_MODULE || "playwright");
const engine = process.env.CAGE_TEST_BROWSER || "webkit";
const shots = process.env.CAGE_SMOKE_SHOTS;
const browser = await playwright[engine].launch();
try {
  const page = await browser.newPage({viewport: {width: 360, height: 780}, deviceScaleFactor: 2, isMobile: true, hasTouch: true, userAgent: "CageMobile/1"});
  page.setDefaultTimeout(5000);
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  const id = "c73ddbcb-55b0-4c07-8033-6b308a9c74a3", epoch = "a6744768-5b44-4baf-9378-df5ec1b20f6b";
  const step = {type: "tool", id: "t1", name: "Bash", status: "called", detail: "运行全部测试", ref: "t.1.0." + "a".repeat(24)};
  const host = {features: ["live", "steer", "attachments", "options", "now", "desktop-send", "files"], seq: 1, desktop: true, busy: true, waiting: [], turns: [{id: "a", prompt: "修复登录页", status: "running", items: [step]}], refuse: null, open: null};
  const messages = [], opened = [], uploads = [], waiters = new Set();
  const snapshot = () => {
    const turns = host.turns.map((turn, index) => index === host.turns.length - 1 ? {...turn, items: [...turn.items, ...host.waiting]} : turn);
    return {id, title: "修复登录页", workspace: "/p", generation: epoch, revision: host.seq, origin: "desktop", running: host.desktop || Boolean(host.ready), claude_desktop: host.desktop, external_busy: host.desktop && host.busy && !host.asks, external_waiting: host.desktop && Boolean(host.asks), terminal_available: true,
      can_send: Boolean(host.ready), live: {epoch, seq: host.seq}, order: turns.map(turn => turn.id), turns};
  };
  const changed = () => { host.seq++; for (const wake of waiters) wake(); waiters.clear(); };
  await page.route("**/api/**", async route => {
    const req = route.request(), url = new URL(req.url()), text = (status, body) => route.fulfill({status, contentType: "text/plain; charset=utf-8", body});
    if (url.pathname.endsWith("/cli/projects")) return route.fulfill({json: {ready: true, host: "书房电脑", projects: [{name: "项目", path: "/p"}], features: host.features}});
    if (url.pathname.endsWith("/cli/sessions")) return route.fulfill({json: {sessions: [{...snapshot(), turns: undefined, active: host.busy, updated_at: new Date().toISOString()}]}});
    if (url.pathname.endsWith("/open")) {
      opened.push(req.postDataJSON());
      if (host.open) return text(...host.open);
      return route.fulfill({json: {...snapshot(), live: undefined, connection_waiting: true, connection_notice: "Claude Desktop 正在运行这段会话，这一轮结束后会自动接续。", ...host.occupied?.(opened.at(-1))}});
    }
    if (url.pathname.endsWith("/attachments")) {
      const piece = req.postDataJSON();
      if (piece.op === "start") { uploads.push({name: piece.name, size: piece.size, data: Buffer.alloc(0)}); return route.fulfill({json: {upload_id: String(uploads.length), chunk_size: 45056}}); }
      const own = uploads[Number(piece.upload_id) - 1];
      if (piece.op === "chunk") { own.data = Buffer.concat([own.data, Buffer.from(piece.data, "base64")]); return route.fulfill({json: {received: own.data.length}}); }
      const stored = "/home/cage/.local/share/workbench/cli-attachments/" + id + "/" + String(uploads.indexOf(own)).repeat(32);
      return route.fulfill({json: {ok: true, path: own.name ? stored + "/" + own.name : stored + ".png"}});
    }
    if (url.pathname.endsWith("/messages")) {
      const body = req.postDataJSON();
      messages.push(body);
      if (host.postGate) await host.postGate;
      if (host.refuse) return text(...host.refuse);
      if (body.waiting) host.waiting = host.waiting.filter(item => item.id !== body.waiting);
      else if (host.busy) { if (!body.now && !host.delayEcho) host.waiting.push({type: "user", id: "q" + messages.length, text: body.text, waiting: true}); }
      else { host.busy = true; host.turns.push({id: "n" + messages.length, prompt: body.text, status: "running", items: []}); }
      const reply = {...snapshot(), live: undefined, acknowledged_request_id: body.request_id, held: host.busy};
      setTimeout(changed, 50);
      return route.fulfill({json: reply});
    }
    if (url.pathname.endsWith("/" + id)) {
      if (Number(url.searchParams.get("after")) === host.seq) await new Promise(resolve => { waiters.add(resolve); setTimeout(resolve, 15000); });
      return route.fulfill({json: snapshot()}).catch(() => {}); // The phone may have left.
    }
    return text(404, "");
  });
  const shot = async name => { if (shots) await page.screenshot({path: `${shots}/${name}.png`}); };
  const field = page.getByRole("textbox", {name: "消息"}), button = (name, options) => page.getByRole("button", {name, exact: true, ...options});
  const bar = page.locator(".send-choice"), queued = page.locator(".queued"), clean = message => { const {request_id, ...rest} = message; assert.match(request_id, /^[0-9a-f-]{36}$/); return rest; };
  await page.goto((process.env.CAGE_UI_URL || "http://127.0.0.1:5399") + "/mobile.html");
  await page.getByRole("button", {name: "修复登录页", exact: true}).click();
  await page.locator(".chat-status.live").waitFor();
  await page.locator(".workspace-drawer[open]").waitFor({state: "detached"}); // it covers the page while it closes

  // Desktop runs the session: a message joins its turn, nothing is taken over.
  await field.fill("先别提交");
  await bar.waitFor();
  assert.deepEqual(await bar.getByRole("button").allInnerTexts(), ["现在补充", "排队发送", "立即发送"]);
  assert.ok(await bar.evaluate(e => e.scrollWidth <= e.clientWidth), "the three ways fit a narrow phone");
  await shot("running");
  await page.locator(".composer-field").getByRole("button", {name: "现在补充"}).click();
  await page.getByText("消息已送达").waitFor();
  await page.locator(".steered").getByRole("button", {name: "立即发送"}).waitFor();
  assert.deepEqual(clean(messages[0]), {text: "先别提交", note: true, desktop: true});
  assert.equal(await field.inputValue(), "");
  await shot("waiting");
  // What waits can still be hurried, without sending it again.
  await page.locator(".steered").getByRole("button", {name: "立即发送"}).click();
  await page.locator(".steered").waitFor({state: "detached"});
  assert.deepEqual(clean(messages[1]), {text: "先别提交", waiting: "q1", now: true, desktop: true});
  await field.fill("改用另一种做法");
  await bar.getByRole("button", {name: "立即发送"}).click();
  await page.waitForFunction(() => !document.querySelector("textarea").value);
  assert.deepEqual(clean(messages[2]), {text: "改用另一种做法", note: true, now: true, desktop: true});

  // Queued messages stay on the phone until the turn ends or one is hurried.
  await field.fill("第一条");
  await bar.getByRole("button", {name: "排队发送"}).click();
  await button("加入待发队列").click();
  await field.fill("第二条"); await button("加入待发队列").click();
  assert.equal(await queued.count(), 2);
  assert.equal(messages.length, 3);
  assert.deepEqual(opened, [], "a session of Desktop is not taken over");
  await shot("queue");
  await queued.nth(1).getByRole("button", {name: "立即发送"}).click();
  await queued.nth(1).waitFor({state: "detached"});
  assert.deepEqual(clean(messages[3]), {text: "第二条", note: true, now: true, desktop: true});
  host.busy = false; host.turns[0].status = "completed"; host.waiting = []; changed();
  await queued.waitFor({state: "detached"});
  assert.deepEqual(clean(messages[4]), {text: "第一条", desktop: true});
  await page.getByText("第一条").waitFor();
  host.busy = false; host.turns.at(-1).status = "completed"; changed();

  // Desktop could not take one: it stays first and the user decides.
  host.refuse = [422, "电脑的 Claude Desktop 输入框里有未发送的内容，消息没有发出。"];
  await field.fill("再试一次");
  await button("发送").click();
  await page.getByText(host.refuse[1]).waitFor();
  await page.getByText("已暂停排队 · 第 1 条").waitFor();
  await shot("refused");
  const refused = messages.at(-1).request_id;
  host.refuse = null;
  await button("继续发送").click();
  await queued.waitFor({state: "detached"});
  assert.equal(messages.at(-1).text, "再试一次");
  assert.notEqual(messages.at(-1).request_id, refused, "the computer remembers the outcome of a number");
  host.busy = false; host.turns.at(-1).status = "completed"; changed();

  // Pictures and files: cleaned here as far as possible, named in the message.
  await button("添加图片或文件").click();
  await page.getByText("定位、拍摄时间、设备型号、作者等附带信息会先清除").waitFor();
  assert.equal(await page.locator(".attach-choices button").count(), 3);
  await shot("attach");
  await button("关闭").click();
  const crc = bytes => { let c = ~0; for (const b of bytes) { c ^= b; for (let k = 0; k < 8; k++) c = c & 1 ? c >>> 1 ^ 0xedb88320 : c >>> 1; } return ~c >>> 0; };
  const chunk = (kind, data) => { const body = Buffer.concat([Buffer.from(kind), data]), out = Buffer.alloc(body.length + 8); out.writeUInt32BE(data.length); body.copy(out, 4); out.writeUInt32BE(crc(body), body.length + 4); return out; };
  const plain = Buffer.from(await page.evaluate(() => { const c = document.createElement("canvas"); c.width = 80; c.height = 60; const g = c.getContext("2d"); g.fillStyle = "#376757"; g.fillRect(0, 0, 80, 60); return c.toDataURL("image/png").split(",")[1]; }), "base64");
  const described = Buffer.concat([plain.subarray(0, 33), chunk("tEXt", Buffer.from("Author\0SECRET OWNER")), plain.subarray(33)]);
  await page.locator('input[type=file]:not([capture]):not([data-kind])').setInputFiles([{name: "Screenshot_2026.png", mimeType: "image/png", buffer: described}, {name: "extra.png", mimeType: "image/png", buffer: plain}]);
  await page.locator('input[data-kind="file"]').setInputFiles([{name: "报告 1.pdf", mimeType: "application/pdf", buffer: Buffer.from("%PDF-1.7 " + "x".repeat(60000))}]);
  assert.equal(await page.locator(".photo-tray li").count(), 3);
  await button("移除附件").nth(1).click();
  await field.fill("看这两个");
  await shot("tray");
  await button("发送").click();
  await page.locator(".photo-tray").waitFor({state: "detached"});
  assert.deepEqual(uploads.map(u => [u.name, u.size === u.data.length]), [[undefined, true], ["报告 1.pdf", true]]);
  assert.ok(!uploads[0].data.includes("SECRET") && uploads[0].data.length > 50, "the description of a picture left the phone");
  const base = "/home/cage/.local/share/workbench/cli-attachments/" + id + "/";
  assert.equal(messages.at(-1).text, `看这两个\n\n<attached_image path="${base}${"0".repeat(32)}.png" />\n\n<attached_file path="${base}${"1".repeat(32)}/报告 1.pdf" />`);
  Object.assign(host.turns.at(-1), {prompt: "看这两个", prompt_files: ["报告 1.pdf"]}); changed();
  await page.locator(".message-files").getByText("报告 1.pdf").waitFor();
  await shot("sent");

  // Desktop asks something that only it can take an answer to. The phone says
  // so and can go on with the session itself, without any message.
  const asks = page.getByText("Claude Desktop 正在等你确认一项操作"), follows = page.getByText("这一轮结束后会自动接续");
  host.asks = true; changed();
  await asks.waitFor();
  await page.getByText("在 Desktop 中等你确认").waitFor();
  assert.deepEqual(opened, [], "a question alone takes nothing over");
  await shot("asks");
  await button("转到手机继续").click();
  await button("取消").click();
  assert.deepEqual(opened, []);
  await button("转到手机继续").click();
  const sent = messages.length;
  await page.locator(".sheet").getByRole("button", {name: "转到手机继续"}).click();
  await follows.waitFor();
  assert.ok(opened.length > 0);
  Object.assign(host, {asks: false, desktop: false, ready: true}); changed();
  await follows.waitFor({state: "detached"});
  assert.equal(messages.length, sent);
  // Opened in Desktop once more, it takes messages through Desktop again.
  opened.length = 0;
  Object.assign(host, {desktop: true, ready: false}); changed();
  await page.getByText("补充说明，Claude 会边做边看").or(field).first().waitFor();
  await field.fill("又回到电脑"); await bar.getByRole("button", {name: "现在补充"}).click();
  await page.locator(".composer-field").getByRole("button", {name: "现在补充"}).click();
  await page.waitForFunction(() => !document.querySelector("textarea").value);
  assert.deepEqual(clean(messages.at(-1)), {text: "又回到电脑", note: true, desktop: true});
  assert.deepEqual(opened, []);

  // A second supplement during the POST must reach Desktop this turn. Its
  // receipt may arrive long before the queue-operation appears in the feed.
  await queued.waitFor({state: "detached"});
  const start = messages.length, repeat = "重复补充", submitNote = page.locator(".composer-field").getByRole("button", {name: "现在补充"});
  let release;
  host.postGate = new Promise(resolve => { release = resolve; });
  host.delayEcho = true;
  await field.fill(repeat); await submitNote.click();
  await field.fill(repeat); await submitNote.click();
  await page.getByText("排队中 · 第 1 条").waitFor();
  assert.equal(messages.length, start + 1);
  assert.equal(await page.locator(".steered").filter({hasText: repeat}).count(), 0);
  release();
  await queued.first().waitFor({state: "detached"});
  const copies = page.locator(".steered").filter({hasText: repeat});
  assert.deepEqual(messages.slice(start).map(clean), Array(2).fill({text: repeat, note: true, desktop: true}));
  assert.notEqual(messages[start].request_id, messages[start + 1].request_id);
  assert.equal(await copies.getByText("消息已送达").count(), 2);
  await shot("desktop-receipts");
  host.delayEcho = false; host.postGate = null;
  for (let n = 0; n < 2; n++) {
    host.waiting.push({type: "user", id: "delayed" + n, text: repeat, waiting: true}); changed();
    await copies.getByRole("button", {name: "立即发送"}).nth(n).waitFor();
    assert.equal(await copies.count(), 2, "each host echo replaces exactly one receipt");
  }

  // Taken over by choice only, and only once Desktop has finished.
  host.refuse = [422, "Claude Desktop 没有响应这次操作，消息没有发出，请重试。"];
  await field.fill("转过来做");
  await bar.getByRole("button", {name: "立即发送"}).click();
  await button("转到手机继续").click();
  host.refuse = null;
  await button("发送并继续").click();
  await page.getByText("这一轮结束后会自动接续").waitFor();
  assert.ok(opened.length > 0);
  Object.assign(host, {desktop: false, ready: true, busy: false}); host.turns.at(-1).status = "completed"; changed();
  await queued.waitFor({state: "detached"});
  assert.deepEqual(clean(messages.at(-1)), {text: "转过来做"});

  // In a terminal the same choice interrupts the step under way.
  await page.locator(".chat-status.live").waitFor();
  await field.fill("停一下");
  await bar.getByRole("button", {name: "立即发送"}).click();
  await page.waitForFunction(() => !document.querySelector("textarea").value);
  assert.deepEqual(clean(messages.at(-1)), {text: "停一下", note: true, now: true});

  // The user's own terminal runs it: the message waits until the user decides.
  opened.length = 0;
  host.features = [...host.features.filter(name => name !== "desktop-send"), "takeover"]; // it last ran in Desktop
  host.occupied = body => body.takeover ? {connection_notice: "电脑终端里的这一轮结束后会自动接续。"} : {computer_terminal: true, connection_notice: "这段会话正在电脑的终端里运行，启动时没有接通手机。在电脑上退出它之后，消息会自动发出。"};
  Object.assign(host, {ready: false, busy: false, desktop: false}); host.turns.at(-1).status = "completed"; changed();
  await page.reload();
  const before = messages.length;
  await field.fill("在电脑上继续"); await button("发送").or(button("加入待发队列")).first().click();
  await page.getByText("启动时没有接通手机").waitFor();
  await page.waitForTimeout(1500);
  assert.ok(opened.length > 1 && opened.every(body => body.automatic && !("takeover" in body)), "nothing is taken over unasked");
  await shot("computer-terminal");
  await button("转到手机继续").click();
  await page.getByText("电脑终端里的 Claude Code 会退出").waitFor();
  await button("取消").click();
  assert.ok(opened.every(body => !("takeover" in body)));
  await button("转到手机继续").click();
  await button("发送并继续").click();
  await page.getByText("电脑终端里的这一轮结束后会自动接续").waitFor();
  assert.deepEqual(opened.at(-1), {automatic: true, takeover: true});
  assert.equal(messages.length, before);
  Object.assign(host, {ready: true}); changed();
  await queued.waitFor({state: "detached"});
  assert.deepEqual(clean(messages.at(-1)), {text: "在电脑上继续"});
  host.occupied = null;

  // A session that never starts says where it stopped.
  Object.assign(host, {ready: false, desktop: false, busy: false, turns: [], open: [422, "Claude Code 停在启动画面，需要在电脑的终端里确认后才能继续：\nAdding a new directory:\n/work/other"]});
  await page.reload();
  await field.fill("Hi"); await button("发送").click();
  const answer = page.getByRole("button", {name: "发送并继续"});
  if (await answer.isVisible().catch(() => false)) await answer.click();
  await page.getByText("需要在电脑的终端里确认").waitFor();
  await button("再次连接").waitFor();
  await shot("stuck");
  assert.deepEqual(errors, []);
  console.log("Verified messages through Claude Desktop, send now, the queue, refusals, files without descriptions, questions of Desktop, taking over by choice and a session stuck at its start");
} finally {
  await browser.close();
}
