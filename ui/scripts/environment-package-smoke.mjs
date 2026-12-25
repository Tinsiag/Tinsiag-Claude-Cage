import assert from "node:assert/strict";
import fs from "node:fs/promises";
import { createWorkbench } from "./workbench-fixture.mjs";

// Exports and imports a whole environment against a mocked controller: in the
// settings of an installed Cage, on the first-run page, and back again.
const evidence = process.env.CAGE_PACKAGE_EVIDENCE;
if (evidence) await fs.mkdir(evidence, { recursive: true });
const GiB = 1024 ** 3;
const file = "D:\\备份\\Cage-2026-12-24.cagepkg";
const text = { contentType: "text/plain; charset=utf-8" };
const shoot = async (page, name) => { if (evidence) await page.screenshot({ path: `${evidence}/${name}.png`, fullPage: true }); };
const fits = async page => assert.equal(await page.evaluate(() => document.documentElement.scrollWidth > innerWidth), false, "the page must not scroll sideways");

async function open({ packages, initialization, prepare }) {
  const backend = {
    calls: [], native: [], picked: file, jobs: 0, taken: new Set(),
    found: { created_at: 1798000000, cage_version: "0.2.8", system: "debian-13", package_bytes: 10.5 * GiB, required_bytes: 23 * GiB, problem: "", replaces: true },
    packages: { supported: true, export_blocked: "", import_blocked: "", running: true, replaces: true, default_name: "Cage-2026-12-24.cagepkg", cancelable: false, result: null, ...packages },
  };
  const fixture = await createWorkbench({
    viewport: { width: 1280, height: 920 },
    initialization,
    clientContext: { mode: "local", connection_id: "local", client_platform: "windows", server_platform: "windows", connection: { state: "disconnected" } },
    nativeRequest: body => {
      backend.native.push(body);
      return body.action === "choosePackage" ? backend.picked : null;
    },
    beforeNavigate: async (page, state) => {
      state.status.local_vm_storage = true;
      const accept = (route, kind, message) => {
        state.status.job = { id: `package-${++backend.jobs}`, kind, running: true, message };
        backend.packages = { ...backend.packages, cancelable: true, result: null };
        return route.fulfill({ json: state.status.job });
      };
      await page.addInitScript(() => localStorage.setItem("cage.audio", JSON.stringify({ muted: true })));
      await page.route("**/api/host-tools", route => route.fulfill({ json: { plugins: [], catalog: [] } }));
      await page.route("**/api/agent/jobs/**", route => route.fulfill({ json: state.status.job }));
      await page.route("**/api/environment/package**", route => {
        const action = new URL(route.request().url()).pathname.replace(/^\/api\/environment\/package\/?/, "");
        const body = route.request().method() === "POST" ? route.request().postDataJSON() : null;
        if (body) backend.calls.push({ action, ...body });
        if (action === "") return route.fulfill({ json: backend.packages });
        if (action === "estimate") return route.fulfill({ json: { disk_bytes: 22 * GiB, package_bytes: 10.5 * GiB } });
        if (action === "inspect") return body.path.endsWith(".zip")
          ? route.fulfill({ status: 400, ...text, body: "这不是 Cage 导出包，请选择 .cagepkg 文件" })
          : route.fulfill({ json: backend.found });
        if (action === "export") {
          if (backend.taken.has(body.path) && !body.overwrite) return route.fulfill({ status: 409, ...text, body: "该文件已存在，请换一个文件名" });
          return accept(route, "environment-export", "正在停止 Cage 环境…");
        }
        if (action === "import") {
          if (body.password !== "package-password") return route.fulfill({ status: 400, ...text, body: "导出包密码不正确，或文件已损坏" });
          return accept(route, "environment-import", "正在解包并校验 · 0.0 / 22.1 GiB");
        }
        assert.equal(action, "cancel");
        backend.finish({ canceled: true });
        return route.fulfill({ json: { canceled: true } });
      });
      backend.step = (message, cancelable = true) => {
        state.status.job = { ...state.status.job, message };
        backend.packages = { ...backend.packages, cancelable };
      };
      backend.finish = (job = {}, result = null) => {
        backend.packages = { ...backend.packages, cancelable: false, result: result && { completed_at_ms: Date.now(), ...result } };
        state.status.job = { ...state.status.job, running: false, ...job };
      };
      await prepare?.(page, state, backend);
    },
  });
  fixture.page.setDefaultTimeout(8000);
  const settings = async () => {
    await fixture.page.getByRole("button", { name: "设置", exact: true }).click();
    await fixture.page.getByRole("button", { name: "环境与恢复", exact: true }).click();
  };
  return { ...fixture, backend, settings, calls: action => backend.calls.filter(call => call.action === action) };
}

