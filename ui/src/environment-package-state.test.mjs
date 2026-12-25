import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { localizeBackendMessage } from "./backend-message.mjs";
import { formatBytes, isPackageJob, packageProgress, replacesEnvironment } from "./environment-package-state.mjs";
import { httpErrorMessage } from "./error-message.mjs";
import { formatMessage } from "./message-catalog.mjs";

const read = path => readFileSync(new URL(path, import.meta.url), "utf8");
const languages = JSON.parse(read("../../internal/uilocale/languages.json")).slice(1);

test("only exports and imports count as package jobs, and only a replaced environment needs a fresh page", () => {
  assert.ok(isPackageJob({ kind: "environment-export" }) && isPackageJob({ kind: "environment-import" }));
  assert.ok(!isPackageJob({ kind: "start" }) && !isPackageJob(null));
  assert.ok(replacesEnvironment({ kind: "environment-import" }) && replacesEnvironment({ kind: "device-reset-restore" }));
  assert.ok(!replacesEnvironment({ kind: "environment-export" }) && !replacesEnvironment(undefined));
});

test("package progress separates the step from its amount", () => {
  assert.deepEqual(packageProgress("正在写入导出包 · 3.2 / 22.1 GiB"),
    { step: "正在写入导出包", amount: "3.2 / 22.1 GiB", done: 3.2, total: 22.1 });
  assert.deepEqual(packageProgress("正在停止 Cage 环境…"), { step: "正在停止 Cage 环境…" });
  // A tiny environment rounds to zero and has no share to show.
  assert.deepEqual(packageProgress("正在校验导出包 · 0.0 / 0.0 GiB"), { step: "正在校验导出包" });
  assert.deepEqual(packageProgress(), { step: "" });
});

test("sizes are readable at every magnitude", () => {
  assert.deepEqual([0, undefined, 900, 2048, 5 * 1024 ** 2, 10.5 * 1024 ** 3].map(formatBytes),
    ["0 B", "0 B", "900 B", "2.0 KiB", "5.0 MiB", "10.50 GiB"]);
});

test("messages of an export or import are translated with their values in every language", () => {
  const messages = {
    "正在写入导出包 · 3.2 / 22.1 GiB": ["3.2 / 22.1 GiB"],
    "导出包约 10.5 GiB，所选磁盘只有 4 GiB 可用空间": ["10.5", "4"],
    "导入需要约 24 GiB 可用空间，环境存储所在磁盘只有 9 GiB": ["24", "9"],
    "导出包由 Cage 0.3.0 创建，本机是 0.2.8，请先更新本机的 Cage": ["0.3.0", "0.2.8"],
    "导出包来自 aarch64 处理器的电脑，不能在本机的 x86_64 处理器上使用": ["aarch64", "x86_64"],
    "新环境未能启动，已换回原来的环境：环境尚未就绪": [],
    "新环境未能启动，已换回原来的环境：exit status 255": ["exit status 255"],
    "导出包密码不正确，或文件已损坏": [],
    "密码不正确。旧环境使用导入前的 Cage 账户密码": [],
  };
  for (const { id } of languages) {
    const catalog = JSON.parse(read(`./locales/${id}.json`));
    const localize = (source, ...values) => formatMessage(catalog[source] ?? source, ...values);
    for (const [message, values] of Object.entries(messages)) {
      const result = localizeBackendMessage(message, localize);
      assert.notEqual(result, message, `${id} leaked ${message}`);
      if (id !== "zh-TW") assert.doesNotMatch(result, /\p{Script=Han}/u, `${id}: ${result}`);
      for (const value of values) assert.ok(result.includes(value), `${id} lost ${value} in ${result}`);
    }
    // Requests that failed without a reason name what they were for.
    for (const path of ["export", "import", "inspect"]) {
      const failure = httpErrorMessage(`/environment/package/${path}`, 502, "", "", "POST", localize);
      if (id !== "zh-TW") assert.doesNotMatch(failure, /\p{Script=Han}/u, `${id}: ${failure}`);
    }
  }
  for (const message of Object.keys(messages)) assert.equal(localizeBackendMessage(message, formatMessage), message);
  assert.match(httpErrorMessage("/environment/package/export", 502, "", "", "POST"), /导出环境/);
  assert.match(httpErrorMessage("/environment/package/import", 502, "", "", "POST"), /导入环境/);
});
