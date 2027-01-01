import { mobileText } from "./language.mjs";
import React, { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { ArrowDown, ArrowUp, ChevronDown, ChevronsUp, LoaderCircle, MessageCircle, Monitor, Plus, RefreshCw, Square, Zap } from "lucide-react";
import { chatRequest, accessDenied } from "./transport.mjs";
import { sessionFailureMessage } from "./session-recovery.mjs";
import { chatProblem, chatQuery, chatTextLimit, mergeChat, pendingShown, runChatCommand } from "./desktop-chat-state.mjs";
import { OutgoingMessage, Turn } from "./turn.jsx";
import { TranscriptContext } from "./transcript-media";
import { useTranscriptScroll } from "./transcript-scroll.mjs";
import { withAttachments } from "./attachments.mjs";
import { AttachmentButton, AttachmentTray, useAttachments } from "./attachment-bar.jsx";
import { uploadToChat } from "./session-photos.mjs";
import { PlanUsage } from "./plan-usage.jsx";

const draftKey = "desktop-chat";

// Follows the one Claude Desktop window of the computer. The list of chats in
// the sidebar and the open chat share it.
export function useDesktopChat({ enabled, refresh, onDenied }) {
  const [state, setState] = useState(null);
  const [problem, setProblem] = useState(null);
  const [working, setWorking] = useState(null);
  const [failure, setFailure] = useState("");
  const [reload, setReload] = useState(0);
  const latest = useRef(null), busy = useRef(false), denied = useRef(onDenied);
  denied.current = onDenied;
  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    let timer, failures = 0;
    const poll = async () => {
      let delay = 0;
      try {
        const reply = await chatRequest(chatQuery(latest.current?.live, failures), { signal: controller.signal });
        if (controller.signal.aborted) return;
        failures = 0;
        if (reply) {
          const next = mergeChat(latest.current, reply);
          latest.current = next || { ...latest.current, live: null };
          if (next) setState(next);
        }
        setProblem(null);
      } catch (error) {
        if (controller.signal.aborted) return;
        if (accessDenied(error)) { latest.current = null; setState(null); denied.current(error); return; }
        const next = chatProblem(error, ++failures);
        if (next.kind === "closed" || next.kind === "opening") { latest.current = null; setState(null); failures = 0; }
        setProblem({ ...next, message: next.message && sessionFailureMessage(error) });
        delay = next.delay;
      }
      if (delay !== null) timer = setTimeout(poll, delay);
    };
    void poll();
    return () => { clearTimeout(timer); controller.abort(); };
  }, [enabled, refresh, reload]);
  const retry = useCallback(() => { setProblem(null); setFailure(""); setReload(n => n + 1); }, []);
  // One operation at a time: they all work the same window.
  const run = useCallback(async (op, values = {}) => {
    if (busy.current) return false;
    busy.current = true; setWorking({ op, ...values }); setFailure("");
    try {
      const result = await runChatCommand({
        command: { id: crypto.randomUUID(), op, ...values }, epoch: latest.current?.live?.epoch,
        send: body => chatRequest("", { body }), wait: ms => new Promise(resolve => setTimeout(resolve, ms)),
      });
      if (op === "models") {
        if (!result?.models?.length) throw new Error(mobileText("未能读取可选模型，请在电脑上检查模型菜单。"));
        return result;
      }
      if (op === "start") { setProblem({ kind: "opening" }); setReload(n => n + 1); }
      return true;
    } catch (error) {
      if (accessDenied(error)) denied.current(error); else setFailure(sessionFailureMessage(error));
      return false;
    } finally { busy.current = false; setWorking(null); }
  }, []);
  const show = useCallback((op, values) => {
    const shown = latest.current;
    if (op === "open" && shown?.page === "chat" && shown.chat === values.chat || op === "new" && shown?.page === "new") return true;
    return run(op, values);
  }, [run]);
  return { state, problem, working, failure, setFailure, retry, run, show, onDenied };
}

function Unavailable({ chat, ready, onPicture }) {
  const { problem, working, failure } = chat;
  if (!ready) return <p className="nav-note">{mobileText("请先在电脑上启动 Cage。")}</p>;
  if (working?.op === "start" || problem?.kind === "opening") return <div className="center-message" role="status">
    <LoaderCircle size={25} className="spin" /><strong>{mobileText("正在打开电脑上的 Claude Desktop…")}</strong></div>;
  if (problem?.kind === "closed" || problem?.kind === "failed") return <div className="center-message" role="alert">
    <MessageCircle size={25} strokeWidth={1.6} /><strong>{problem.kind === "closed" ? mobileText("Claude Desktop 没有打开") : mobileText("暂时不能查看聊天")}</strong>
    {(failure || problem.kind === "failed" && problem.message) && <p className="note">{failure || problem.message}</p>}
    {problem.kind === "closed" ? <button type="button" className="action primary" onClick={() => chat.run("start")}>{mobileText("在电脑上打开")}</button>
      : <button type="button" className="action secondary" onClick={chat.retry}><RefreshCw size={15} />{mobileText("重新读取")}</button>}
    {problem.kind === "failed" && <button type="button" className="action" onClick={onPicture}><Monitor size={16} />{mobileText("打开画面")}</button>}</div>;
  return <div className="center-message" role="status"><LoaderCircle size={25} className="spin" /><strong>{problem?.kind === "retry" ? mobileText("正在重新连接电脑…") : mobileText("正在读取聊天…")}</strong></div>;
}