async function settingsExportAndImport() {
  const { browser, page, state, errors, backend, settings, calls } = await open({
    prepare: (_, state) => { state.status.ready = state.status.vm_running = true; state.status.safety = { gate: { mode: "open", until: new Date(Date.now() + 3600000).toISOString() } }; },
  });
  const panel = page.getByRole("region", { name: "导出与导入" });
  const dialog = page.getByRole("dialog").filter({ has: page.getByLabel("导出包密码", { exact: true }) });
  const field = name => dialog.getByLabel(name, { exact: true });
  try {
    await settings();
    await panel.getByRole("button", { name: "导出环境", exact: true }).click();
    await dialog.getByText("导出时会停止环境，终端和正在运行的 Claude 会话会结束", { exact: false }).waitFor();
    await dialog.getByText("预计大小约 10.50 GiB", { exact: true }).waitFor();
    const submit = dialog.getByRole("button", { name: "停止环境并导出", exact: true });
    assert.equal(await submit.isDisabled(), true, "an empty form must not be submitted");

    // Closing the system's dialog keeps the form as it was.
    backend.picked = "";
    await dialog.getByRole("button", { name: "选择保存位置" }).click();
    assert.equal(await field("保存位置").inputValue(), "");
    backend.picked = file;
    await dialog.getByRole("button", { name: "选择保存位置" }).click();
    await page.waitForFunction(path => [...document.querySelectorAll("input")].some(input => input.value === path), file);
    const lastPicker = () => (({ mode, name }) => ({ mode, name }))(backend.native.filter(body => body.action === "choosePackage").at(-1));
    assert.deepEqual(lastPicker(), { mode: "save", name: "Cage-2026-12-24.cagepkg" });
    await field("导出包密码").fill("package-password");
    await field("确认密码").fill("package-passwort");
    await field("Cage 账户密码").fill("fixture-password");
    await shoot(page, "export-dialog");
    await submit.click();
    await dialog.getByRole("alert").getByText("两次密码不一致").waitFor();
    assert.equal(calls("export").length, 0);
    await field("确认密码").fill("package-password");

    // Replacing a file needs the question of the system's own dialog; a path
    // that was typed or changed afterwards has not been asked about.
    const typed = "D:\\备份\\已有.cagepkg";
    backend.taken.add(file).add(typed);
    await field("保存位置").fill(typed);
    await submit.click();
    await dialog.getByRole("alert").getByText("该文件已存在，请换一个文件名").waitFor();
    assert.equal(calls("export").at(-1).overwrite, false);
    await field("保存位置").fill(file);
    await submit.click();
    await dialog.waitFor({ state: "detached" });
    assert.deepEqual(calls("export").at(-1), { action: "export", path: file, password: "package-password", account_password: "fixture-password", overwrite: true });

    // Progress stays readable, and the export can be cancelled although the
    // other settings wait for it.
    backend.step("正在写入导出包 · 3.2 / 22.1 GiB");
    await panel.getByText("3.2 / 22.1 GiB", { exact: true }).waitFor();
    const bar = panel.getByRole("progressbar", { name: "正在写入导出包" });
    assert.deepEqual([await bar.getAttribute("value"), await bar.getAttribute("max")], ["3.2", "22.1"]);
    assert.equal(await panel.getByRole("button", { name: "导出环境", exact: true }).isDisabled(), true);
    assert.equal(await panel.getByRole("button", { name: "导入环境", exact: true }).isDisabled(), true);
    await panel.scrollIntoViewIfNeeded();
    await shoot(page, "export-progress");
    await page.setViewportSize({ width: 600, height: 700 });
    await panel.scrollIntoViewIfNeeded();
    await shoot(page, "export-progress-compact");
    await fits(page);
    await page.setViewportSize({ width: 1280, height: 920 });
    await panel.getByRole("button", { name: "取消", exact: true }).click();
    await panel.getByText("操作已取消", { exact: true }).waitFor();
    assert.equal(calls("cancel").length, 1);
    assert.equal(await panel.getByText("导出包已保存到", { exact: false }).count(), 0);

    // An export that finished says where the file is, also after a reload.
    await panel.getByRole("button", { name: "导出环境", exact: true }).click();
    await dialog.getByRole("button", { name: "选择保存位置" }).click();
    for (const [name, value] of [["导出包密码", "package-password"], ["确认密码", "package-password"], ["Cage 账户密码", "fixture-password"]]) await field(name).fill(value);
    await submit.click();
    backend.step("正在校验导出包 · 9.8 / 10.5 GiB");
    await panel.getByText("正在校验导出包", { exact: true }).waitFor();
    backend.finish({}, { kind: "export", path: file, bytes: 10.5 * GiB });
    const saved = `导出包已保存到 ${file}（10.50 GiB）。`;
    await panel.getByText(saved, { exact: true }).waitFor();
    await shoot(page, "export-done");
    await page.reload();
    await settings();
    await panel.getByText(saved, { exact: true }).waitFor();

    // Import: a wrong file and a package this computer cannot use are named
    // before any password is sent.
    await panel.getByRole("button", { name: "导入环境", exact: true }).click();
    await field("导出包文件").fill("D:\\备份\\照片.zip");
    await dialog.getByRole("alert").getByText("这不是 Cage 导出包，请选择 .cagepkg 文件").waitFor();
    backend.found.problem = "导出包来自 aarch64 处理器的电脑，不能在本机的 x86_64 处理器上使用";
    await dialog.getByRole("button", { name: "选择导出包" }).click();
    await dialog.getByRole("alert").getByText(backend.found.problem).waitFor();
    assert.deepEqual(lastPicker(), { mode: "open", name: undefined });
    assert.equal(calls("inspect").length, 2, "one answer per file is enough");
    await field("导出包密码").fill("wrong-password");
    await field("Cage 账户密码").fill("fixture-password");
    const replace = dialog.getByRole("button", { name: "替换并导入", exact: true });
    assert.equal(await replace.isDisabled(), true, "a package for another processor must not be imported");
    backend.found.problem = "";
    await dialog.getByRole("button", { name: "选择导出包" }).click();
    await dialog.getByText("本机现有的环境、节点、设置、Claude 账号和密码保险箱会被替换。", { exact: false }).waitFor();
    await dialog.getByText(/^导出于 .+ · Cage 0\.2\.8 · 10\.50 GiB，导入需要约 23\.00 GiB 可用空间$/).waitFor();
    await shoot(page, "import-dialog");
    await replace.click();
    await dialog.getByRole("alert").getByText("导出包密码不正确，或文件已损坏").waitFor();
    assert.equal(await field("导出包文件").inputValue(), file, "a wrong password must keep the form");
    await field("导出包密码").fill("package-password");
    await replace.click();
    await dialog.waitFor({ state: "detached" });
    assert.deepEqual(calls("import").at(-1), { action: "import", path: file, password: "package-password", account_password: "fixture-password", replace: true });
    backend.step("正在解包并校验 · 12.0 / 22.1 GiB");
    await panel.getByText("12.0 / 22.1 GiB", { exact: true }).waitFor();
    assert.equal(await panel.getByRole("button", { name: "取消", exact: true }).isEnabled(), true);
    backend.step("正在切换环境…", false);
    await panel.getByText("正在切换环境…", { exact: true }).waitFor();
    await panel.getByRole("button", { name: "取消", exact: true }).waitFor({ state: "detached" });

    // The page belongs to the environment before, so it loads anew, once.
    backend.finish({}, { kind: "import", archive_id: "0123456789abcdef", key_changed: true, dropped_nodes: 2 });
    const outcome = page.getByRole("dialog").filter({ hasText: "环境已导入" });
    for (const note of ["2 个节点依赖原电脑上的文件或网卡，没有导入。", "本机原来的恢复密钥已失效", "项目文件夹不在导出包里。", "之前的环境保留在"]) await outcome.getByText(note, { exact: false }).waitFor();
    assert.equal(await outcome.getByText("没有可用的代理节点。", { exact: false }).count(), 0);
    await shoot(page, "import-done");
    await page.evaluate(() => { window.beforeImport = true; });
    await outcome.getByRole("button", { name: "进入工作台", exact: true }).click();
    await page.waitForFunction(() => !window.beforeImport);
    await page.getByRole("button", { name: "设置", exact: true }).waitFor();
    await page.waitForResponse(response => response.url().endsWith("/api/status"));
    assert.equal(await page.getByRole("dialog").count(), 0, "a result that was read must not come back");
    assert.deepEqual(errors, []);

    // What cannot be used now is disabled together with the reason.
    const reason = "请先在本机的「设置 → 账户」设置密码，再导出或导入环境";
    Object.assign(backend.packages, { export_blocked: reason, import_blocked: reason });
    state.status.job = { running: false };
    await settings();
    await panel.getByText(reason, { exact: true }).waitFor();
    assert.equal(await panel.getByRole("button", { name: "导出环境", exact: true }).isDisabled(), true);
    assert.equal(await panel.getByRole("button", { name: "导入环境", exact: true }).isDisabled(), true);
    console.log("PASS settings: native and typed paths, password mismatch, existing file, progress, cancellation, export result, package checks, wrong password, replacement and reload");
  } finally { await browser.close(); }
}

