import { mobileText } from "./language.mjs";
import React, { createContext, memo, useContext, useEffect, useRef, useState } from "react";
import { Bot, Brain, ChevronRight, CircleAlert, FileDiff, FilePen, FileText, Globe2, ListTodo, LoaderCircle, Search, SquareTerminal, Wrench, X } from "lucide-react";
import { request, sessionPath } from "./transport.mjs";
import { stepCounts, toolKind, turnChanges } from "./live-session.mjs";
import { MessageImages } from "./message-images";
import "./steps.css";

// Opens the sheet with a step's command, output or changes.
export const DetailContext = createContext(null);

const icons = { edit: FilePen, read: FileText, command: SquareTerminal, search: Search, web: Globe2, agent: Bot, plan: ListTodo, other: Wrench };
const busyLabels = {
  edit: mobileText("正在修改"), read: mobileText("正在读取"), command: mobileText("正在运行"), search: mobileText("正在搜索"),
  web: mobileText("正在上网查询"), agent: mobileText("子任务进行中"), plan: mobileText("正在更新计划"), other: mobileText("正在使用工具"),
};
const doneLabels = {
  edit: mobileText("已修改"), read: mobileText("已读取"), command: mobileText("已运行"), search: mobileText("已搜索"),
  web: mobileText("已上网查询"), agent: mobileText("子任务"), plan: mobileText("已更新计划"), other: mobileText("已使用工具"),
};
const fileName = path => String(path || "").replaceAll("\\", "/").split("/").filter(Boolean).at(-1) || "";

export function stepLabel(item, running) {
  if (item.type === "thinking") return running ? mobileText("正在思考") : mobileText("思考");
  const kind = toolKind(item.name);
  const label = (running && item.status === "called" ? busyLabels : doneLabels)[kind];
  return kind === "other" ? label + " " + item.name : label;
}

export function stepTarget(item) {
  if (item.type === "thinking") return "";
  const kind = toolKind(item.name);
  return kind === "edit" || kind === "read" ? fileName(item.detail) : item.detail || "";
}

function groupSummary(items) {
  const counts = stepCounts(items);
  const parts = [
    counts.edit && mobileText("修改 {0} 次", counts.edit),
    counts.command && mobileText("运行 {0} 条命令", counts.command),
    counts.read && mobileText("读取 {0} 个文件", counts.read),
    counts.search && mobileText("搜索 {0} 次", counts.search),
    counts.web && mobileText("上网查询 {0} 次", counts.web),
    counts.agent && mobileText("{0} 个子任务", counts.agent),
    counts.plan && mobileText("更新计划"),
    counts.other && mobileText("使用工具 {0} 次", counts.other),
  ].filter(Boolean);
  if (counts.thinking) parts.unshift(mobileText("思考"));
  return parts.join(" · ");
}

function Counts({ added, removed }) {
  return <span className="change-counts">{added > 0 && <b className="added">+{added}</b>}{removed > 0 && <b className="removed">−{removed}</b>}</span>;
}

const Thinking = memo(function Thinking({ text, live }) {
  const [open, setOpen] = useState(false);
  const long = text.length > 220;
  return <div className={"step thinking" + (open || live || !long ? " open" : "")}>
    <Brain size={16} />
    <button type="button" disabled={!long || live} aria-expanded={long && !live ? open : undefined} onClick={() => setOpen(value => !value)}>
      <p>{text}</p>{long && !live && <small>{open ? mobileText("收起") : mobileText("展开全部")}</small>}
    </button>
  </div>;
});