export function DesktopChats({ chat, ready, onShow, onPicture }) {
  const { state, working, run } = chat;
  const chats = state?.chats;
  // A narrow window hides its sidebar until it is asked for.
  const asked = useRef("");
  useEffect(() => {
    const epoch = state?.live?.epoch;
    if (!epoch || state.chats || state.page === "other" || asked.current === epoch) return;
    asked.current = epoch;
    void run("list");
  }, [state, run]);
  if (!state) return <Unavailable chat={chat} ready={ready} onPicture={onPicture} />;
  return <section className="desktop-chats" aria-label={mobileText("聊天")}>
    <button type="button" className="tool-link" aria-current={state.page === "new" ? "page" : undefined} onClick={() => onShow("new")}><Plus size={20} /><span><strong>{mobileText("新聊天")}</strong></span></button>
    <div className="row-heading"><h2>{mobileText("最近的聊天")}</h2><button type="button" className="icon-button" aria-label={mobileText("刷新聊天列表")} title={mobileText("刷新聊天列表")}
      disabled={Boolean(working)} onClick={() => run("list")}>{working?.op === "list" ? <LoaderCircle size={17} className="spin" /> : <RefreshCw size={17} />}</button></div>
    {chats?.length ? <ul className="home-sessions">{chats.map(entry => <li key={entry.id}><button type="button" className="chat-link" aria-current={state.page === "chat" && state.chat === entry.id ? "page" : undefined}
      onClick={() => onShow("open", { chat: entry.id })}>{entry.title || mobileText("未命名的聊天")}</button></li>)}</ul>
      : <p className="nav-note" role="status">{working?.op === "list" ? mobileText("正在读取聊天…") : state.page === "other" ? mobileText("电脑正在显示其他页面。点上面的刷新读取聊天，电脑窗口会切到聊天。") : mobileText("没有读到最近的聊天。")}</p>}
    <p className="nav-note">{mobileText("和电脑上的 Claude Desktop 是同一个窗口：在这里切换，电脑也会跟着切换。")}</p>
  </section>;
}

// Claude Desktop's own names, in the words of a session's options.
const effortNames = { Low: mobileText("低"), Medium: mobileText("中"), High: mobileText("高"), Extra: mobileText("很高"), Max: mobileText("最高") };

function ChatModel({ chat }) {
  const { state, working, run } = chat;
  const dialog = useRef(null);
  const [choices, setChoices] = useState({ models: [] });
  const open = async () => {
    const result = await run("models", { chat: state.chat });
    if (result && dialog.current) {
      setChoices(result);
      dialog.current.showModal();
    }
  };
  const choose = (op, value) => { dialog.current.close(); void run(op, { chat: state.chat, [op]: value }); };
  return <>
    <button type="button" className="chat-model" aria-haspopup="dialog" aria-label={mobileText("切换模型") + ": " + state.model}
      disabled={Boolean(working || state.busy || state.choice)} onClick={open}>
      <span>{state.model}</span>{["models", "model", "effort"].includes(working?.op) ? <LoaderCircle size={14} className="spin" /> : <ChevronDown size={14} />}
    </button>
    {createPortal(<dialog className="session-dialog chat-model-dialog" ref={dialog} aria-label={mobileText("切换模型")}>
      <h2>{mobileText("切换模型")}</h2>
      {choices.efforts?.length > 0 && <fieldset className="choice"><legend>{mobileText("思考强度")}</legend>
        <div>{choices.efforts.map(effort => <button type="button" key={effort} aria-pressed={state.model.endsWith(" " + effort)}
          onClick={() => choose("effort", effort)}>{effortNames[effort] || effort}</button>)}</div></fieldset>}
      <fieldset className="choice"><legend>{mobileText("模型")}</legend>
        <div>{choices.models.map(model => <button type="button" key={model} aria-pressed={state.model === model || state.model.startsWith(model + " ")}
          onClick={() => choose("model", model)}>{model}</button>)}</div></fieldset>
      <footer><button type="button" onClick={() => dialog.current.close()}>{mobileText("取消")}</button></footer>
    </dialog>, document.body)}
  </>;
}

