import React, { useState } from "react";
import { LoaderCircle } from "lucide-react";
import { mobileText } from "./language.mjs";

const models = { "": mobileText("默认"), opus: "Opus", sonnet: "Sonnet", haiku: "Haiku", fable: "Fable" };
const efforts = { "": mobileText("默认"), low: mobileText("低"), medium: mobileText("中"), high: mobileText("高"), xhigh: mobileText("很高"), max: mobileText("最高") };
const permissions = { "": mobileText("默认"), manual: mobileText("逐项询问"), acceptEdits: mobileText("自动接受编辑"), plan: mobileText("只做计划"), auto: mobileText("自动判断") };

export function modelName(id = "") {
  const [, family, major, minor] = id.match(/^claude-([a-z]+)-(\d+)(?:-(\d{1,2}))?(?:$|-|\[)/) || [];
  return family ? family[0].toUpperCase() + family.slice(1) + " " + major + (minor ? "." + minor : "") : id;
}

export function currentOptions(session) {
  const { model, effort, permission_mode: mode } = session.current || {};
  return [(model && models[model]) || modelName(model), efforts[effort || " "],
    mode === "bypassPermissions" ? mobileText("跳过所有权限（电脑上设置）") : permissions[mode || " "]].filter(Boolean).join(" · ");
}

function Choice({ title, values, value, onChange, disabled }) {
  return <fieldset className="choice" disabled={disabled}>
    <legend>{title}</legend>
    <div>{Object.entries(values).map(([key, label]) =>
      <button type="button" key={key} aria-pressed={value === key} onClick={() => onChange(key)}>{label}</button>)}</div>
  </fieldset>;
}

export function SessionOptions({ session, busy, onApply }) {
  const mode = session.current?.permission_mode;
  const initial = { model: session.options?.model || "", effort: session.options?.effort || "",
    permission_mode: session.options?.permission_mode || (mode in permissions ? mode : "") };
  const [chosen, setChosen] = useState(initial);
  const [state, setState] = useState(null);
  const reason = session.claude_desktop ? mobileText("先发消息转到手机，再切换这些选项。") : busy ? mobileText("请等这一轮结束后再切换。") : "";
  const changed = Object.keys(chosen).some(key => chosen[key] !== initial[key]);
  const choose = key => value => { setState(null); setChosen(old => ({ ...old, [key]: value })); };
  const apply = async () => {
    setState({ saving: true });
    try {
      const reply = await onApply(chosen);
      setState({ message: reply?.restarted ? mobileText("已切换，正在接续会话。") : mobileText("已保存，下次发消息时生效。") });
    } catch (error) { setState({ error: error.message }); }
  };
  return <section className="session-options" aria-label={mobileText("模型和权限")}>
    <Choice title={mobileText("模型")} values={models} value={chosen.model} onChange={choose("model")} disabled={Boolean(reason) || state?.saving} />
    <Choice title={mobileText("思考强度")} values={efforts} value={chosen.effort} onChange={choose("effort")} disabled={Boolean(reason) || state?.saving} />
    <Choice title={mobileText("权限模式")} values={permissions} value={chosen.permission_mode} onChange={choose("permission_mode")} disabled={Boolean(reason) || state?.saving} />
    {(reason || state?.message || state?.error) ? <p className={state?.error ? "note error" : "note"} role="status">{reason || state.message || state.error}</p>
      : <p className="note">{mobileText("应用后会重新接续这段对话，历史保留，后台运行的命令会停止。")}</p>}
    {!reason && <button type="button" className="action primary" disabled={!changed || state?.saving} onClick={apply}>
      {state?.saving && <LoaderCircle size={16} className="spin" />}{mobileText("应用")}</button>}
  </section>;
}
