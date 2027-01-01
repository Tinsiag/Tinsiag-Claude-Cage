import React, { useEffect, useState } from "react";
import { mobileLocale, mobileText } from "./language.mjs";
import { desktopRequest, request, sessionPath } from "./transport.mjs";
import { usageDelay, usageTime, usageWindow } from "./usage-window.mjs";

function Limit({ name, window, now }) {
  const shown = usageWindow(window, now);
  const detail = !shown ? mobileText("暂无读数") : shown.expired ? mobileText("等待更新")
    : shown.old && shown.seen ? mobileText("{0} 读取", usageTime(shown.seen, now, mobileLocale))
    : shown.reset ? mobileText("{0} 重置", usageTime(shown.reset, now, mobileLocale)) : "";
  const known = shown && !shown.expired;
  return <div className={["plan-limit", known && shown.level, known && shown.old && "old"].filter(Boolean).join(" ")}>
    <span>{name}{known && <strong>{shown.percent}%</strong>}</span><small>{detail}</small>
    <progress aria-hidden="true" value={known ? shown.percent : 0} max={100} />
  </div>;
}

// The limits of the account behind a Code session, or behind the chat of
// Claude Desktop without one. Connection problems show in the conversation.
export function PlanUsage({ session = "", enabled }) {
  const [usage, setUsage] = useState(null);
  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController(), options = { signal: controller.signal };
    let timer, checks = 0;
    const load = async () => {
      try {
        const reply = await (session ? request(sessionPath(session) + "/usage", options) : desktopRequest("/usage", options));
        checks = reply.checking ? checks + 1 : 0;
        if (!controller.signal.aborted) setUsage({ ...reply, now: Date.now() / 1000 });
      } catch { checks = 0; }
      if (!controller.signal.aborted) timer = setTimeout(load, usageDelay(checks));
    };
    void load();
    return () => { clearTimeout(timer); controller.abort(); };
  }, [session, enabled]);
  if (!usage) return null;
  return <div className="plan-usage" role="group" aria-label={mobileText("订阅额度")}>
    {usage.five_hour || usage.seven_day ? <>
      <Limit name={mobileText("5 小时已用")} window={usage.five_hour} now={usage.now} />
      <Limit name={mobileText("本周已用")} window={usage.seven_day} now={usage.now} />
    </> : <small>{usage.checking ? mobileText("正在查询额度…") : mobileText("暂无额度信息")}</small>}
  </div>;
}