export function DesktopChat({ chat, drafts, ready, visible, features = [], sheet, onSheet, headerSlot, onOpenWeb, onPicture, preview, onPreview }) {
  const { state, problem, working, failure, setFailure, run } = chat;
  const [draft, setDraft] = useState(() => drafts.get(draftKey)?.text || "");
  const [pending, setPending] = useState(null);
  const input = useRef(null), alive = useRef(true), first = useRef({ id: "", height: 0 }), denied = useRef(chat.onDenied);
  denied.current = chat.onDenied;
  const canAttach = features.includes("files"), canHurry = features.includes("now");
  const attachments = useAttachments({ files: true, upload: uploadToChat });
  const context = useMemo(() => ({ chatID: state?.chat, openWeb: onOpenWeb }), [state?.chat, onOpenWeb]);
  const turns = state?.turns || [], last = turns.at(-1);
  const showPending = pendingShown(pending, last);
  const switching = working?.op === "open" || working?.op === "new";
  const scroll = useTranscriptScroll([state, showPending, switching]);
  useEffect(() => { alive.current = true; return () => { alive.current = false; }; }, []);
  useEffect(() => { if (pending?.sent && !showPending) setPending(null); }, [pending, showPending]);
  useEffect(() => { scroll.follow.current = true; }, [state?.chat, scroll.follow]);
  useLayoutEffect(() => {
    // Earlier messages appear above. Keep the line being read in place.
    const box = scroll.box.current, before = first.current, id = turns[0]?.id || "";
    if (before.id && id && id !== before.id && turns.some(turn => turn.id === before.id) && !scroll.follow.current) box.scrollTop += box.scrollHeight - before.height;
    first.current = { id, height: box.scrollHeight };
  }, [state]);
  useEffect(() => {
    if (!input.current) return;
    input.current.style.height = "24px";
    input.current.style.height = Math.min(input.current.scrollHeight, 144) + "px";
  }, [draft]);
  const write = text => {
    if (text) drafts.set(draftKey, { text }); else drafts.delete(draftKey);
    if (alive.current) setDraft(text);
  };
  const busy = Boolean(state?.busy), here = state && state.page !== "other";
  const blocked = !here ? "" : state.draft && working?.op !== "send" ? mobileText("电脑的输入框里有未发送的内容，请先在电脑上发送或清空。")
    : state.choice ? mobileText("电脑上的 Claude Desktop 有一个窗口等你处理。") : "";
  const written = Boolean(draft.trim() || attachments.items.length);
  const writable = here && ready && !working && !blocked && attachments.uploading === null && written;
  const sendable = writable && !busy;
  // While Claude answers, a message can take the place of the rest.
  const hurry = writable && busy && canHurry;
  const send = async event => {
    event?.preventDefault();
    const text = draft.trim(), now = hurry;
    if (!sendable && !hurry) return;
    if (new TextEncoder().encode(text).length > chatTextLimit) { setFailure(mobileText("这条消息太长，请分成几条发送。")); return; }
    let stored = [];
    if (attachments.items.length) {
      setFailure("");
      try { stored = await attachments.send(); }
      catch (error) { if (accessDenied(error)) denied.current?.(error); else setFailure(mobileText("附件未发送：{0}", sessionFailureMessage(error))); return; }
      if (!stored) return;
    }
    write(""); setPending({ text, shown: withAttachments(text, stored), after: last?.id }); scroll.follow.current = true;
    const sent = await run("send", { chat: state.chat, ...(text ? { text } : {}), ...(now ? { now } : {}), ...(stored.length ? { attached: stored.map(item => item.path) } : {}) });
    if (sent) { attachments.clear(); setPending(old => old && { ...old, sent: true }); }
    else {
      setPending(null);
      const typed = drafts.get(draftKey)?.text;
      write(typed ? text + "\n" + typed : text);
    }
  };
  const title = state?.page === "new" ? mobileText("新聊天") : here && state.title || mobileText("聊天");
  const tone = blocked ? "warn" : busy ? "live" : "";
  const header = <>
    <div className="chat-header chat-header--inline"><div className="chat-heading">
      <h1 title={title}>{title}</h1>
      {state && <p className={"chat-status " + tone} role="status"><i /><span>{busy ? mobileText("等当前回复结束再切换") : blocked ? mobileText("需要在电脑上处理") : "Claude Desktop"}</span>
        {state.model && <ChatModel key={[state.live.epoch, state.chat, state.model, busy, state.choice].join(":")} chat={chat} />}</p>}
    </div></div>
    <button type="button" className="icon-button" aria-label={mobileText("打开画面")} title={mobileText("打开画面")} onClick={onPicture}><Monitor size={20} /></button>
  </>;
  return <>
    {headerSlot ? createPortal(header, headerSlot) : <section className="chat-header chat-header--bar">{header}</section>}
    {state && problem?.kind === "retry" && <p className="progress-line" role="status"><LoaderCircle size={14} className="spin" />{mobileText("正在重新连接电脑…")}</p>}
    {state && problem?.kind === "failed" && <div className="notice" role="alert">{problem.message}<button type="button" className="action secondary" onClick={chat.retry}><RefreshCw size={15} />{mobileText("重新读取")}</button></div>}
    <section className="transcript desktop-transcript" ref={scroll.box} aria-label={mobileText("聊天消息")} onScroll={scroll.onScroll}>
      {switching ? <div className="center-message" role="status"><LoaderCircle size={25} className="spin" /><strong>{mobileText("正在切换聊天…")}</strong></div>
        : !state ? <Unavailable chat={chat} ready={ready} onPicture={onPicture} />
        : !here ? <div className="center-message"><MessageCircle size={25} strokeWidth={1.6} /><strong>{mobileText("电脑当前不在聊天页面")}</strong>
          <p className="note">{mobileText("从侧栏选择一段聊天，或新建聊天。电脑窗口会跟着切换。")}</p>
          <button type="button" className="action primary" disabled={Boolean(working)} onClick={() => run("new")}><Plus size={16} />{mobileText("新聊天")}</button></div>
        : <TranscriptContext.Provider value={context}>
          {state.earlier && <button type="button" className="load-earlier" disabled={Boolean(working)} onClick={() => run("earlier")}>
            {working?.op === "earlier" ? <LoaderCircle size={15} className="spin" /> : <ChevronsUp size={15} />}{mobileText("更早的消息")}</button>}
          {!turns.length && !showPending && <div className="center-message"><MessageCircle size={25} strokeWidth={1.6} /><strong>{mobileText("开始新聊天")}</strong></div>}
          {turns.map(turn => <Turn key={turn.id} turn={turn} latest={turn === last} answering
            onDenied={chat.onDenied} preview={preview} onPreview={onPreview} />)}
          {showPending && <article className="message user queued" aria-label={mobileText("正在发送的消息")}>
            <div className="queued-meta"><span>{mobileText("发送中…")}</span></div><OutgoingMessage text={pending.shown} /></article>}
        </TranscriptContext.Provider>}
    </section>
    <form className="compose" onSubmit={send}>
      {scroll.behind && here && <button type="button" className="jump-latest" onClick={scroll.jump}><ArrowDown size={16} />{mobileText("回到最新")}</button>}
      {state && failure && <div className="notice" role="alert">{failure}</div>}
      {blocked && <div className="notice" role="status">{blocked}<button type="button" className="action secondary" onClick={onPicture}><Monitor size={15} />{mobileText("打开画面")}</button></div>}
      <PlanUsage enabled={ready && visible && features.includes("usage")} />
      <AttachmentTray attachments={attachments} />
      <div className={canAttach ? "composer-field with-attach" : "composer-field"}>
        {canAttach && <AttachmentButton attachments={attachments} disabled={!here || !ready || Boolean(working)} open={sheet?.kind === "attach"} onOpen={() => onSheet({ kind: "attach" })} onClose={() => history.back()} />}
        <textarea ref={input} aria-label={mobileText("消息")} rows="1" value={draft} disabled={!here || !ready}
          placeholder={busy ? (canHurry ? mobileText("可以直接发送，会停下当前回复") : mobileText("可以先写好，回复结束后发送")) : mobileText("给 Claude 发消息")}
          onChange={event => write(event.target.value)} onKeyDown={event => {
            if (event.key === "Enter" && !event.nativeEvent.isComposing && (event.ctrlKey || event.metaKey)) { event.preventDefault(); void send(); }
          }} />
        {busy && <button type="button" className={written && canHurry ? "composer-action secondary" : "composer-action"} aria-label={mobileText("停止回复")} title={mobileText("停止回复")} disabled={Boolean(working)} onClick={() => run("stop")}><Square size={15} fill="currentColor" /></button>}
        {busy ? written && canHurry && <button type="submit" className="composer-action" aria-label={mobileText("停止回复并立即发送")} title={mobileText("停止回复并立即发送")} disabled={!hurry}>{working?.op === "send" ? <LoaderCircle size={19} className="spin" /> : <Zap size={19} />}</button>
          : <button type="submit" className="composer-action" aria-label={mobileText("发送")} title={mobileText("发送")} disabled={!sendable}>{working?.op === "send" ? <LoaderCircle size={19} className="spin" /> : <ArrowUp size={21} />}</button>}
      </div>
    </form>
  </>;
}
