import { mobileBackendText, mobileLocale, mobileText } from "./language.mjs";
import React, { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { createRoot } from "react-dom/client";
import { Archive, ArrowDown, ArrowLeft, ArrowUp, CornerDownRight, ListEnd, LoaderCircle, Menu, MessageCircle, Monitor, MoreHorizontal, Plus, RefreshCw, Smartphone, Square, Terminal, X, Zap } from "lucide-react";
import { RemoteDisplay } from "./remote-browser";
import { CodeNavigation, ProjectTree, WorkspaceDrawer, WorkspaceSidebar, workspaceTools } from "./workspace-drawer";
import { deviceCommand } from "./device-navigation.mjs";
import { notificationTarget } from "./notification-route.mjs";
import cageLogo from "../logo.png";
import { accessDenied, request, sessionPath } from "./transport.mjs";
import { recoverPendingMessage, retryableSessionError, sessionFailureMessage, sessionRetryDelay, sessionRetryLimit } from "./session-recovery.mjs";
import { activeTurn as active, activeTurnIdForQueue, canDrainQueue, canEditDraft, canSendImmediately, dequeueMessage, desktopEchoed, desktopReceipt, enqueueMessage, inDesktop, reconcileDesktopReceipts, reconcileDispatchError, reconcileQueueWithSnapshot, refusedByDesktop, removeQueuedMessage, shouldRetryOnQueueAction } from "./message-queue.mjs";
import { SessionActionDialog, relativeTime, sortSessions } from "./session-row";
import { ArchivedSessions } from "../cli-sessions";
import { SessionAccount } from "../session-account";
import { PausedSession } from "../paused-session";
import { useTranslation } from "../interface-language.mjs";
import "./mobile.css";
import { IconHints } from "../icon-hints.jsx";
import { TranscriptContext } from "./transcript-media";
import { DetailContext, DetailSheet, Sheet, stepLabel, stepTarget } from "./steps";
import { currentStep, mergeLive, turnItems, withAcknowledged } from "./live-session.mjs";
import { withAttachments } from "./attachments.mjs";
import { AttachmentButton, AttachmentTray, useAttachments } from "./attachment-bar.jsx";
import { OutgoingMessage, Turn, labels } from "./turn.jsx";
import { useTranscriptScroll } from "./transcript-scroll.mjs";
import { DesktopChat, DesktopChats, useDesktopChat } from "./desktop-chat.jsx";
import { preference, setPreference } from "./preferences.mjs";
import { Approval } from "./approval.jsx";
import { uploadToSession } from "./session-photos.mjs";
import { SessionOptions, currentOptions } from "./session-options";
import { PlanUsage } from "./plan-usage.jsx";

const nativePhone = navigator.userAgent.includes("CageMobile/1");
const phoneWorkspace = nativePhone || location.pathname === "/";
const tabletMedia = "(min-width: 768px) and (min-height: 540px)";
const matchesTabletWorkspace = () => phoneWorkspace && typeof matchMedia === "function" && matchMedia(tabletMedia).matches;
const dateFormat = new Intl.DateTimeFormat(mobileLocale, { month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" });
function displayTime(value) {
  if (!value) return "";
  const date = new Date(value);
  return Number.isNaN(date.valueOf()) ? "" : dateFormat.format(date);
}
function route() {
  const value = history.state?.cageCLI || (new URLSearchParams(location.search).get("page") === "archived" ? {tool:"archived"} : null);
  const id = value?.displayID || value?.browser;
  const displayID = typeof id === "string" && /^[a-f0-9-]{36}$/.test(id) ? id : "";
  const tool = ["settings", "archived", "chat"].includes(value?.tool) ? value.tool : displayID && ["browser", "claude", "desktop"].includes(value.tool) ? value.tool : displayID ? "browser" : "code";
  return {tool, displayID, project: typeof value?.project === "string" ? value.project : "", session: typeof value?.session === "string" ? value.session : "", ...(value?.from === "chat" ? {from:"chat"} : {})};
}
function saveRoute(next, push) {
  history[push ? "pushState" : "replaceState"]({ ...history.state, cageCLI: next }, "");
}

function Notice({ children, onRetry, label = mobileText("重新读取"), icon: Icon = RefreshCw }) {
  return <div className="notice" role="alert">{children}
    {onRetry && <button type="button" className="action secondary" onClick={onRetry}><Icon size={15} />{label}</button>}
  </div>;
}
function Empty({ icon: Icon, title, children }) {
  return <div className="center-message"><Icon size={25} strokeWidth={1.6} /><strong>{title}</strong>{children && <p className="note">{children}</p>}</div>;
}

function App() {
  const [current, setCurrent] = useState(route);
  const [addressSlot, setAddressSlot] = useState(null);
  const [headerSlot, setHeaderSlot] = useState(null);
  const [wideWorkspace, setWideWorkspace] = useState(matchesTabletWorkspace);
  const [sidebarOpen, setSidebarOpen] = useState(true);
  const [drawer, setDrawer] = useState(() => phoneWorkspace && !matchesTabletWorkspace() && !history.state?.cageCLI && route().tool === "code");
  const drafts = useRef(new Map());
  const [expanded, setExpanded] = useState(() => new Map());
  const [catalog, setCatalog] = useState(null);
  const [error, setError] = useState("");
  const [gate, setGate] = useState("");
  const [notificationNotice, setNotificationNotice] = useState("");
  const [refresh, setRefresh] = useState(0);
  const [visible, setVisible] = useState(!document.hidden);
  const [creating, setCreating] = useState(false);
  const [sessionAction, setSessionAction] = useState(null);
  const [actionBusy, setActionBusy] = useState(false);
  const [sessionActionError, setSessionActionError] = useState("");
  const mutationBusy = useRef(false);
  const catalogGeneration = useRef(0);
  const archivedSessions = useRef(new Set());
  const [devices, setDevices] = useState(() => window.__cageDevices || { current: "", devices: [] });
  const createRequest = useRef(null);
  const openBrowserRequest = useRef(null);
  const browserControls = useRef(null);
  const createBusy = useRef(false);
  const pageGeneration = useRef(0);
  const pendingNotification = useRef(null);
  const accessGeneration = useRef(0);
  const refreshAll = useCallback(() => setRefresh((n) => n + 1), []);
  useEffect(() => {
    const update = event => setDevices(event.detail);
    window.addEventListener("cage-devices", update);
    // Native bridges may become available after the document starts loading.
    if (window.__cageDevices) setDevices(window.__cageDevices);
    return () => window.removeEventListener("cage-devices", update);
  }, []);
  useEffect(() => {
    if (catalog?.host && devices.current) deviceCommand("name", { id: devices.current, name: catalog.host });
  }, [catalog?.host, devices.current]);
  const restricted = useCallback((error) => {
    pendingNotification.current = null;
    setNotificationNotice("");
    pageGeneration.current++;
    accessGeneration.current++;
    drafts.current.clear();
    setSessionAction(null);
    // An unlock can restore the conversation, never the previously open image.
    const next = route();
    if (next.displayID) {
      next.tool = "code";
      next.displayID = "";
      saveRoute(next, false);
    }
    setCurrent(next);
    setGate(error.message); setCatalog(null); setError("");
  }, []);
  useEffect(() => {
    if (!phoneWorkspace || typeof matchMedia !== "function") return;
    const query = matchMedia(tabletMedia);
    const update = () => {
      const next = query.matches;
      setWideWorkspace(next);
      if (next) setDrawer(false);
    };
    update();
    query.addEventListener("change", update);
    return () => query.removeEventListener("change", update);
  }, []);
  useEffect(() => {
    const goBack = () => {
      const next = route();
      if (openBrowserRequest.current?.id !== next.displayID) openBrowserRequest.current = null;
      pageGeneration.current++;
      setCurrent(next); setDrawer(phoneWorkspace && !matchesTabletWorkspace() && !history.state?.cageCLI); setError("");
    };
    const visibility = () => setVisible(!document.hidden);
    const viewport = window.visualViewport;
    const resize = () => {
      if (viewport?.scale === 1) document.documentElement.style.setProperty("--mobile-height", viewport.height + "px");
    };
    resize();
    window.addEventListener("popstate", goBack);
    window.addEventListener("online", refreshAll);
    document.addEventListener("visibilitychange", visibility);
    viewport?.addEventListener("resize", resize);
    return () => {
      window.removeEventListener("popstate", goBack);
      window.removeEventListener("online", refreshAll);
      document.removeEventListener("visibilitychange", visibility);
      viewport?.removeEventListener("resize", resize);
    };
  }, [refreshAll]);
  const sidebarVisible = wideWorkspace ? sidebarOpen : drawer;
  const [sidebarTab, setSidebarTab] = useState("");
  const canChat = Boolean(catalog?.features?.includes("chat"));
  const chatting = current.tool === "chat";
  const desktopChat = useDesktopChat({ enabled: canChat && !gate && visible && catalog.ready && (chatting || sidebarVisible && sidebarTab === "chat"), refresh, onDenied: restricted });
  const open = (project, session = "", push = false) => {
    const next = {tool: "code", displayID: "", project, session};
    pageGeneration.current++;
    setNotificationNotice("");
    saveRoute(next, push); setCurrent(next); setError("");
  };
  useEffect(() => {
    if (!visible) return;
    const controller = new AbortController();
    const options = { signal: controller.signal };
    const expectedAccess = accessGeneration.current;
    let timer;
    const load = async () => {
      const expectedCatalog = catalogGeneration.current;
      try {
        const [info, list] = await Promise.all([request("/projects", options), request("/sessions", options)]);
        if (controller.signal.aborted || expectedAccess !== accessGeneration.current || expectedCatalog !== catalogGeneration.current) return;
        for (const session of list.sessions || []) archivedSessions.current.delete(session.id);
        setCatalog({ ...info, sessions: (list.sessions || []).map(session => list.notice ? {...session, active:false} : session) }); setGate(""); setError(mobileBackendText(list.notice) || "");
        const pending = pendingNotification.current;
        pendingNotification.current = null;
        if (pending && pending.page === pageGeneration.current) {
          const target = notificationTarget(pending.id, info.projects, list.sessions);
          if (target) {
            browserControls.current?.close();
            setExpanded(previous => new Map(previous).set(target.project, true));
            open(target.project, target.session, target.session !== current.session || current.tool !== "code");
            setDrawer(false);
          } else {
            setNotificationNotice(mobileText("提醒中的会话已不可用，请重新选择。"));
            if (matchesTabletWorkspace()) setSidebarOpen(true);
            else setDrawer(true);
          }
        }
      } catch (error) {
        if (controller.signal.aborted || expectedAccess !== accessGeneration.current || expectedCatalog !== catalogGeneration.current) return;
        if (pendingNotification.current?.page === pageGeneration.current && !accessDenied(error)) {
          if (matchesTabletWorkspace()) setSidebarOpen(true);
          else setDrawer(true);
        }
        pendingNotification.current = null;
        if (accessDenied(error)) { restricted(error); return; }
        setError(error.message);
        setCatalog(previous => previous && ({...previous, sessions:previous.sessions.map(session => ({...session, active:false}))}));
      }
      if (!controller.signal.aborted && (sidebarVisible || current.tool !== "code" || !current.session)) timer = setTimeout(load, 5000);
    };
    void load();
    return () => { clearTimeout(timer); controller.abort(); };
  }, [refresh, visible, restricted, current.session, current.tool, sidebarVisible]);
  const updateSession = useCallback((snapshot) => {
    setCatalog((old) => {
      if (!old) return old;
      const { id, workspace, title, revision, updated_at, generation, pinned, custom_title, metadata_set, active, paused } = snapshot;
      if (archivedSessions.current.has(id)) return old;
      const previous = old.sessions.find((s) => s.id === id);
      if (previous && previous.generation === generation && (previous.revision > revision || previous.revision === revision && previous.paused === paused)) return old;
      return { ...old, sessions: [{ ...previous, id, workspace, title, revision, updated_at, generation, pinned, custom_title, metadata_set, active, paused }, ...old.sessions.filter((s) => s.id !== id)] };
    });
  }, []);
  const projects = catalog?.projects || [];
  const project = projects.find((p) => p.path === current.project || p.folders?.includes(current.project)) || projects[0];
  const sessions = catalog?.sessions.filter((s) => (project?.folders || [project?.path]).includes(s.workspace))
    .sort(sortSessions) || [];
  const missingSession = useCallback(() => {
    const selected = route();
    drafts.current.delete(selected.session);
    const next = {...selected, session:""};
    saveRoute(next, false); setCurrent(next);
    if (matchesTabletWorkspace()) setSidebarOpen(true);
    else setDrawer(phoneWorkspace);
    refreshAll();
  }, [refreshAll]);
  const mutateSession = async (kind, target, body) => {
    if (mutationBusy.current) return;
    mutationBusy.current = true; setActionBusy(true); setSessionActionError("");
    catalogGeneration.current++;
    try {
      const result = await request(sessionPath(target.id) + (kind === "archive" ? "/archive" : "/metadata"), {body});
      if (kind === "archive") {
        archivedSessions.current.add(target.id);
        drafts.current.delete(target.id);
        setCatalog(old => old && ({...old, sessions:old.sessions.filter(s => s.id !== target.id)}));
        if (route().session === target.id) missingSession();
      } else updateSession(result);
      setSessionAction(null);
    } catch (error) {
      if (accessDenied(error)) restricted(error);
      else if (kind === "pin") setError(error.message);
      else setSessionActionError(error.message);
    } finally {
      catalogGeneration.current++;
      mutationBusy.current = false; setActionBusy(false); refreshAll();
    }
  };
  const chooseSessionAction = (kind, target) => {
    if (mutationBusy.current) return;
    if (kind === "pin") void mutateSession(kind, target, {pinned:!target.pinned});
    else { setSessionActionError(""); setSessionAction({kind, session:target}); }
  };
  const start = async target => {
    if (!target || createBusy.current || !catalog.ready) return;
    createBusy.current = true; setCreating(true); setError("");
    const generation = pageGeneration.current;
    try {
      if (createRequest.current?.workspace !== target.path) createRequest.current = {
        id: crypto.randomUUID(), workspace: target.path, ...(catalog.shared_sessions ? {shared:true} : {}),
      };
      const session = await request("/sessions", { body: createRequest.current });
      createRequest.current = null;
      if (generation !== pageGeneration.current) return;
      updateSession(session);
      setExpanded(previous => new Map(previous).set(target.path, true));
      open(target.path, session.id, true); setDrawer(false);
    } catch (error) {
      if (generation !== pageGeneration.current) return;
      if (error.status && error.status < 500) createRequest.current = null;
      if (accessDenied(error)) restricted(error); else setError(error.message);
    } finally { createBusy.current = false; setCreating(false); }
  };
  const session = current.session;
  const selectTool = (tool, push = true, url = "") => {
    if (current.retainedDisplay?.tool === tool) history.back();
    else if (tool !== current.tool || !push) {
      const id = crypto.randomUUID();
      openBrowserRequest.current = {id, url};
      const next = {project:current.project, session, tool, displayID:id, ...(chatting || current.from ? {from:"chat"} : {})};
      pageGeneration.current++;
      saveRoute(next, push); setCurrent(next);
    }
    setDrawer(false);
  };
  const openChat = push => {
    const next = {tool:"chat", displayID:"", project:current.project, session};
    pageGeneration.current++;
    saveRoute(next, push); setCurrent(next);
  };
  const showChat = (op, values) => {
    if (!chatting) openChat(true);
    setDrawer(false);
    void desktopChat.show(op, values);
  };
  const leaveDisplay = () => {
    browserControls.current?.close();
    if (current.from === "chat") { openChat(false); return; }
    open(current.project, session);
    if (!openBrowserRequest.current?.url) {
      if (wideWorkspace) setSidebarOpen(true);
      else setDrawer(true);
    }
  };
  const display = current.retainedDisplay || current;
  const exitWorkspace = () => {
    if (display.displayID) leaveDisplay();
    return deviceCommand("home");
  };
  const codeNavigation = <CodeNavigation catalog={catalog} project={project} sessions={sessions} current={session}
    creating={creating || actionBusy} onAction={chooseSessionAction} onProject={path => open(path)} onNew={() => start(project)} formatTime={displayTime}
    onSession={id => {open(sessions.find(session => session.id === id)?.workspace || project.path, id, true); setDrawer(false);}} />;
  const archived = current.tool === "archived";
  const activeTool = workspaceTools.find(entry => entry.id === current.tool);
  const settingsPage = tool => {
    const next = {tool, displayID:"", project:current.project, session:""};
    pageGeneration.current++;
    saveRoute(next, true);
    // Pause the current page behind archives. A reload has no live viewer to keep.
    const keep = tool === "archived" && current.displayID && devices.settings;
    setCurrent(keep ? {...next, retainedDisplay:current} : next);
    setDrawer(false);
  };
  const openSettings = () => {
    // Older shells also expose the device bridge but ignore settings.
    if (!nativePhone || !devices.settings || !deviceCommand("settings")) {
      settingsPage("settings");
      return;
    }
    setDrawer(false);
    if (archived) {
      // A direct archive launch has no previous workspace history entry.
      if (history.state?.cageCLI) history.back();
      else open(current.project);
    }
  };
  const leaveSettings = () => {
    if (archived) openSettings();
    else {
      open(current.project);
      if (wideWorkspace) setSidebarOpen(true);
      else setDrawer(true);
    }
  };
  useEffect(() => {
    const openArchives = () => { if (!archived) settingsPage("archived"); };
    window.addEventListener("cage-open-archives", openArchives);
    return () => window.removeEventListener("cage-open-archives", openArchives);
  }, [current, devices.settings, archived]);
  useEffect(() => {
    if (!nativePhone) return;
    const tapped = ({detail}) => {
      delete window.__cagePendingSession;
      setNotificationNotice("");
      catalogGeneration.current++;
      pendingNotification.current = {id: detail, page: pageGeneration.current};
      refreshAll();
    };
    window.addEventListener("cage-open-session", tapped);
    if (window.__cagePendingSession) tapped({detail: window.__cagePendingSession});
    return () => window.removeEventListener("cage-open-session", tapped);
  }, [refreshAll]);
  const sidebarProps = {
    active: current.tool,
    ready: Boolean(catalog?.ready),
    name: catalog?.host || devices.devices.find(d => d.id === devices.current)?.name,
    onTool: selectTool,
    onTab: setSidebarTab,
    chats: canChat && <DesktopChats chat={desktopChat} ready={catalog.ready} onShow={showChat} onPicture={() => selectTool("desktop")} />,
    onSettings: openSettings,
    nativePhone,
    onExit: exitWorkspace,
  };
  const sidebarChildren = <>
    {notificationNotice && <Notice>{notificationNotice}</Notice>}
    {error && <Notice onRetry={refreshAll}>{error}</Notice>}
    {gate ? <Notice onRetry={refreshAll}>{gate}</Notice> : <ProjectTree catalog={catalog} projectPath={current.project}
      sessionID={current.tool === "code" ? session : ""} creating={creating || actionBusy} onNew={start} onAction={chooseSessionAction} formatTime={relativeTime}
      onSession={(path,id) => {open(path,id,true); setDrawer(false);}} expanded={expanded}
      toggle={(path,next) => setExpanded(previous => new Map(previous).set(path,next))} />}
  </>;
  const openPreview = image => {
    // Back closes the viewer. Keep the image reference out of stored history.
    saveRoute(current, true);
    setCurrent({...current, preview:image});
  };
  return <main className={["mobile-app", phoneWorkspace && "phone-workspace", nativePhone && "native-phone", wideWorkspace && "tablet-workspace"].filter(Boolean).join(" ")}>
    <header className="topbar workspace-topbar">
      {phoneWorkspace
        ? <button type="button" className="icon-button" aria-haspopup={wideWorkspace ? undefined : "dialog"} aria-expanded={wideWorkspace ? sidebarOpen : drawer}
          aria-label={wideWorkspace ? (sidebarOpen ? mobileText("收起侧栏") : mobileText("展开侧栏")) : mobileText("展开侧栏")}
          onClick={() => wideWorkspace ? setSidebarOpen(open => !open) : setDrawer(true)}>{wideWorkspace ? <img className="brand-mark" src={cageLogo} alt="Cage" /> : <Menu size={22} />}</button>
        : <a className="icon-button" href="/" aria-label={mobileText("返回工作台")}><img className="brand-mark" src={cageLogo} alt="Cage" /></a>}
      {phoneWorkspace ? (
        current.tool === "browser" || current.tool === "claude"
          ? <div className="workspace-address-slot" ref={setAddressSlot} />
          : current.tool === "code" && session || chatting && canChat
            ? <div className="topbar-chat-slot" ref={setHeaderSlot} />
            : <div className="topbar-title-slot"><span>{archived ? mobileText("已归档会话") : current.tool === "settings" ? mobileText("设置") : chatting ? mobileText("聊天") : activeTool?.name || "Claude Code"}</span></div>
      ) : (
        <div className="top-actions"><div className="connection-host"><Monitor size={16} /><span>{catalog?.host || mobileText("连接电脑")}</span></div></div>
      )}
    </header>
    <div className="workspace-body">
      {wideWorkspace && sidebarOpen && <WorkspaceSidebar {...sidebarProps}>{sidebarChildren}</WorkspaceSidebar>}
      <div className="workspace-pane">
        {!gate && catalog && display.displayID && <RemoteDisplay controls={browserControls} key={display.displayID} id={display.displayID} tool={display.tool} addressSlot={addressSlot}
          start={openBrowserRequest.current?.id === display.displayID} initialURL={openBrowserRequest.current?.url || ""} visible={visible} covered={archived}
          onBack={leaveDisplay} onReopen={() => selectTool(display.tool, false, openBrowserRequest.current?.url)} />}
        {gate ? <Notice onRetry={refreshAll}>{gate}</Notice> : !catalog
          ? <section className="page-scroll">{error ? <Notice onRetry={refreshAll}>{error}</Notice> : <Empty icon={LoaderCircle} title={mobileText("正在读取项目…")} />}</section>
          : current.tool === "settings" || archived
            ? <section className="page-scroll mobile-session-settings" aria-label={mobileText("会话设置")}>
              <button className="action" onClick={leaveSettings}><ArrowLeft size={17} />{archived ? mobileText("返回设置") : mobileText("返回会话")}</button>
              {archived ? <ArchivedSessions request={request} ready={catalog.ready}
                onRestored={id => {archivedSessions.current.delete(id); refreshAll();}} />
                : <><h1>{mobileText("设置")}</h1><button className="action secondary" onClick={() => settingsPage("archived")}><Archive size={18} />{mobileText("已归档会话")}</button></>}
            </section>
          : current.displayID ? null
          : chatting
            ? canChat ? <DesktopChat chat={desktopChat} drafts={drafts.current} ready={catalog.ready} visible={visible} headerSlot={phoneWorkspace ? headerSlot : null}
                preview={current.preview} onPreview={openPreview}
                features={catalog.features || []} sheet={current.sheet} onSheet={target => { saveRoute(current, true); setCurrent({...current, sheet:target}); }}
                onOpenWeb={url => selectTool("browser", true, url)} onPicture={() => selectTool("desktop")} />
              : <Empty icon={MessageCircle} title={mobileText("暂时不能查看聊天")}>{mobileText("请先更新电脑上的 Cage。")}</Empty>
          : session
            ? <Chat key={session} id={session} drafts={drafts.current} ready={catalog.ready} visible={visible} refresh={refresh}
              preview={current.preview} onPreview={openPreview}
              features={catalog.features || []} projectName={project?.name || ""}
              sheet={current.sheet} onSheet={target => {
                // Back closes the sheet, like the image viewer.
                saveRoute(current, true);
                setCurrent({...current, sheet:target});
              }}
              headerSlot={phoneWorkspace ? headerSlot : null}
              onOpenWeb={url => selectTool("browser", true, url)} onDenied={restricted} onMissing={missingSession} onSnapshot={updateSession} onBack={phoneWorkspace ? undefined : () => open(current.project)} />
          : phoneWorkspace
            ? <div className="workspace-placeholder"><Terminal size={28} /><p>{project ? mobileText("在侧栏选择或新建会话") : mobileText("请选择远程工具")}</p></div>
            : <section className="page-scroll">{error && <Notice onRetry={refreshAll}>{error}</Notice>}{codeNavigation}</section>}
      </div>
    </div>
    {phoneWorkspace && !wideWorkspace && <WorkspaceDrawer open={drawer} onClose={() => setDrawer(false)} {...sidebarProps}>{sidebarChildren}</WorkspaceDrawer>}
    {sessionAction && <SessionActionDialog key={sessionAction.kind + sessionAction.session.id} action={sessionAction} busy={actionBusy}
      error={sessionActionError} onCancel={() => setSessionAction(null)} onSubmit={body => mutateSession(sessionAction.kind, sessionAction.session, body)}/>}
  </main>;
}

const closeSheet = () => history.back();
const takeoverNoticed = "cage-mobile-takeover-noticed";
const steerPreference = "cage-mobile-send-while-running";

function Elapsed({ since }) {
  const [now, setNow] = useState(Date.now);
  useEffect(() => { const timer = setInterval(() => setNow(Date.now()), 1000); return () => clearInterval(timer); }, []);
  const seconds = Math.max(0, Math.floor((now - since) / 1000));
  const pad = value => String(value).padStart(2, "0");
  return <time>{seconds >= 3600 ? Math.floor(seconds / 3600) + ":" + pad(Math.floor(seconds / 60) % 60) : Math.floor(seconds / 60)}:{pad(seconds % 60)}</time>;
}

function Chat({ id, drafts, ready, visible, refresh, features, projectName, sheet, onSheet, preview, onPreview, headerSlot, onOpenWeb, onDenied, onMissing, onSnapshot, onBack }) {
  const tr = useTranslation();
  const [session, setSession] = useState(null);
  const [readError, setReadError] = useState("");
  const [connectionError, setConnectionError] = useState("");
  const [actionError, setActionError] = useState("");
  const [readProgress, setReadProgress] = useState("");
  const [connectionProgress, setConnectionProgress] = useState("");
  const [sendProgress, setSendProgress] = useState("");
  const [confirming, setConfirming] = useState(false);
  const [draft, setDraft] = useState(() => drafts.get(id)?.text || "");
  const [queue, setQueue] = useState(() => drafts.get(id)?.queue || []);
  const [queuePaused, setQueuePaused] = useState(() => Boolean(drafts.get(id)?.paused && drafts.get(id)?.queue?.length));
  const [waitingSync, setWaitingSync] = useState(false);
  const [pendingMessage, setPendingMessage] = useState(() => drafts.get(id)?.pending || null);
  const [receipts, setReceipts] = useState(() => drafts.get(id)?.receipts || []);
  const receiptsRef = useRef(receipts);
  const [busy, setBusy] = useState(false);
  const [uncertain, setUncertain] = useState(() => !!drafts.get(id)?.pending);
  const [reload, setReload] = useState(0);
  const [approvalFeedback, setApprovalFeedback] = useState(null);
  const checkApproval = useRef(null);
  const readFailures = useRef(0);
  const live = useRef(true);
  const latest = useRef(null);
  const draftRef = useRef(draft);
  const queueRef = useRef(queue);
  const queuePausedRef = useRef(queuePaused);
  const waitingTurnIdRef = useRef(drafts.get(id)?.queue?.length && !drafts.get(id)?.paused ? drafts.get(id)?.waitingTurnId || null : null);
  const conflictIdRef = useRef(null);
  const submission = useRef(drafts.get(id)?.pending || null);
  const actionBusy = useRef(false);
  const transcriptContext = useMemo(() => ({sessionID:id, openWeb:onOpenWeb}), [id, onOpenWeb]);
  const composerInput = useRef(null);
  const [switched, setSwitched] = useState(null);
  const [composing, setComposing] = useState(false);
  const [decided, setDecided] = useState("");
  const [takeover, setTakeover] = useState(false);
  // The user's own terminal on the computer runs this session.
  const [occupied, setOccupied] = useState(false);
  const [steerChoice, setSteerChoice] = useState(() => preference(steerPreference) !== "queue");
  const liveView = features.includes("live"), canSteer = features.includes("steer");
  const canAttach = features.includes("attachments"), canChoose = features.includes("options"), canHurry = features.includes("now");
  const attachments = useAttachments({ files: features.includes("files"), upload: useCallback((prepared, options) => uploadToSession(id, prepared, options), [id]) });
  const submitLatest = useRef(null);
  // Claude Desktop does not have this session after all: Cage continues it.
  const [desktopLost, setDesktopLost] = useState(false);
  const [refused, setRefused] = useState(false);
  const desktopMisses = useRef(0), hurried = useRef("");
  const openSheet = useRef(onSheet);
  openSheet.current = onSheet;
  const openDetail = useMemo(() => liveView ? target => openSheet.current({kind:"detail", ...target}) : null, [liveView]);
  const last = session?.turns?.at(-1);
  const running = active(last?.status);
  const throughDesktop = features.includes("desktop-send") && takeover !== "accepted" && !desktopLost && inDesktop(session);
  const throughDesktopRef = useRef(throughDesktop);
  throughDesktopRef.current = throughDesktop;
  const reachable = throughDesktop || session?.can_send !== false;
  const desktopRuns = Boolean(session?.claude_desktop), connected = Boolean(session) && session.can_send !== false;
  useEffect(() => { if (desktopRuns) setDesktopLost(false); }, [desktopRuns]);
  // Taken over: from here on Desktop would have to be asked about again.
  useEffect(() => { if (!desktopRuns && connected) setTakeover(old => old === "accepted" ? false : old); }, [desktopRuns, connected]);
  const persistDraftState = useCallback((nextText, nextPending, nextQueue, nextPaused, nextWaitingTurnId) => {
    const queueList = nextQueue || [];
    const paused = Boolean(nextPaused && queueList.length > 0);
    const waitingTurnId = queueList.length > 0 && !paused ? nextWaitingTurnId || null : null;
    const received = receiptsRef.current;
    setReceipts(received);
    if (nextText || nextPending || queueList.length > 0 || received.length) {
      drafts.set(id, { text: nextText, pending: nextPending || null, queue: queueList, paused, waitingTurnId, receipts: received });
    } else {
      drafts.delete(id);
    }
  }, [id, drafts]);
  useEffect(() => {
    live.current = true;
    return () => { live.current = false; };
  }, []);
  const accept = useCallback((snapshot, expectedGeneration) => {
    if (!live.current || snapshot?.id !== id) return;
    const current = latest.current;
    const held = snapshot.held;
    if (current?.live && !snapshot.live) snapshot = { ...withAcknowledged(current, snapshot), acknowledged_request_id: snapshot.acknowledged_request_id };
    if (current && snapshot.generation !== current.generation && expectedGeneration !== current.generation) return;
    const stale = Boolean(current && snapshot.generation === current.generation && snapshot.revision < current.revision);
    const acked = Boolean(submission.current && (snapshot.acknowledged_request_id === submission.current.request_id || snapshot.turns?.some((turn) => turn.id === submission.current.request_id)));
    const previousReceipts = receiptsRef.current;
    if (previousReceipts.length) {
      receiptsRef.current = reconcileDesktopReceipts(previousReceipts, (stale ? current : snapshot).turns?.at(-1), acked && submission.current.request_id, held);
    }
    if (acked) {
      submission.current = null;
      conflictIdRef.current = null;
      setPendingMessage(null);
      setUncertain(false); setActionError(""); setSendProgress("");
    }
    let nextPaused = queuePausedRef.current;
    let nextWaitingTurnId = waitingTurnIdRef.current;
    let queueStateChanged = false;
    if (!stale) {
      const reconciled = reconcileQueueWithSnapshot({
        prevTurn: current?.turns?.at(-1) || null,
        snapshot,
        queueLength: queueRef.current.length,
        paused: queuePausedRef.current,
        waitingTurnId: waitingTurnIdRef.current,
        pendingRequestId: submission.current?.request_id || null,
        // A turn that ended for a message sent at once did not fail.
        hurried: hurried.current,
      });
      if (reconciled.paused !== queuePausedRef.current) {
        nextPaused = reconciled.paused;
        queuePausedRef.current = reconciled.paused;
        setQueuePaused(reconciled.paused);
        queueStateChanged = true;
      }
      if (reconciled.waitingTurnId !== waitingTurnIdRef.current) {
        nextWaitingTurnId = reconciled.waitingTurnId;
        waitingTurnIdRef.current = reconciled.waitingTurnId;
        queueStateChanged = true;
      }
    }
    if (acked || queueStateChanged || previousReceipts !== receiptsRef.current) {
      persistDraftState(draftRef.current, submission.current, queueRef.current, nextPaused, nextWaitingTurnId);
    }
    if (stale) return;
    latest.current = snapshot; setSession(snapshot); onSnapshot(snapshot);
    const pending = snapshot.turns?.at(-1)?.approval?.id;
    if (checkApproval.current && pending !== checkApproval.current.id) checkApproval.current = null;
    setApprovalFeedback((old) => old?.id === pending ? old : null);
  }, [id, persistDraftState, onSnapshot]);
  const fetchSession = useCallback(async (signal, incremental) => {
    const checking = checkApproval.current;
    const generation = latest.current?.generation;
    const known = incremental && !checking && latest.current?.live;
    // After a failure, learn at once that the computer answers again. A quiet
    // conversation would otherwise look disconnected for the whole wait.
    const after = liveView ? (known && readFailures.current ? "?live=now" : "?live=1") + (known ? "&after=" + known.seq + "&epoch=" + known.epoch : "")
      : incremental && !checking && latest.current ? "?after=" + encodeURIComponent(latest.current.revision)
      + (generation ? "&epoch=" + encodeURIComponent(generation) : "") : "";
    try {
      let snapshot = await request(sessionPath(id) + after, { signal });
      if (signal.aborted || !live.current) return;
      if (liveView && snapshot) {
        snapshot = mergeLive(latest.current, snapshot);
        if (!snapshot) { latest.current = { ...latest.current, live: null }; return 0; }
      }
      if (snapshot) accept(snapshot, generation);
      if (snapshot && checking && checkApproval.current === checking && latest.current?.turns?.at(-1)?.approval?.id === checking.id) {
        checkApproval.current = null;
        setApprovalFeedback({ id: checking.id, message: mobileText("主机仍在等待这次审批。请核对参数后再次选择。") });
      }
      setWaitingSync(false);
      setReadError("");
      readFailures.current = 0; setReadProgress("");
      // The live view waits on the host, so ask again at once.
      if (liveView) return 0;
      return active(latest.current?.turns?.at(-1)?.status) ? 1000 : 4000;
    } catch (error) {
      if (signal.aborted || !live.current) return;
      if (accessDenied(error)) onDenied(error); else if (error.status === 404 || error.status === 410) onMissing();
      else if (retryableSessionError(error) && ++readFailures.current <= sessionRetryLimit) {
        setReadError(""); setReadProgress(mobileText("{0} 正在自动重连（{1}/{2}）…", sessionFailureMessage(error), readFailures.current, sessionRetryLimit));
        return sessionRetryDelay(readFailures.current);
      } else {
        setReadProgress("");
        setReadError(sessionFailureMessage(error) + (retryableSessionError(error) ? mobileText(" 已自动重连5次，仍未恢复。可以稍后再次连接。") : ""));
      }
      return null;
    }
  }, [id, accept, onDenied, onMissing, liveView]);
  useEffect(() => {
    if (!visible || (uncertain && !session?.paused)) return;
    readFailures.current = 0;
    const controller = new AbortController();
    let timer, incremental = false;
    const poll = async () => {
      const delay = await fetchSession(controller.signal, incremental);
      incremental = true;
      if (!controller.signal.aborted && delay != null) timer = setTimeout(poll, delay);
    };
    void poll();
    return () => { clearTimeout(timer); controller.abort(); };
  }, [fetchSession, visible, refresh, reload, uncertain, session?.paused]);
  useEffect(() => {
    if (!uncertain || !visible || !ready || session?.paused) return;
    const controller = new AbortController();
    setConfirming(true); setActionError(""); setReadError(""); setReadProgress("");
    const recovering = recoverPendingMessage({
      signal:controller.signal, pending:() => submission.current,
      progress:attempt => setSendProgress(mobileText("正在重连并确认消息是否送达（{0}/{1}）…", attempt, sessionRetryLimit)),
      read:async () => {
        const generation = latest.current?.generation;
        const snapshot = await request(sessionPath(id), {signal:controller.signal});
        if (!controller.signal.aborted) { accept(snapshot, generation); setReadError(""); setReadProgress(""); readFailures.current = 0; }
        return latest.current;
      },
      send:async message => {
        const generation = latest.current?.generation;
        const snapshot = await request(sessionPath(id) + "/messages", {body:message, signal:controller.signal});
        if (!controller.signal.aborted) accept(snapshot, generation);
      },
    });
    void recovering.then(confirmed => {
      if (!controller.signal.aborted && !confirmed) setActionError(mobileText("消息是否送达仍未确认。已自动重连5次，原消息已保留。再次连接后会继续确认，避免重复执行。"));
    }).catch(error => {
      if (controller.signal.aborted) return;
      if (accessDenied(error)) onDenied(error); else if ([404,410].includes(error.status)) onMissing();
      else if (refusedByDesktop(error, submission.current)) settleFailure.current(error, submission.current);
      else setActionError(sessionFailureMessage(error));
    }).finally(() => { if (!controller.signal.aborted) { setConfirming(false); setSendProgress(""); } });
    return () => { controller.abort(); setConfirming(false); setSendProgress(""); };
  }, [id, uncertain, visible, ready, session?.paused, accept, onDenied, onMissing, refresh, reload]);
  // Reading never starts or takes over a session. Writing in one of ours
  // prepares it; a Desktop session moves only once there is a message to send.
  const wanted = !liveView || queue.length > 0 || Boolean(pendingMessage) || (composing && !session?.claude_desktop) || takeover === "accepted";
  const moving = takeover === "accepted" && features.includes("takeover");
  const needsConnection = wanted && !throughDesktop && ready && visible && session?.terminal_available && !session.paused && session.can_send === false;
  useEffect(() => {
    if (!needsConnection) { setConnectionError(""); setConnectionProgress(""); setOccupied(false); return; }
    setConnectionError("");
    const controller = new AbortController();
    let timer;
    let started = Date.now();
    let failures = 0;
    const connect = async () => {
      let delay = 1000;
      try {
        const generation = latest.current?.generation;
        const snapshot = await request(sessionPath(id) + "/open", { body: {automatic:true, ...(moving && {takeover:true})}, signal:controller.signal });
        if (controller.signal.aborted) return;
        setOccupied(Boolean(snapshot?.computer_terminal));
        if (snapshot) accept(snapshot, generation);
        failures = 0; setConnectionProgress(snapshot?.connection_waiting ? snapshot.connection_notice || "" : "");
        if (snapshot?.paused || snapshot?.can_send) return;
        if (snapshot?.connection_waiting) started = Date.now();
        if (!snapshot?.connection_waiting && Date.now() - started > 60000) {
          setConnectionError(mobileText("会话连接暂未就绪，请重试。"));
          return;
        }
      } catch (error) {
        if (controller.signal.aborted) return;
        if (accessDenied(error)) { onDenied(error); return; }
        if (retryableSessionError(error) && ++failures <= sessionRetryLimit) {
          setConnectionProgress(mobileText("正在恢复会话连接（{0}/{1}）…", failures, sessionRetryLimit));
          delay = sessionRetryDelay(failures);
        } else if (error.status !== 409 || Date.now() - started > 60000) {
          setConnectionProgress("");
          setConnectionError(sessionFailureMessage(error) + (retryableSessionError(error) ? mobileText(" 已自动重连5次，可以稍后再次连接。") : "")); return;
        }
      }
      timer = setTimeout(connect, delay);
    };
    void connect();
    return () => { controller.abort(); clearTimeout(timer); };
  }, [id, needsConnection, moving, accept, onDenied, refresh, reload]);
  const { box: transcript, follow, behind, onScroll, jump } = useTranscriptScroll([session, queue.length, pendingMessage?.request_id]);
  useEffect(() => {
    const input = composerInput.current;
    if (!input) return;
    input.style.height = "24px";
    input.style.height = Math.min(input.scrollHeight, 144) + "px";
  }, [draft]);
  // What becomes of a message that was not accepted.
  const settleFailure = useRef(null);
  settleFailure.current = (error, item) => {
    if (refusedByDesktop(error, item) && error.status === 409) {
      desktopMisses.current++;
      if (!latest.current?.claude_desktop) setDesktopLost(true);
    }
    const next = reconcileDispatchError({
      error,
      item,
      draft: draftRef.current,
      queue: queueRef.current,
      previousConflictId: conflictIdRef.current,
      desktopLost: Boolean(latest.current?.claude_desktop) && desktopMisses.current > 1,
    });
    conflictIdRef.current = next.conflictId;
    setRefused(Boolean(next.refused));
    if (!next.keepPending) {
      if (receiptsRef.current.length) receiptsRef.current = removeQueuedMessage(receiptsRef.current, item.request_id);
      submission.current = null;
      setPendingMessage(null);
    }
    if (next.draft !== draftRef.current) {
      draftRef.current = next.draft;
      setDraft(next.draft);
    }
    if (next.queue !== queueRef.current) {
      queueRef.current = next.queue;
      setQueue(next.queue);
    }
    const nextPaused = next.paused || queuePausedRef.current;
    if (next.paused && !queuePausedRef.current) {
      queuePausedRef.current = true;
      setQueuePaused(true);
    }
    if (nextPaused || queueRef.current.length === 0) {
      waitingTurnIdRef.current = null;
    } else if (next.keepPending) {
      waitingTurnIdRef.current = item.request_id;
    } else {
      waitingTurnIdRef.current = activeTurnIdForQueue(latest.current, submission.current);
    }
    setWaitingSync(next.waitingSync);
    persistDraftState(draftRef.current, submission.current, queueRef.current, nextPaused, waitingTurnIdRef.current);
    setUncertain(next.uncertain);
    setActionError(next.actionError);
    if (!next.uncertain) setSendProgress("");
    if (next.reload) setReload((n) => n + 1);
  };
  const dispatchMessage = useCallback(async (message) => {
    if (actionBusy.current) return;
    actionBusy.current = true; setBusy(true); setActionError(""); setRefused(false);
    setSendProgress(mobileText("正在发送消息…"));
    // Where it goes is decided now; it may have waited here for a while.
    const { desktop: _, ...rest } = message;
    const item = throughDesktopRef.current ? { ...rest, desktop: true } : rest;
    try {
      follow.current = true;
      const generation = latest.current?.generation;
      if (item.now) hurried.current = latest.current?.turns?.at(-1)?.id || "";
      const turn = latest.current?.turns?.at(-1);
      if (item.desktop && active(turn?.status)) {
        receiptsRef.current = [...receiptsRef.current, desktopReceipt(item, turn, receiptsRef.current)];
      }
      submission.current = item;
      setPendingMessage(item);
      if (queueRef.current.length > 0 && !queuePausedRef.current) {
        waitingTurnIdRef.current = item.request_id;
      }
      persistDraftState(draftRef.current, item, queueRef.current, queuePausedRef.current, waitingTurnIdRef.current);
      const snapshot = await request(sessionPath(id) + "/messages", { body: item });
      desktopMisses.current = 0;
      if (live.current) { conflictIdRef.current = null; accept(snapshot, generation); setReload(n => n + 1); }
    } catch (error) {
      if (!live.current) return;
      if (accessDenied(error)) onDenied(error);
      else if (submission.current) settleFailure.current(error, item);
    } finally { actionBusy.current = false; if (live.current) setBusy(false); }
  }, [id, accept, onDenied, persistDraftState]);
  // The same as "send now" in the terminal and in Claude Desktop: Claude
  // does not finish the step under way first.
  const hurryQueued = useCallback(item => {
    if (actionBusy.current) return;
    removeQueuedRef.current(item.request_id);
    void dispatchMessage({ ...item, note: true, now: true });
  }, [dispatchMessage]);
  const hurryWaiting = useCallback(async item => {
    if (actionBusy.current) return;
    actionBusy.current = true; setBusy(true); setActionError("");
    hurried.current = latest.current?.turns?.at(-1)?.id || "";
    try {
      await request(sessionPath(id) + "/messages", { body: { request_id: crypto.randomUUID(), text: item.text, waiting: item.id, now: true, ...(throughDesktopRef.current ? { desktop: true } : {}) } });
    } catch (error) {
      if (!live.current) return;
      if (accessDenied(error)) onDenied(error); else setActionError(sessionFailureMessage(error));
    } finally { actionBusy.current = false; if (live.current) { setBusy(false); setReload(n => n + 1); } }
  }, [id, onDenied]);
  const removeQueued = useCallback((requestId) => {
    const nextQueue = removeQueuedMessage(queueRef.current, requestId);
    queueRef.current = nextQueue;
    setQueue(nextQueue);
    let nextPaused = queuePausedRef.current;
    if (nextQueue.length === 0) {
      nextPaused = false;
      queuePausedRef.current = false;
      waitingTurnIdRef.current = null;
      conflictIdRef.current = null;
      setQueuePaused(false);
      setWaitingSync(false);
    }
    persistDraftState(draftRef.current, submission.current, nextQueue, nextPaused, waitingTurnIdRef.current);
  }, [persistDraftState]);
  const removeQueuedRef = useRef(removeQueued);
  removeQueuedRef.current = removeQueued;
  const retry = useCallback((waitForSync = false) => {
    readFailures.current = 0;
    setReadError("");
    setConnectionError("");
    if (waitForSync) setWaitingSync(true);
    setReload((n) => n + 1);
  }, []);
  const resumeQueue = useCallback(() => {
    conflictIdRef.current = null;
    queuePausedRef.current = false;
    waitingTurnIdRef.current = queueRef.current.length > 0 ? activeTurnIdForQueue(latest.current, submission.current) : null;
    setQueuePaused(false);
    setWaitingSync(false);
    setActionError(""); setRefused(false);
    persistDraftState(draftRef.current, submission.current, queueRef.current, false, waitingTurnIdRef.current);
    if (shouldRetryOnQueueAction({ readError, connectionError, uncertain, confirming })) {
      retry(!uncertain);
    }
  }, [persistDraftState, readError, connectionError, uncertain, confirming, retry]);
  useEffect(() => {
    if (!canDrainQueue({
      visible,
      ready,
      session,
      desktop: throughDesktop,
      note: queue[0]?.note,
      running,
      busy: busy || actionBusy.current,
      confirming,
      uncertain,
      readProgress,
      readError,
      waitingSync,
      queueLength: queue.length,
      queuePaused,
    })) return;
    const { head, rest } = dequeueMessage(queueRef.current);
    if (!head) return;
    queueRef.current = rest;
    setQueue(rest);
    waitingTurnIdRef.current = rest.length > 0 ? head.request_id : null;
    persistDraftState(draftRef.current, submission.current, rest, queuePausedRef.current, waitingTurnIdRef.current);
    void dispatchMessage(head);
  }, [visible, ready, session, throughDesktop, running, busy, confirming, uncertain, readProgress, readError, waitingSync, queue, queuePaused, dispatchMessage, persistDraftState]);
  const send = async (event, now = false) => {
    event?.preventDefault();
    const text = draft.trim(), chosen = attachments.items;
    if ((!text && !chosen.length) || attachments.uploading !== null || !ready || !session || session.single_turn || session.paused || (!reachable && !liveView)) return;
    if (liveView && session.claude_desktop && !throughDesktop && takeover !== "accepted" && !preference(takeoverNoticed)) { setTakeover("ask"); return; }
    if (!chosen.length) return submit(text, now);
    setActionError("");
    let stored;
    try { stored = await attachments.send(); }
    catch (error) {
      if (!live.current) return;
      if (accessDenied(error)) onDenied(error); else setActionError(mobileText("附件未发送：{0}", error.message));
      return;
    }
    if (!stored || !live.current) return;
    attachments.clear();
    // The session went on during the upload: send with what is known now.
    const words = stored.every(item => item.kind === "image") ? mobileText("请看这张图片。") : mobileText("请看这些附件。");
    submitLatest.current(withAttachments(draftRef.current.trim() || words, stored), now);
  };
  const submit = async (text, now) => {
    const supplement = (now || steer) && running && reachable;
    const steering = supplement && !(actionBusy.current || busy || confirming || uncertain || readError);
    const item = { request_id: crypto.randomUUID(), text, ...(steering || (throughDesktop && supplement) ? { note: true, ...(now ? { now: true } : {}) } : {}) };
    draftRef.current = "";
    setDraft("");
    follow.current = true;
    if (steering || reachable && canSendImmediately({
      running,
      busy: actionBusy.current || busy,
      confirming,
      uncertain,
      readProgress,
      readError,
      waitingSync,
      queueLength: queueRef.current.length,
      queuePaused: queuePausedRef.current,
    })) {
      await dispatchMessage(item);
      return;
    }
    const nextQueue = enqueueMessage(queueRef.current, item, throughDesktop);
    queueRef.current = nextQueue;
    setQueue(nextQueue);
    if (!waitingTurnIdRef.current && !queuePausedRef.current) {
      waitingTurnIdRef.current = activeTurnIdForQueue(latest.current, submission.current);
    }
    persistDraftState("", submission.current, nextQueue, queuePausedRef.current, waitingTurnIdRef.current);
    if (shouldRetryOnQueueAction({
      readError,
      connectionError,
      uncertain,
      confirming,
      queuePaused: queuePausedRef.current,
    })) {
      retry(!uncertain);
    }
  };
  submitLatest.current = submit;
  const stop = async () => {
    if (actionBusy.current || latest.current?.paused || last?.status !== "running") return;
    if (queueRef.current.length > 0 && !queuePausedRef.current) {
      queuePausedRef.current = true;
      waitingTurnIdRef.current = null;
      setQueuePaused(true);
      persistDraftState(draftRef.current, submission.current, queueRef.current, true, null);
    }
    actionBusy.current = true; setBusy(true); setActionError("");
    const generation = latest.current?.generation;
    try { accept(await request(sessionPath(id) + "/stop", { body: { request_id: last.id } }), generation); }
    catch (error) {
      if (!live.current) return;
      if (accessDenied(error)) onDenied(error);
      else { setActionError(error.message); setReload((n) => n + 1); }
    } finally { actionBusy.current = false; if (live.current) setBusy(false); }
  };
  const decide = async (turnId, approvalId, allow) => {
    const turn = latest.current?.turns?.at(-1);
    if (actionBusy.current || latest.current?.paused || checkApproval.current?.id === approvalId || turn?.id !== turnId || turn?.status !== "running" || turn.approval?.id !== approvalId) return;
    actionBusy.current = true; setBusy(true); setApprovalFeedback(null);
    try {
      const generation = latest.current?.generation;
      accept(await request(sessionPath(id) + "/approval", { body: { request_id: turnId, approval_id: approvalId, allow } }), generation);
      setDecided(approvalId);
    } catch (error) {
      if (!live.current) return;
      if (accessDenied(error)) onDenied(error);
      else if (latest.current?.turns?.at(-1)?.approval?.id === approvalId) {
        const checking = { id: approvalId, checking: true, message: error.status === 409 ? mobileText("这次请求的状态已变化，正在重新读取。") : mobileText("审批结果尚未确认，正在重新读取主机状态。") };
        checkApproval.current = checking; setApprovalFeedback(checking); retry();
      }
    } finally { actionBusy.current = false; if (live.current) setBusy(false); }
  };
  const showPending = Boolean(pendingMessage && !session?.turns?.some((turn) => turn.id === pendingMessage.request_id)
    && !receipts.some(receipt => receipt.request_id === pendingMessage.request_id && desktopEchoed(receipt, last)));
  const willQueue = !canSendImmediately({
    running,
    busy,
    confirming,
    uncertain,
    readProgress,
    readError,
    waitingSync,
    queueLength: queue.length,
    queuePaused,
  });
  const steer = canSteer && steerChoice;
  const chatTitle = session?.title || mobileText("Claude Code 会话");
  const approval = last?.status === "running" && last.approval?.id && last.approval.id !== decided ? last.approval : null;
  const step = running && !approval ? currentStep(turnItems(last)) : null;
  const statusText = !session ? "" : session.paused ? tr("已暂停") : approval ? mobileText("等你批准")
    : session.external_waiting && session.claude_desktop ? mobileText("在 Desktop 中等你确认")
    : running ? (step ? [stepLabel(step, true), stepTarget(step)].filter(Boolean).join(" ") : labels[last.status])
    : session.claude_desktop ? (session.external_busy ? mobileText("Desktop 正在运行") : mobileText("在 Desktop 中打开")) : last ? labels[last.status] : mobileText("就绪");
  const tone = session?.paused || approval || session?.external_waiting ? "warn" : running || session?.external_busy ? "live" : ["failed", "interrupted", "stopped"].includes(last?.status) ? "bad" : "";
  const headerContent = <>
    <div className="chat-header chat-header--inline">
      {onBack && <button type="button" className="icon-button" aria-label={mobileText("返回会话列表")} onClick={onBack}><ArrowLeft size={18} /></button>}
      <div className="chat-heading">
        <h1 title={session?.workspace ? `${chatTitle} — ${session.workspace}` : chatTitle}>{chatTitle}</h1>
        {session && <p className={"chat-status " + tone} role="status"><i />{running && !approval && last.started_at ? <Elapsed since={last.started_at} /> : null}<span>{statusText}</span>{!running && projectName && <span className="chat-project">{projectName}</span>}</p>}
      </div>
    </div>
    {session && <button type="button" className="icon-button" aria-label={mobileText("会话选项")} title={mobileText("会话选项")} onClick={() => onSheet({kind:"session"})}><MoreHorizontal size={21} /></button>}
  </>;
  const placeholder = session?.paused ? tr("Claude 已暂停") : running ? (steer ? mobileText("补充说明，Claude 会边做边看") : mobileText("输入后排队，本轮结束发送"))
    : session?.claude_desktop && !throughDesktop ? mobileText("发消息，转到手机继续") : willQueue ? mobileText("可继续输入，将按顺序排队发送") : mobileText("给 Claude Code 发消息");
  // The conversation reports a new model or mode only with its next turn.
  const chosen = switched && switched.turn === last?.id
    ? { ...session, options: switched.options, current: { ...session?.current, ...Object.fromEntries(Object.entries(switched.options).filter(([, value]) => value)) } }
    : session;
  const hasMessage = Boolean(draft.trim() || attachments.items.length);
  const chooseSteer = value => { setSteerChoice(value); setPreference(steerPreference, value ? "steer" : "queue"); };
  return <>
    {headerSlot ? createPortal(headerContent, headerSlot) : <section className="chat-header chat-header--bar">{headerContent}</section>}
    {!uncertain && (readError || connectionError) && <Notice onRetry={() => retry(true)} label={mobileText("再次连接")}>{readError || connectionError}</Notice>}
    {(sendProgress || !occupied && connectionProgress || readProgress) && <p className="progress-line" role="status"><LoaderCircle size={14} className="spin" />{sendProgress || !occupied && tr(connectionProgress) || readProgress}</p>}
    {occupied && connectionProgress && <Notice onRetry={() => setTakeover("ask")} icon={Smartphone} label={mobileText("转到手机继续")}>{mobileBackendText(connectionProgress)}</Notice>}
    {session?.connection_notice && session.connection_notice !== connectionProgress && <Notice>{mobileBackendText(session.connection_notice)}</Notice>}
    {session?.external_waiting && desktopRuns && takeover !== "accepted" && <Notice onRetry={() => setTakeover("ask")} icon={Smartphone} label={mobileText("转到手机继续")}>
      {mobileText("Claude Desktop 正在等你确认一项操作。可以在电脑上处理，也可以转到手机上确认。")}</Notice>}
    <section className="transcript" ref={transcript} aria-label={mobileText("会话消息")} onScroll={onScroll}>
      {session?.history_truncated && <p className="note history-note">{mobileText("手机显示的历史已截断，完整内容保存在电脑 Claude Code 中。")}</p>}
      {!session && !readError && <Empty icon={LoaderCircle} title={mobileText("正在读取会话…")} />}
      {session && !session.turns?.length && !showPending && !queue.length && <Empty icon={Terminal} title={mobileText("发送第一条消息")}>{mobileText("Claude Code 会在所选项目中处理你的请求。")}</Empty>}
      <TranscriptContext.Provider value={transcriptContext}><DetailContext.Provider value={openDetail}>
      {session?.turns?.map((turn) => <Turn key={turn.id} turn={turn.approval?.id === decided && turn.approval ? {...turn, approval:null} : turn} sessionID={id} desktop={desktopRuns} latest={turn.id === last.id} onDenied={onDenied} preview={preview} onPreview={onPreview} onHurry={canHurry && reachable && !busy && turn.id === last.id ? hurryWaiting : undefined} />)}
      {receipts.map(receipt => receipt.delivered && <article key={receipt.request_id} className="message user steered" aria-label={mobileText("运行中补充的消息")}>
        <small>{mobileText("消息已送达")}</small><OutgoingMessage text={receipt.text} />
      </article>)}
      {showPending && <article className="message user queued" aria-label={mobileText("正在发送的消息")}>
        <div className="queued-meta">
          <span>{uncertain ? (confirming ? mobileText("确认送达中…") : mobileText("送达未确认")) : mobileText("发送中…")}</span>
        </div>
        <OutgoingMessage text={pendingMessage.text} />
      </article>}
      {queue.map((item, index) => <article key={item.request_id} className="message user queued" aria-label={mobileText("排队待发消息")}>
        <div className="queued-meta">
          <span>{queuePaused ? mobileText("已暂停排队 · 第 {0} 条", index + 1) : mobileText("排队中 · 第 {0} 条", index + 1)}</span>
          <div className="queued-actions">
            {queuePaused && index === 0 && <button type="button" className="queued-resume" onClick={resumeQueue}>{mobileText("继续发送")}</button>}
            {canHurry && running && reachable && !approval && !uncertain && <button type="button" className="queued-resume" title={mobileText("不等当前步骤，让 Claude 马上处理")} disabled={busy} onClick={() => hurryQueued(item)}><Zap size={12} />{mobileText("立即发送")}</button>}
            <button type="button" className="queued-cancel" aria-label={mobileText("取消排队消息")} title={mobileText("取消发送")} onClick={() => removeQueued(item.request_id)}><X size={14} /></button>
          </div>
        </div>
        <OutgoingMessage text={item.text} />
      </article>)}</DetailContext.Provider></TranscriptContext.Provider>
    </section>
    <form className="compose" onSubmit={send}>
      {behind && <button type="button" className="jump-latest" onClick={jump}><ArrowDown size={16} />{mobileText("回到最新")}</button>}
      {actionError && <Notice onRetry={uncertain ? () => retry(false) : refused ? () => setTakeover("ask") : undefined} icon={refused && !uncertain ? Smartphone : undefined}
        label={refused && !uncertain ? mobileText("转到手机继续") : mobileText("再次连接")}>{tr(actionError)}</Notice>}
      {session?.single_turn && <p className="note">{mobileText("当前凭据或路由只能验证本轮。请返回会话列表，新建会话后继续。")}</p>}
      {!ready && <p className="note">{mobileText("请在电脑上启动 Cage 环境。")}</p>}
      {session?.paused && <PausedSession id={id} request={request} disabled={!ready || busy}
        onContinued={snapshot => accept(snapshot, session.generation)} />}
      {approval && <Approval key={approval.id} approval={approval} busy={busy || session.paused} feedback={approvalFeedback?.id === approval.id ? approvalFeedback : null}
        onDecide={(allow) => decide(last.id, approval.id, allow)} />}
      {running && !session.paused && !approval && canSteer && (draft.trim() || attachments.items.length > 0) && <div className="send-choice" role="group" aria-label={mobileText("运行中发送方式")}>
        <button type="button" aria-pressed={steer} onClick={() => chooseSteer(true)}><CornerDownRight size={15} />{mobileText("现在补充")}</button>
        <button type="button" aria-pressed={!steer} onClick={() => chooseSteer(false)}><ListEnd size={15} />{mobileText("排队发送")}</button>
        {canHurry && reachable && <button type="button" className="send-now" title={mobileText("不等当前步骤，让 Claude 马上处理")} disabled={busy || uncertain || attachments.uploading !== null} onClick={() => send(null, true)}><Zap size={15} />{mobileText("立即发送")}</button>}
      </div>}
      <PlanUsage session={id} enabled={ready && visible && features.includes("usage")} />
      <AttachmentTray attachments={attachments} />
      <div className={canAttach ? "composer-field with-attach" : "composer-field"} onClick={event => {
        if (event.target === event.currentTarget) composerInput.current?.focus();
      }}>
        {canAttach && <AttachmentButton attachments={attachments} disabled={!ready || !session || session.paused} open={sheet?.kind === "attach"} onOpen={() => onSheet({kind:"attach"})} onClose={closeSheet} />}
        <textarea ref={composerInput} aria-label={mobileText("消息")} rows="1" placeholder={placeholder} value={draft} disabled={!canEditDraft({ ready, session })}
          onFocus={() => setComposing(true)}
          onChange={(e) => {
            const value = e.target.value;
            draftRef.current = value;
            persistDraftState(value, submission.current, queueRef.current, queuePausedRef.current, waitingTurnIdRef.current);
            setDraft(value);
          }} onKeyDown={(e) => {
            if (e.key === "Enter" && !e.nativeEvent.isComposing && (e.ctrlKey || e.metaKey)) { e.preventDefault(); void send(); }
          }} />
        {running && !session?.paused && <button type="button" className={draft.trim() || attachments.items.length ? "composer-action secondary" : "composer-action"} aria-label={last.status === "stopping" ? mobileText("正在停止") : mobileText("停止运行")} title={last.status === "stopping" ? mobileText("正在停止") : mobileText("停止运行")} disabled={busy || last.status !== "running"} onClick={stop}><Square size={15} fill="currentColor" /></button>}
        {(!running || draft.trim() || attachments.items.length > 0) && <button type="submit" className="composer-action" aria-label={running && steer ? mobileText("现在补充") : willQueue ? mobileText("加入待发队列") : mobileText("发送")} title={running && steer ? mobileText("现在补充") : willQueue ? mobileText("加入待发队列") : mobileText("发送")} disabled={!ready || !session || session.single_turn || session.paused || (!reachable && !liveView) || attachments.uploading !== null || !draft.trim() && !attachments.items.length}><ArrowUp size={21} /></button>}
      </div>
    </form>
    {sheet?.kind === "detail" && <DetailSheet sessionID={id} target={sheet} onClose={closeSheet} onDenied={onDenied} />}
    {sheet?.kind === "session" && session && <Sheet title={chatTitle} onClose={closeSheet}>
      <dl className="session-facts"><dt>{mobileText("项目")}</dt><dd>{session.workspace}</dd>
        <dt>{mobileText("来源")}</dt><dd>{session.claude_desktop || session.origin === "desktop" ? "Claude Desktop" : mobileText("命令行")}</dd>
        {currentOptions(chosen) && <><dt>{mobileText("当前")}</dt><dd>{currentOptions(chosen)}</dd></>}</dl>
      {canChoose && <SessionOptions session={chosen} busy={running} onApply={async body => {
        const reply = await request(sessionPath(id) + "/options", { body });
        setSwitched({ turn: last?.id, options: body });
        setReload(n => n + 1);
        return reply;
      }} />}
      <SessionAccount id={id} request={request} visible={visible} paused={session.paused} onChanged={() => setReload(n => n + 1)} defaultOpen />
    </Sheet>}
    {takeover === "ask" && <Sheet title={mobileText("转到手机继续？")} onClose={() => setTakeover(false)}>
      <p>{occupied ? mobileText("转到手机后由 Cage 接着运行，电脑终端里的 Claude Code 会退出，历史会保留。它正忙时，会等这一轮结束。") : mobileText("这段会话正在电脑的 Claude Desktop 里打开。转到手机后由 Cage 接着运行，Desktop 那边的运行会结束，历史会保留。Desktop 正忙时，会等这一轮结束。")}</p>
      <div className="approval-actions"><button type="button" className="action secondary" onClick={() => setTakeover(false)}>{mobileText("取消")}</button>
        <button type="button" className="action primary" onClick={() => {
          setTakeover("accepted");
          if (refused) resumeQueue(); else if (hasMessage) { if (!occupied) setPreference(takeoverNoticed, "1"); void send(); }
        }}>{hasMessage || queue.length > 0 ? mobileText("发送并继续") : mobileText("转到手机继续")}</button></div>
    </Sheet>}
  </>;
}

createRoot(document.getElementById("root")).render(<><IconHints /><App /></>);
