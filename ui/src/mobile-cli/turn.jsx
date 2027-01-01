import { mobileText } from "./language.mjs";
import React from "react";
import { FileText, Images, Zap } from "lucide-react";
import { MessageBody } from "./transcript";
import { MessageImages } from "./message-images";
import { ChangeSummary, Steps } from "./steps";
import { itemGroups, turnItems } from "./live-session.mjs";
import { activeTurn as active } from "./message-queue.mjs";
import { splitAttachments } from "./attachments.mjs";

export const labels = {
  queued: mobileText("消息已送达"),
  running: mobileText("正在运行"), stopping: mobileText("正在停止"), completed: mobileText("已完成"),
  failed: mobileText("运行失败"), stopped: mobileText("已停止"), interrupted: mobileText("运行中断"),
};

function FileNames({ files }) {
  if (!files?.length) return null;
  return <ul className="message-files" aria-label={mobileText("附件")}>{files.map((name, index) => <li key={index}><FileText size={15} /><span>{name}</span></li>)}</ul>;
}

// onHurry sends a message at once that waits for the step under way.
export const Turn = React.memo(function Turn({ turn, sessionID, desktop, latest, answering, onDenied, preview, onPreview, onHurry }) {
  const items = turnItems(turn);
  const groups = itemGroups(items);
  const working = latest && active(turn.status) && !turn.approval;
  return <>
    <article className="message user" aria-label={mobileText("你的消息")}>
      {turn.prompt && <OutgoingMessage text={turn.prompt} />}
      <FileNames files={turn.prompt_files} />
      <MessageImages sessionID={sessionID} images={turn.prompt_images} onDenied={onDenied} preview={preview} onPreview={onPreview} />
    </article>
    <article className="message" aria-label={mobileText("回复")}>
      {turn.items_dropped && <p className="note">{mobileText("这一轮较长，较早的步骤保存在电脑上。")}</p>}
      {groups.map((group, index) => group.kind === "steps" ? <Steps key={group.key} items={group.items} live={working && index === groups.length - 1}
        sessionID={sessionID} preview={preview} onPreview={onPreview} onDenied={onDenied} />
        : group.kind === "user" ? <div key={group.key} className="message user steered" role="note" aria-label={mobileText("运行中补充的消息")}>
          <small>{group.item.waiting ? (desktop ? mobileText("消息已送达") : mobileText("Claude 完成当前步骤后收到")) : mobileText("运行中补充")}
            {group.item.waiting && onHurry && <button type="button" className="queued-resume" title={mobileText("不等当前步骤，让 Claude 马上处理")} onClick={() => onHurry(group.item)}><Zap size={12} />{mobileText("立即发送")}</button>}</small>
          {(group.item.text || !group.item.waiting) && <OutgoingMessage text={group.item.text} />}
          {!group.item.text && group.item.waiting && <p className="note photo-note"><Images size={14} />{mobileText("带附件的消息")}</p>}
          <FileNames files={group.item.files} />
          <MessageImages sessionID={sessionID} images={group.item.images} onDenied={onDenied} preview={preview} onPreview={onPreview} /></div>
        : <MessageBody key={group.key} text={group.item.text} />)}
      <MessageImages sessionID={sessionID} images={turn.images} onDenied={onDenied} preview={preview} onPreview={onPreview} />
      {turn.truncated && <p className="note">{mobileText("本轮输出超过记录上限，仅显示已保存的部分。")}</p>}
      {working && groups.at(-1)?.kind !== "steps" && <p className="thinking-line" role="status"><i /><i /><i /><span>{turn.status === "queued" ? mobileText("等待 Claude 开始") : answering && groups.length ? mobileText("正在回复") : mobileText("正在思考")}</span></p>}
      {!active(turn.status) && <ChangeSummary items={items} />}
      {turn.error && <div className="turn-error">{turn.error}</div>}
      {turn.denied_tools?.length > 0 && <div className="turn-tools">{mobileText("以下工具需要授权，本次调用已拒绝。")}<span>{turn.denied_tools.join("、")}</span></div>}
      {["failed", "interrupted", "stopped"].includes(turn.status) && <p className="note">{labels[turn.status]}</p>}
    </article>
  </>;
});

export function OutgoingMessage({ text }) {
  const message = splitAttachments(text);
  return <>{message.text && <MessageBody text={message.text} />}<FileNames files={message.files} />
    {message.count > 0 && <p className="note photo-note"><Images size={14} />{mobileText("{0} 张图片", message.count)}</p>}</>;
}
