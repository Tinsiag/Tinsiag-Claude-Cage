import React from "react";
import { ShieldQuestion } from "lucide-react";
import { mobileText } from "./language.mjs";

// Keep direction-control characters visible when reviewing command text.
const visibleControls = text => text.replace(/[\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069]/g, c => "\\u" + c.charCodeAt(0).toString(16).padStart(4, "0"));

function Lines({ removed, added }) {
  const rows = (text, sign) => text === "" ? [] : visibleControls(text).split("\n").map((line, index) =>
    <tr key={sign + index} className={sign === "+" ? "added" : "removed"}><td>{sign}</td><td>{line}</td></tr>);
  return <div className="diff"><div className="diff-body plain" tabIndex={0}><table><tbody>{rows(removed, "-")}{rows(added, "+")}</tbody></table></div></div>;
}

// Everything the call will do is on screen: what has no view of its own is
// listed by name.
function Arguments({ approval }) {
  const input = approval.input, rest = { ...input }, text = key => typeof input[key] === "string";
  const parts = [];
  if (text("description")) { parts.push(<p key="description" className="note">{visibleControls(input.description)}</p>); delete rest.description; }
  if (text("file_path")) { parts.push(<p key="file" className="approval-file">{visibleControls(input.file_path)}</p>); delete rest.file_path; }
  if (text("command")) { parts.push(<pre key="command" tabIndex={0}>{visibleControls(input.command)}</pre>); delete rest.command; }
  if (approval.tool === "Edit" && text("old_string") && text("new_string")) {
    parts.push(<Lines key="edit" removed={input.old_string} added={input.new_string} />);
    delete rest.old_string; delete rest.new_string;
    if (rest.replace_all === false) delete rest.replace_all; // Changes the one place shown.
  }
  if (approval.tool === "Write" && text("content")) { parts.push(<Lines key="write" removed="" added={input.content} />); delete rest.content; }
  if (Object.keys(rest).length) parts.push(<pre key="rest" tabIndex={0}>{visibleControls(JSON.stringify(rest, null, 2))}</pre>);
  return <div role="group" aria-label={approval.preview ? mobileText("工具参数预览") : mobileText("完整工具参数")}>{parts}</div>;
}

export function Approval({ approval, busy, feedback, onDecide }) {
  // An unreadable argument object cannot be approved.
  const readable = approval.input && typeof approval.input === "object" && !Array.isArray(approval.input);
  return <section className="approval" aria-label={mobileText("工具审批")}>
    <h2><ShieldQuestion size={18} />{mobileText("允许使用 {0}？", approval.tool)}</h2>
    {readable ? <Arguments approval={approval} /> : <p className="note">{mobileText("无法显示完整参数，请拒绝或重新读取。")}</p>}
    {approval.preview && <p className="note">{mobileText("参数预览由 Claude Code 提供。若显示省略内容，请在电脑查看完整参数后处理。")}</p>}
    {feedback && <p className="note" role="status">{feedback.message}</p>}
    <div className="approval-actions">
      <button type="button" className="action secondary" disabled={busy || feedback?.checking} onClick={() => onDecide(false)}>{mobileText("拒绝")}</button>
      <button type="button" className="action primary" disabled={busy || feedback?.checking || !readable} onClick={() => onDecide(true)}>{mobileText("允许一次")}</button>
    </div>
  </section>;
}