const Tool = memo(function Tool({ item, live, sessionID, preview, onPreview, onDenied }) {
  const openDetail = useContext(DetailContext);
  const failed = item.status === "failed", working = live && item.status === "called";
  const Icon = working ? LoaderCircle : failed ? CircleAlert : icons[toolKind(item.name)];
  const target = stepTarget(item);
  const total = (item.changes || []).reduce((sum, change) => ({ added: sum.added + (change.added || 0), removed: sum.removed + (change.removed || 0) }), { added: 0, removed: 0 });
  const content = <>
    <span className="step-text"><span>{stepLabel(item, live)}{failed && <em>{mobileText("失败")}</em>}</span>{target && <strong>{target}</strong>}</span>
    <Counts {...total} />{item.ref && openDetail && <ChevronRight size={15} />}
  </>;
  return <div className={"step tool" + (failed ? " failed" : "")}>
    <Icon size={16} className={working ? "spin" : undefined} />
    {item.ref && openDetail ? <button type="button" onClick={() => openDetail({ title: stepLabel(item, live), references: [item.ref] })}>{content}</button>
      : <div className="step-static">{content}</div>}
    <MessageImages sessionID={sessionID} images={item.images} preview={preview} onPreview={onPreview} onDenied={onDenied} />
  </div>;
});

// The stretch being worked on stays open; a finished one folds to a line.
export function Steps({ items, live, sessionID, preview, onPreview, onDenied }) {
  const [choice, setChoice] = useState(null);
  const shown = item => item.images?.includes(preview) ? preview : null;
  // Folding would close a picture that is being looked at.
  const open = choice ?? (live || items.some(shown));
  const { failed, images } = stepCounts(items);
  return <section className={"steps" + (open ? " open" : "")}>
    <button type="button" className="steps-summary" aria-expanded={open} onClick={() => setChoice(!open)}>
      {live ? <LoaderCircle size={15} className="spin" /> : <ChevronRight size={15} />}
      <span>{groupSummary(items)}</span>
      {images > 0 && <small>{mobileText("{0} 张图片", images)}</small>}
      {failed > 0 && <em>{mobileText("{0} 次失败", failed)}</em>}
    </button>
    {open && <div className="steps-list">{items.map((item, index) => item.type === "thinking"
      ? <Thinking key={index} text={item.text} live={live && index === items.length - 1} />
      : <Tool key={item.id || index} item={item} live={live} sessionID={sessionID} preview={shown(item)} onPreview={onPreview} onDenied={onDenied} />)}</div>}
  </section>;
}

export function ChangeSummary({ items }) {
  const openDetail = useContext(DetailContext);
  const files = turnChanges(items);
  if (!files.length || !openDetail) return null;
  const added = files.reduce((sum, file) => sum + file.added, 0), removed = files.reduce((sum, file) => sum + file.removed, 0);
  return <button type="button" className="change-summary" onClick={() => openDetail({
    title: mobileText("代码改动"), changes: true, references: [...new Set(files.flatMap(file => file.references))],
  })}>
    <FileDiff size={18} />
    <span><strong>{mobileText("改动了 {0} 个文件", files.length)}</strong><small>{files.slice(0, 3).map(file => fileName(file.path)).join("、")}{files.length > 3 ? "…" : ""}</small></span>
    <Counts added={added} removed={removed} /><ChevronRight size={16} />
  </button>;
}

function Diff({ file }) {
  return <section className="diff">
    <h3 title={file.path}>{file.path}</h3>
    <div className="diff-body" tabIndex={0}>{(file.hunks || []).map((hunk, h) => {
      let before = hunk.oldStart, after = hunk.newStart;
      return <table key={h}><tbody>{hunk.lines.map((line, index) => {
        const sign = line[0], kind = sign === "+" ? "added" : sign === "-" ? "removed" : "";
        const number = sign === "-" ? before++ : (sign === "+" ? after++ : (before++, after++));
        return <tr key={index} className={kind}><td>{sign === "\\" ? "" : number}</td><td>{sign === "\\" ? "" : sign}</td><td>{line.slice(1)}</td></tr>;
      })}</tbody></table>;
    })}</div>
    {file.truncated && <p className="note">{mobileText("改动较长，仅显示前面一部分。")}</p>}
  </section>;
}

function mergeFiles(list) {
  const files = new Map();
  for (const file of list) {
    const previous = files.get(file.path);
    files.set(file.path, previous ? { ...previous, truncated: previous.truncated || file.truncated, hunks: [...previous.hunks, ...file.hunks] } : file);
  }
  return [...files.values()];
}