// A new computer imports instead of installing: storage is chosen first, and
// afterwards the environment starts without asking for a node again.
async function firstRunImport() {
  let starts = 0;
  const { browser, page, state, errors, backend, calls } = await open({
    initialization: { required: true, tracked: true, started: false },
    packages: { export_blocked: "这台电脑上还没有可以导出的 Linux 环境", running: false, replaces: false, result: { kind: "recovered", completed_at_ms: 1798000000000 } },
    prepare: async (page, state, backend) => {
      backend.found.replaces = false;
      let directory = "C:\\Users\\demo\\.claude-cage\\state";
      await page.route("**/api/host/debian-mirrors", () => assert.fail("an imported environment needs no Debian sources"));
      await page.route("**/api/environment/guest-systems", route => route.fulfill({ json: { fresh: true, available: false } }));
      await page.route("**/api/environment/storage", route => {
        if (route.request().method() === "POST") {
          directory = route.request().postDataJSON().directory;
          state.status.job = { id: "storage", kind: "storage", running: false };
          return route.fulfill({ json: state.status.job });
        }
        return route.fulfill({ json: { directory, has_environment: false } });
      });
      await page.route("**/api/start", route => {
        starts++;
        state.status.job = { id: "start", kind: "start", running: true, message: "正在启动并检查环境" };
        return route.fulfill({ json: state.status.job });
      });
    },
  });
  const section = page.getByRole("region", { name: "从导出包导入" });
  const dialog = page.getByRole("dialog");
  try {
    await section.getByText("上次导入没有完成，Cage 已恢复到导入前的状态，数据没有丢失。").waitFor();
    await page.getByLabel("存储目录", { exact: true }).fill("E:\\Cage 环境");
    await shoot(page, "first-run");
    await section.getByRole("button", { name: "导入环境", exact: true }).click();
    await dialog.getByRole("button", { name: "选择导出包" }).click();
    await dialog.getByText(/^导出于 /).waitFor();
    assert.equal(await dialog.getByText("本机现有的环境", { exact: false }).count(), 0, "a new computer has nothing to replace");
    await dialog.getByLabel("导出包密码", { exact: true }).fill("package-password");
    await dialog.getByLabel("Cage 账户密码", { exact: true }).fill("fixture-password");
    await shoot(page, "first-run-dialog");
    await dialog.getByRole("button", { name: "导入环境", exact: true }).click();
    await page.getByRole("heading", { name: "导入环境", exact: true }).waitFor();
    assert.equal(calls("import").at(-1).replace, false);
    backend.step("正在解包并校验 · 5.0 / 22.1 GiB");
    await page.getByText("5.0 / 22.1 GiB", { exact: true }).waitFor();
    await shoot(page, "first-run-progress");
    await page.setViewportSize({ width: 600, height: 700 });
    await fits(page);
    await page.setViewportSize({ width: 1280, height: 920 });

    // A cancelled import leaves the page as it was before.
    await page.getByRole("button", { name: "取消", exact: true }).click();
    await section.getByRole("button", { name: "导入环境", exact: true }).waitFor();
    assert.equal(starts, 0);

    await section.getByRole("button", { name: "导入环境", exact: true }).click();
    await dialog.getByRole("button", { name: "选择导出包" }).click();
    await dialog.getByLabel("导出包密码", { exact: true }).fill("package-password");
    await dialog.getByLabel("Cage 账户密码", { exact: true }).fill("fixture-password");
    await dialog.getByRole("button", { name: "导入环境", exact: true }).click();
    await page.getByRole("heading", { name: "导入环境", exact: true }).waitFor();
    assert.equal(starts, 0, "nothing starts before the import is complete");
    Object.assign(state.initialization, { started: true, prepared: true, imported: true });
    state.account.guest_system = "debian-13";
    state.status.guest_system = "debian-13";
    backend.finish({}, { kind: "import", key_changed: true, dropped_nodes: 0 });
    await page.getByText("正在启动并检查环境", { exact: true }).waitFor();
    assert.equal(starts, 1, "the imported environment must start by itself, once");
    await shoot(page, "first-run-start");
    Object.assign(state.status, { ready: true, vm_running: true, safety: { gate: { mode: "open", until: new Date(Date.now() + 3600000).toISOString() } }, job: { id: "start", kind: "start", running: false } });
    await page.getByRole("button", { name: "进入工作台", exact: true }).click();
    const outcome = page.getByRole("dialog").filter({ hasText: "环境已导入" });
    await outcome.getByText("项目文件夹不在导出包里。", { exact: false }).waitFor();
    assert.equal(await outcome.getByText("之前的环境保留在", { exact: false }).count(), 0, "nothing was replaced");
    await outcome.getByRole("button", { name: "知道了", exact: true }).click();
    await outcome.waitFor({ state: "detached" });
    assert.equal(starts, 1);
    assert.deepEqual(errors, []);
    console.log("PASS first run: recovery notice, storage before import, cancellation, single automatic start and outcome");
  } finally { await browser.close(); }
}

