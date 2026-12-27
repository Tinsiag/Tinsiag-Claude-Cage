import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { localizeBackendMessage } from "./backend-message.mjs";
import { formatMessage } from "./message-catalog.mjs";

const read = path => readFileSync(new URL(path, import.meta.url), "utf8");
const languages = JSON.parse(read("../../internal/uilocale/languages.json"));
const catalogs = languages.filter(({ id }) => id !== "zh-CN").map(({ id }) => {
  const catalog = JSON.parse(read(`./locales/${id}.json`));
  const tr = (key, ...args) => formatMessage(catalog[key] ?? key, ...args);
  return { id, catalog, tr, render: message => localizeBackendMessage(message, tr) };
});

test("every workbench job has a localized failure and cancellation notice", () => {
  const jobs = read("../../internal/workbench/jobs.go").match(/func jobName\(kind string\) string \{[\s\S]*?\n\}/)?.[0];
  assert.ok(jobs, "missing jobName in jobs.go");
  const names = Array.from(jobs.matchAll(/:\s*"([^"]+)"/g), match => match[1]);
  assert.ok(names.includes("更新 Claude Desktop") && names.includes("更新应用"));
  for (const name of names) {
    const failure = name + "失败";
    assert.equal(localizeBackendMessage(failure, formatMessage), failure);
    for (const { id, catalog, tr, render } of catalogs) {
      assert.ok(catalog[name]?.trim(), `${id}: missing job name ${name}`);
      assert.equal(render(failure), tr("{0}失败", tr(name)), `${id}: ${failure}`);
      assert.equal(render("已取消：已被" + name + "替换"), tr("已取消：已被{0}替换", tr(name)), id);
    }
  }
  for (const { render } of catalogs) assert.equal(render("项目甲失败"), "项目甲失败");
});

test("component update banners and recovery messages use the active catalog", () => {
  const source = read("../../internal/workbench/environment_versions.go");
  const warnings = Array.from(source.matchAll(/errGuest\w+Required = errors\.New\("([^"]+)"\)/g), match => match[1]);
  const states = Array.from(source.matchAll(/\bmessage :?= "([^"]+)"/g), match => match[1]);
  const progress = Array.from(source.matchAll(/s\.setMessage\("([^"]+)"\)/g), match => match[1]);
  const suffix = source.match(/setGuestUpdateLocked\(true, message\+"([^"]+)"\)/)?.[1];
  assert.ok(warnings.length && states.length && progress.length && suffix);
  for (const message of [...warnings, ...progress, ...states, ...states.map(value => value + suffix)]) {
    assert.equal(localizeBackendMessage(message, formatMessage), message);
    for (const { id, render } of catalogs) {
      const result = render(message);
      assert.notEqual(result, message, `${id}: ${message}`);
      if (id === "ru") assert.doesNotMatch(result, /\p{Script=Han}/u);
    }
  }
});

test("app update failures keep HTTP status codes, causes and recovery advice", () => {
  const about = read("../../internal/appupdate/about.go");
  const metadataErrors = Array.from(about.matchAll(/errors\.New\("([^"]+)"\)/g), match => match[1]);
  assert.ok(metadataErrors.length);
  const messages = [
    ...metadataErrors,
    "更新源返回了无效的版本信息",
    "更新源请求受限，请稍后重试",
    "更新源返回 HTTP 503，请稍后重试",
    "更新源拒绝访问（HTTP 403），请检查所选代理或稍后重试",
    "更新源找不到请求的版本或安装包（HTTP 404）。请稍后检查更新；需要手动安装时，请核对 Cage 发布页面中的对应平台文件。",
    "主机网络无法连接更新源，Cage 代理也不可用：Cage 所选代理未运行",
    "连接应用更新源失败：等待响应超时。请检查主机网络与系统代理；主机连接失败时还会尝试 Cage 所选代理。恢复网络后可重新检测更新。",
    "发行包 SHA-256 校验失败，请重新下载",
  ];
  for (const message of messages) {
    assert.equal(localizeBackendMessage(message, formatMessage), message);
    for (const { id, render } of catalogs) {
      const result = render(message);
      assert.notEqual(result, message, `${id}: ${message}`);
      if (id === "ru") assert.doesNotMatch(result, /\p{Script=Han}/u);
      const code = message.match(/HTTP \d+|SHA-256/)?.[0];
      if (code) assert.ok(result.includes(code), `${id}: ${result}`);
      if (id === "ru" && message.includes("超时")) assert.match(result, /время ожидания|тайм-аут/iu);
    }
  }
});