function Detail({ detail, changes }) {
  const patch = detail.patch || [];
  if (changes) return null;
  const input = detail.input && typeof detail.input === "object" ? detail.input : {};
  const command = typeof input.command === "string" ? input.command : "";
  const rest = patch.length ? null : Object.fromEntries(Object.entries(input).filter(([key]) => key !== "command" && key !== "description"));
  return <>
    {input.description && <p className="detail-note">{input.description}</p>}
    {command && <section className="detail-block"><h3>{mobileText("命令")}</h3><pre tabIndex={0}>{command}</pre></section>}
    {rest && Object.keys(rest).length > 0 && <section className="detail-block"><h3>{mobileText("参数")}</h3><dl>{Object.entries(rest).map(([key, value]) =>
      <React.Fragment key={key}><dt>{key}</dt><dd>{typeof value === "string" ? value : JSON.stringify(value, null, 2)}</dd></React.Fragment>)}</dl></section>}
    {patch.map((file, index) => <Diff key={index} file={file} />)}
    {detail.output && <section className="detail-block"><h3>{mobileText("输出")}</h3><pre tabIndex={0}>{detail.output}</pre></section>}
    {!command && !patch.length && !detail.output && !Object.keys(rest || {}).length && <p className="note">{mobileText("这一步没有可显示的内容。")}</p>}
    {detail.truncated && <p className="note">{mobileText("内容较长，仅显示一部分，完整内容保存在电脑上。")}</p>}
  </>;
}

export function Sheet({ title, onClose, children }) {
  const panel = useRef(null);
  useEffect(() => {
    // Back to the button that opened it. A text field would raise the keyboard.
    const opener = document.activeElement?.closest("button");
    panel.current.showModal(); panel.current.focus();
    return () => { if (opener?.isConnected) opener.focus({ preventScroll: true }); };
  }, []);
  return <dialog ref={panel} tabIndex={-1} className="sheet" aria-label={title} onCancel={event => { event.preventDefault(); onClose(); }}
    onClick={event => { if (event.target === panel.current) onClose(); }}>
    <div className="sheet-body">
      <header><h2>{title}</h2><button type="button" className="icon-button" aria-label={mobileText("关闭")} onClick={onClose}><X size={20} /></button></header>
      <div className="sheet-content">{children}</div>
    </div>
  </dialog>;
}

export function DetailSheet({ sessionID, target, onClose, onDenied }) {
  const [details, setDetails] = useState(null);
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState(0);
  const key = target.references.join(" ");
  useEffect(() => {
    const controller = new AbortController();
    setDetails(null); setError("");
    (async () => {
      const list = [];
      // One at a time keeps a large change set from filling the link.
      for (const reference of key.split(" ")) {
        list.push(await request(sessionPath(sessionID) + "/detail", { body: { reference }, signal: controller.signal }));
        if (target.changes && !controller.signal.aborted) setDetails([...list]);
      }
      if (!controller.signal.aborted) setDetails(list);
    })().catch(failure => {
      if (controller.signal.aborted) return;
      if (failure.status === 401 || failure.status === 423) onDenied(failure);
      else setError(failure.status === 404 ? mobileText("这一步的记录已经变化，请关闭后重新打开。") : failure.message);
    });
    return () => controller.abort();
  }, [sessionID, key, target.changes, attempt, onDenied]);
  const files = target.changes && details ? mergeFiles(details.flatMap(detail => detail?.patch || [])) : null;
  return <Sheet title={target.title} onClose={onClose}>
    {!details && !error && <p className="sheet-wait" role="status"><LoaderCircle size={18} className="spin" />{mobileText("正在读取…")}</p>}
    {files ? <>{files.map(file => <Diff key={file.path} file={file} />)}<p className="note">{mobileText("只包含 Claude 记录下来的改动，命令间接改的文件可能不在内。")}</p></>
      : details?.map((detail, index) => <Detail key={index} detail={detail || {}} changes={target.changes} />)}
    {error && <div className="notice" role="alert">{error}<button type="button" className="action secondary" onClick={() => setAttempt(value => value + 1)}>{mobileText("重新读取")}</button></div>}
  </Sheet>;
}
