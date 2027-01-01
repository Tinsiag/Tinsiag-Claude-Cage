// Run against the mobile Vite entry. A stand-in computer plays Claude Desktop.
import assert from "node:assert/strict";
import { createRequire } from "node:module";

const require = createRequire(import.meta.url);
const playwright = require(process.env.CAGE_PLAYWRIGHT_MODULE || "playwright");
const engine = process.env.CAGE_TEST_BROWSER || "webkit";
const browser = await playwright[engine].launch();
try {
  const page = await browser.newPage({viewport: {width: 390, height: 844}, isMobile: true, hasTouch: true, userAgent: "CageMobile/1"});
  page.setDefaultTimeout(5000);
  const errors = [];
  page.on("pageerror", error => errors.push(error.message));
  const one = "11111111-1111-4111-8111-111111111111", two = "22222222-2222-4222-8222-222222222222";
  const epoch = "a6744768-5b44-4baf-9378-df5ec1b20f6b";
  const long = n => Array.from({length: 12}, (_, i) => ({type: "text", text: `第 ${n} 段回复，第 ${i + 1} 行。`}));
  const turn = (id, prompt, items, status = "completed") => ({id, prompt, items, status});
  const chats = {
    [one]: {title: "周末计划", turns: [turn(one + ".5", "第三个问题", long(3)), turn(one + ".7", "第四个问题", long(4))], older: [turn(one + ".1", "第一个问题", long(1)), turn(one + ".3", "第二个问题", long(2))]},
    [two]: {title: "很长很长很长很长很长很长很长很长很长很长很长很长的标题", turns: [turn(two + ".1", "另一段", [{type: "thinking", text: "想了一下"}, {type: "text", text: "| 甲 | 乙 |\n| --- | --- |\n| 1 | 2 |"}])], older: []},
  };
  const host = {listed: true, features: ["live", "chat"], problem: null, open: one, busy: false, draft: false, choice: false, page: "chat", seq: 1};
  const commands = [], waiting = new Set();
  const photo = "a.c4a7c4a7-0000-4000-8000-000000000000." + "a".repeat(32) + ".png";
  const reads = [];
  const pixels = await page.evaluate(() => [32, 640].map(width => {
    const canvas = document.createElement("canvas");
    canvas.width = width;
    canvas.height = width / 2;
    canvas.getContext("2d").fillRect(0, 0, width, width / 2);
    return canvas.toDataURL().split(",")[1];
  }));
  const list = () => Object.entries(chats).map(([id, chat]) => ({id, title: chat.title}));
  const snapshot = () => {
    const chat = chats[host.open], shown = host.page === "chat" ? chat.turns : [];
    return {page: host.page, chat: host.page === "chat" ? host.open : "", title: host.page === "chat" ? chat.title : "", busy: host.busy, can_send: host.page !== "other", draft: host.draft, choice: host.choice,
      model: host.model || "Opus", earlier: host.page === "chat" && chat.older.length > 0, live: {epoch, seq: host.seq}, order: shown.map(t => t.id), turns: shown, chats: host.listed ? list() : []};
  };
  const changed = () => { host.seq++; for (const wake of waiting) wake(); waiting.clear(); };
  await page.route("**/api/**", async route => {
    const req = route.request(), url = new URL(req.url());
    if (url.pathname.endsWith("/cli/projects")) return route.fulfill({json: {ready: true, host: "书房电脑", projects: [{name: "项目", path: "/p"}], features: host.features}});
    if (url.pathname.endsWith("/cli/sessions")) return route.fulfill({json: {sessions: []}});
    if (!url.pathname.endsWith("/desktop/chat")) return route.fulfill({status: 409, contentType: "text/plain", body: "没有画面"});
    if (req.method() === "GET") {
      if (Number(url.searchParams.get("after")) === host.seq && !host.problem) await new Promise(resolve => { waiting.add(resolve); setTimeout(resolve, 20000); });
      const answer = host.problem ? {status: host.problem[0], contentType: "text/plain; charset=utf-8", body: host.problem[1]} : {json: snapshot()};
      return route.fulfill(answer).catch(() => {}); // The phone may have left.
    }
    const command = req.postDataJSON();
    if (command.op === "media") {
      const {image, offset, thumbnail} = command.media;
      if (command.chat !== host.open || image !== photo) return route.fulfill({status: 403});
      reads.push([command.chat, Boolean(thumbnail)]);
      const bytes = Buffer.from(pixels[thumbnail ? 0 : 1], "base64");
      return route.fulfill({json: {mime: "image/png", version: image, size: bytes.length, data: bytes.subarray(offset).toString("base64")}});
    }
    commands.push(command);
    if (command.op === "attach") return route.fulfill({json: {start: {upload_id: "u", chunk_size: 45056}, chunk: {received: 4}, finish: {ok: true, path: "/stored/a.txt"}}[command.upload.op]});
    if (host.refuse) return route.fulfill({status: 409, contentType: "text/plain; charset=utf-8", body: host.refuse});
    if (command.op === "models") return route.fulfill({json: {models: ["Opus", "Test 7.1"], ...(host.efforts && {efforts: host.efforts})}});
    if (command.op === "model") host.model = command.model;
    if (command.op === "effort") host.model = "Test 7.1 " + command.effort;
    if (command.op === "open") Object.assign(host, {open: command.chat, page: "chat"});
    if (command.op === "new") host.page = "new";
    if (command.op === "list") Object.assign(host, {page: "new", listed: true});
    if (command.op === "earlier") { const chat = chats[host.open]; chat.turns = [...chat.older, ...chat.turns]; chat.older = []; }
    if (command.op === "stop") { host.busy = false; chats[host.open].turns.at(-1).status = "completed"; }
    if (command.op === "send") { host.busy = true; chats[host.open].turns.push(turn(host.open + "." + (9 + commands.length), command.text || "", [], "running")); }
    changed();
    return route.fulfill({json: {ok: true}});
  });
  const bar = page.getByLabel("分区");
  const heading = page.locator(".chat-heading h1");
  const article = name => page.getByRole("article", {name});
  const drawer = async () => { if (!await page.locator(".workspace-drawer[open]").count()) await page.getByLabel("展开侧栏").click(); };
  await page.goto((process.env.CAGE_UI_URL || "http://127.0.0.1:5399") + "/mobile.html");

  // The list does not grow wider than the sidebar, and the open chat is marked.
  await bar.getByRole("button", {name: "聊天"}).click();
  await page.getByRole("button", {name: "周末计划"}).waitFor();
  assert.equal(await page.locator('.chat-link[aria-current="page"]').innerText(), "周末计划");
  assert.ok(await page.locator(".desktop-chats").evaluate(e => e.scrollWidth <= e.clientWidth));
  assert.deepEqual(commands, [], "reading the list must not change the computer");
  await page.getByRole("button", {name: "周末计划"}).click();
  await article("回复").nth(1).waitFor();
  assert.deepEqual(commands, [], "the open chat needs no switch");
  const modelButton = page.locator(".chat-status .chat-model");
  await modelButton.click();
  await page.getByRole("button", {name: "Test 7.1"}).waitFor();
  assert.equal(await page.getByText("思考强度").count(), 0);
  await page.getByRole("button", {name: "Test 7.1"}).click();
  await modelButton.filter({hasText: "Test 7.1"}).waitFor();
  assert.deepEqual(commands.map(c => [c.op, c.chat, c.model]), [["models", one, undefined], ["model", one, "Test 7.1"]]);
  // A computer that lists thinking efforts offers them too; an older one does not.
  host.efforts = ["Low", "Extra", "Brand new"];
  await modelButton.click();
  await page.getByRole("button", {name: "很高"}).click();
  await modelButton.filter({hasText: "Test 7.1 Extra"}).waitFor();
  assert.deepEqual([commands.at(-1).op, commands.at(-1).effort, commands.at(-1).model], ["effort", "Extra", undefined]);
  await modelButton.click();
  await page.getByRole("button", {name: "Brand new"}).waitFor();
  assert.deepEqual(await page.locator('.chat-model-dialog [aria-pressed="true"]').allInnerTexts(), ["很高", "Test 7.1"]);
  await page.locator(".chat-model-dialog").getByRole("button", {name: "取消"}).click();
  host.refuse = "未能确认模型已切换，请检查电脑上的模型按钮。";
  await modelButton.click();
  await page.getByText(host.refuse).waitFor();
  host.refuse = "";

  // Earlier messages appear above the line being read.
  const box = page.locator(".desktop-transcript");
  assert.ok(await box.evaluate(e => e.scrollHeight - e.scrollTop - e.clientHeight < 4), "a chat opens at its end");
  await box.evaluate(e => { e.scrollTop = 0; });
  const top = () => page.getByText("第三个问题").evaluate(e => Math.round(e.getBoundingClientRect().top));
  const before = await top();
  await page.getByRole("button", {name: "更早的消息"}).click();
  await page.getByText("第一个问题").waitFor({state: "attached"});
  assert.ok(Math.abs(await top() - before) <= 60, "the text moved while earlier messages were added");
  assert.equal(await page.getByRole("button", {name: "更早的消息"}).count(), 0);

  // A refused message comes back into the field.
  const field = page.getByRole("textbox", {name: "消息"}), send = page.getByRole("button", {name: "发送", exact: true});
  host.refuse = "电脑上已切换到另一段聊天，请确认后再发送。消息没有发出。";
  await field.fill("你好\n第二行");
  await send.click();
  await page.getByText(host.refuse).waitFor();
  assert.equal(await field.inputValue(), "你好\n第二行");
  host.refuse = "";
  await send.click();
  await page.getByRole("button", {name: "停止回复"}).waitFor();
  assert.ok(await modelButton.isDisabled());
  await page.getByText("等当前回复结束再切换").waitFor();
  const sent = commands.filter(c => c.op === "send");
  assert.deepEqual(sent.map(c => [c.chat, c.text]), [[one, "你好\n第二行"], [one, "你好\n第二行"]]);
  assert.notEqual(sent[0].id, sent[1].id);
  assert.equal(await field.inputValue(), "");
  await page.locator(".queued").waitFor({state: "detached"});
  chats[one].turns.at(-1).items = [{type: "text", text: "你好！"}];
  changed();
  await page.getByText("你好！").waitFor();
  await page.getByRole("button", {name: "停止回复"}).click();
  await send.waitFor();

  // Files go up first; while Claude answers, a message can take its place.
  host.features = ["live", "chat", "files", "now"];
  await page.reload();
  await page.getByText("你好！").waitFor();
  await page.locator('input[data-kind="file"]').setInputFiles([{name: "计划.txt", mimeType: "text/plain", buffer: Buffer.from("text")}]);
  await page.locator(".file-tile").getByText("计划.txt").waitFor();
  await send.click();
  await page.locator(".photo-tray").waitFor({state: "detached"});
  const pieces = commands.filter(c => c.op === "attach").map(c => c.upload);
  assert.deepEqual(pieces.map(piece => [piece.op, piece.name, piece.data]), [["start", "计划.txt", undefined], ["chunk", undefined, "dGV4dA=="], ["finish", undefined, undefined]]);
  assert.deepEqual([commands.at(-1).op, commands.at(-1).text, commands.at(-1).attached, commands.at(-1).now], ["send", undefined, ["/stored/a.txt"], undefined]);
  await field.fill("换个说法");
  await page.getByRole("button", {name: "停止回复并立即发送"}).click();
  await page.waitForFunction(() => !document.querySelector("textarea").value);
  assert.deepEqual([commands.at(-1).text, commands.at(-1).now], ["换个说法", true]);
  await page.getByRole("button", {name: "停止回复", exact: true}).click();
  await send.waitFor();

  // A chat has no CLI session ID. Both reads belong to the open chat.
  chats[one].turns.at(-1).prompt_images = [photo];
  changed();
  await page.waitForFunction(() => document.querySelector(".desktop-transcript .message-image img")?.naturalWidth === 32);
  await page.locator(".desktop-transcript .message-image").click();
  await page.waitForFunction(() => document.querySelector("dialog[open] img")?.naturalWidth === 640);
  assert.deepEqual(reads, [[one, true], [one, false]]);
  await page.getByRole("dialog", {name: "查看图片"}).getByRole("button", {name: "关闭", exact: true}).click();
  await page.locator(".message-image-dialog").waitFor({state: "detached"});
  assert.equal(await heading.innerText(), chats[one].title);

  // What only the computer can settle blocks sending.
  await field.fill("稍后再发");
  Object.assign(host, {draft: true}); changed();
  await page.getByText("电脑的输入框里有未发送的内容").waitFor();
  assert.ok(await send.isDisabled());
  Object.assign(host, {draft: false, choice: true}); changed();
  await page.getByText("有一个窗口等你处理").waitFor();
  Object.assign(host, {choice: false}); changed();
  await page.getByText("有一个窗口等你处理").waitFor({state: "detached"});

  // The picture view returns to the chat, and the draft is still there.
  await page.getByRole("button", {name: "打开画面"}).click();
  await box.waitFor({state: "detached"});
  await page.goBack();
  await article("回复").first().waitFor();
  assert.equal(await field.inputValue(), "稍后再发");

  // Switch, start a new chat, and leave a page that is no chat.
  await drawer();
  await page.locator(".chat-link").nth(1).click();
  await page.locator(".md-table").waitFor();
  assert.equal(await heading.innerText(), chats[two].title);
  assert.deepEqual(commands.at(-1).op + commands.at(-1).chat, "open" + two);
  host.page = "other"; changed();
  await page.getByText("电脑当前不在聊天页面").waitFor();
  await box.getByRole("button", {name: "新聊天"}).click();
  await page.getByText("开始新聊天").waitFor();
  assert.equal(await heading.innerText(), "新聊天");

  // With another page on the computer the list is read on request.
  Object.assign(host, {page: "other", listed: false}); changed();
  await drawer();
  await page.getByText("电脑正在显示其他页面").waitFor();
  assert.notEqual(commands.at(-1).op, "list", "the window must not switch by itself");
  await page.getByRole("button", {name: "刷新聊天列表"}).click();
  await page.locator(".chat-link").nth(1).waitFor();
  assert.equal(commands.at(-1).op, "list");
  await page.locator(".workspace-drawer").getByRole("button", {name: "新聊天", exact: true}).click();
  await page.locator(".workspace-drawer[open]").waitFor({state: "detached"});

  // A closed or outdated Claude Desktop says what to do.
  host.problem = [412, "电脑上的 Claude Desktop 没有打开。"]; changed();
  await box.getByText("Claude Desktop 没有打开").waitFor();
  await box.getByRole("button", {name: "在电脑上打开"}).click();
  await box.getByText("正在打开电脑上的 Claude Desktop…").waitFor();
  assert.equal(commands.at(-1).op, "start");
  host.problem = [409, "请先在电脑的 Cage 中更新环境组件。"];
  // A closed window is looked at again after five seconds.
  await box.getByText("请先在电脑的 Cage 中更新环境组件。").waitFor({timeout: 12000});
  host.problem = null;
  await box.getByRole("button", {name: "重新读取"}).click();
  await box.getByText("开始新聊天").waitFor();

  // An older computer has no chats; a restored page says so.
  host.features = ["live"];
  await page.reload();
  await page.getByText("请先更新电脑上的 Cage。").waitFor();
  await drawer();
  assert.equal(await bar.getByRole("button", {name: "聊天"}).count(), 0);
  assert.deepEqual(errors, []);
  console.log("Verified chat list, earlier messages, refused and delivered messages, files, stop and send, stop, blocks, picture round trip, switching, closed Desktop and an older computer");
} finally {
  await browser.close();
}