// Cage was closed between the import and the first start.
async function resumeImported() {
  let starts = 0;
  const { browser, page, state, errors } = await open({
    initialization: { required: true, tracked: true, started: true, prepared: true, imported: true },
    packages: { running: false },
    prepare: async (page, state) => {
      await page.route("**/api/host/debian-mirrors", () => assert.fail("an imported environment needs no Debian sources"));
      await page.route("**/api/environment/guest-systems", route => route.fulfill({ json: { fresh: false, available: false } }));
      await page.route("**/api/start", route => {
        starts++;
        state.status.job = { id: "start", kind: "start", running: true, message: "正在启动并检查环境" };
        return route.fulfill({ json: state.status.job });
      });
    },
  });
  try {
    await page.getByText("导入的环境已经装好，接下来启动它并检查网络。", { exact: true }).waitFor();
    await page.getByRole("button", { name: "继续安装", exact: true }).click();
    await page.getByText("正在启动并检查环境", { exact: true }).waitFor();
    assert.equal(starts, 1);
    assert.deepEqual(errors, []);
    console.log("PASS resumed: an imported environment starts without another installation step");
  } finally { await browser.close(); }
}

// Going back to what an import replaced takes the password of then.
async function restoreReplaced() {
  const { browser, page, state, errors, backend, settings } = await open({
    prepare: async (page, state, backend) => {
      state.status.ready = state.status.vm_running = true;
      const archive = { id: "0123456789abcdef", kind: "import", state: "ready", needs_password: true, created_at: 1798000000, bytes: 9 * GiB };
      await page.route("**/api/environment/device-reset**", route => {
        if (route.request().method() === "GET") return route.fulfill({ json: { supported: true, runtime_kind: "qemu", vm_running: true, ready: true, current: {}, targets: [], protected: [], archives: [archive], recovery_batches: [] } });
        const body = route.request().postDataJSON();
        backend.calls.push({ action: "restore", ...body });
        if (body.account_password !== "earlier-password") return route.fulfill({ status: 400, ...text, body: "密码不正确。旧环境使用导入前的 Cage 账户密码" });
        state.status.job = { id: "restore", kind: "device-reset-restore", running: true, message: "正在切换环境…" };
        backend.packages = { ...backend.packages, result: null };
        return route.fulfill({ json: state.status.job });
      });
    },
  });
  try {
    await settings();
    const row = page.locator(".setting-summary-row").filter({ hasText: "导入前的环境" });
    await row.getByText("9.00 GiB", { exact: false }).waitFor();
    await row.getByRole("button", { name: "回滚到此旧机" }).click();
    const dialog = page.getByRole("dialog").filter({ hasText: "回滚到这个旧环境？" });
    const confirm = dialog.getByRole("button", { name: "确认回滚旧机", exact: true });
    assert.equal(await confirm.isDisabled(), true);
    await dialog.getByLabel("导入前的 Cage 账户密码", { exact: true }).fill("fixture-password");
    await shoot(page, "restore-dialog");
    await confirm.click();
    await dialog.getByRole("alert").getByText("密码不正确。旧环境使用导入前的 Cage 账户密码").waitFor();
    await dialog.getByLabel("导入前的 Cage 账户密码", { exact: true }).fill("earlier-password");
    await confirm.click();
    await dialog.waitFor({ state: "detached" });
    assert.deepEqual(backend.calls.at(-1), { action: "restore", kind: "archive", id: "0123456789abcdef", account_password: "earlier-password" });
    backend.finish({}, { kind: "restore", archive_id: "fedcba9876543210", key_changed: true });
    const outcome = page.getByRole("dialog").filter({ hasText: "已恢复旧环境" });
    await outcome.getByText("之前的环境保留在", { exact: false }).waitFor();
    assert.equal(await outcome.getByText("本机原来的恢复密钥已失效", { exact: false }).count(), 0, "the earlier account came back whole");
    await outcome.getByRole("button", { name: "进入工作台", exact: true }).click();
    await outcome.waitFor({ state: "detached" });
    assert.deepEqual(errors, []);
    console.log("PASS restore: archive label, password of then, outcome and reload");
  } finally { await browser.close(); }
}

const scenarios = { settings: settingsExportAndImport, "first-run": firstRunImport, resumed: resumeImported, restore: restoreReplaced };
const wanted = process.argv.slice(2);
for (const [name, run] of Object.entries(scenarios)) if (!wanted.length || wanted.includes(name)) await run();
