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
  const host = {features: ["live", "chat"], problem: null, open: one, busy: false, draft: false, choice: false, page: "chat", seq: 1};
  const commands = [], waiting = new Set();
  const list = () => Object.entries(chats).map(([id, chat]) => ({id, title: chat.title}));
  const snapshot = () => {
    const chat = chats[host.open], shown = host.page === "chat" ? chat.turns : [];
    return {page: host.page, chat: host.page === "chat" ? host.open : "", title: host.page === "chat" ? chat.title : "", busy: host.busy, can_send: host.page !== "other", draft: host.draft, choice: host.choice,
      model: "Opus", earlier: host.page === "chat" && chat.older.length > 0, live: {epoch, seq: host.seq}, order: shown.map(t => t.id), turns: shown, chats: list()};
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
    commands.push(command);
    if (host.refuse) return route.fulfill({status: 409, contentType: "text/plain; charset=utf-8", body: host.refuse});
    if (command.op === "open") Object.assign(host, {open: command.chat, page: "chat"});
    if (command.op === "new") host.page = "new";
    if (command.op === "earlier") { const chat = chats[host.open]; chat.turns = [...chat.older, ...chat.turns]; chat.older = []; }
    if (command.op === "stop") { host.busy = false; chats[host.open].turns.at(-1).status = "completed"; }
    if (command.op === "send") { host.busy = true; chats[host.open].turns.push(turn(host.open + ".9", command.text, [], "running")); }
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

  // A closed or outdated Claude Desktop says what to do.
  host.problem = [412, "电脑上的 Claude Desktop 没有打开。"]; changed();
  await box.getByText("Claude Desktop 没有打开").waitFor();
  await box.getByRole("button", {name: "在电脑上打开"}).click();
  await box.getByText("正在打开电脑上的 Claude Desktop…").waitFor();
  assert.equal(commands.at(-1).op, "start");
  host.problem = [409, "请先在电脑的 Cage 中更新环境组件。"];
  await box.getByText("请先在电脑的 Cage 中更新环境组件。").waitFor();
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
  console.log("Verified chat list, earlier messages, refused and delivered messages, stop, blocks, picture round trip, switching, closed Desktop and an older computer");
} finally {
  await browser.close();
}
