import { mobileText } from "./language.mjs";
import React, { useEffect, useRef, useState } from "react";
import { ChevronRight, FolderOpen, Globe2, LayoutGrid, LoaderCircle, LogOut, MessageCircle, SquareTerminal, Monitor, Plus, Settings, Sparkles } from "lucide-react";
import { InlineSelect } from "./inline-select";
import { SessionRow, sortSessions } from "./session-row";

export const workspaceTools = [
  {id:"browser", name:mobileText("浏览器"), icon:Globe2, note:mobileText("打开电脑里的网页")},
  {id:"claude", name:"Claude.ai", icon:Sparkles, note:mobileText("在电脑的浏览器里使用")},
  {id:"desktop", name:"Claude Desktop", icon:Monitor, note:mobileText("查看并操作电脑上的窗口")},
];

export function CodeNavigation({catalog, project, sessions, current, creating, onProject, onSession, onNew, onAction, formatTime}) {
  if (!catalog) return <p className="nav-note" role="status">{mobileText("正在读取项目…")}</p>;
  if (!project) return <p className="nav-note">{mobileText("请先在电脑 Cage 打开项目。")}</p>;
  return <section className="code-navigation" aria-label={mobileText("Claude Code 项目和会话")}>
    <div className="project-field">
      <InlineSelect label={mobileText("选择项目")} icon={<FolderOpen size={16} />} value={project.path}
        disabled={creating} onChange={onProject} options={catalog.projects.map(p => ({
          value:p.path, label:p.name, optionLabel:p.name + " · " + p.path,
        }))} />
    </div>
    <div className="row-heading"><h2>{mobileText("会话")}</h2><button type="button" className="nav-new" onClick={onNew} disabled={creating || !catalog.ready}>
      {creating ? <LoaderCircle size={15} className="spin" /> : <Plus size={15} />}{mobileText("新建会话")}</button></div>
    {sessions.length ? <ul className="session-list">{sessions.map(s => <SessionRow key={s.id} session={s} current={current === s.id}
      disabled={creating} onSelect={() => onSession(s.id)} onAction={onAction} detail={formatTime(s.updated_at)}/>)}</ul>
      : <p className="nav-note">{catalog.ready ? mobileText("这个项目还没有会话。") : mobileText("请先在电脑上启动 Cage。")}</p>}
  </section>;
}

// Sessions that need an answer come first, then the working ones. Everything
// else stays under its project.
export function ProjectTree({catalog, projectPath, sessionID, expanded, toggle, creating, onNew, onSession, onAction, formatTime}) {
  const projects = catalog?.projects || [];
  const nameOf = project => projects.some(other => other !== project && other.name === project.name) ? project.path : project.name;
  const projectOf = session => projects.find(project => (project.folders || [project.path]).includes(session.workspace));
  const row = (session, withProject) => <SessionRow key={session.id} session={session} current={session.id === sessionID} disabled={creating}
    detail={[withProject && projectOf(session) && nameOf(projectOf(session)), formatTime(session.updated_at)].filter(Boolean).join(" · ")}
    onSelect={() => onSession(session.workspace, session.id)} onAction={onAction}/>;
  const urgent = (catalog?.sessions || []).filter(session => session.active && !session.paused && projectOf(session)).sort(sortSessions);
  const waiting = urgent.filter(session => session.awaiting_approval), working = urgent.filter(session => !session.awaiting_approval);
  return <section className="project-tree" aria-label={mobileText("Claude Code 项目和会话")}>
    {catalog?.shared_sessions === false && <p className="nav-note">{mobileText("当前启动配置使用独立移动会话。共享电脑终端需要使用 claude 启动命令。")}</p>}
    {waiting.length > 0 && <><h2 className="waiting">{mobileText("等你批准")}</h2><ul className="home-sessions" aria-label={mobileText("等你批准")}>{waiting.map(session => row(session, true))}</ul></>}
    {working.length > 0 && <><h2>{mobileText("进行中")}</h2><ul className="home-sessions" aria-label={mobileText("进行中")}>{working.map(session => row(session, true))}</ul></>}
    {!catalog ? <p className="nav-note" role="status">{mobileText("正在读取项目…")}</p> :
      !projects.length ? <p className="nav-note">{mobileText("请在电脑 Cage 打开项目。")}</p> : <h2>{mobileText("项目")}</h2>}
    {projects.map((project, index) => {
        const path = project.path;
        const open = expanded.get(path) ?? (path === projectPath || index === 0);
        const name = nameOf(project);
        const all = catalog.sessions.filter(s => (project.folders || [path]).includes(s.workspace));
        const sessions = all.filter(s => !urgent.includes(s)).sort(sortSessions);
        return <div className="tree-project" key={path}>
          <div className="tree-row">
            <button type="button" className="tree-folder" title={path} aria-label={mobileText("项目 {0}", name)}
              aria-expanded={open} onClick={() => toggle(path, !open)}>
              <ChevronRight size={16} /><span>{name}</span>{all.length > 0 && <small>{all.length}</small>}
            </button>
            <button type="button" className="icon-button tree-new" aria-label={mobileText("在 {0} 新建会话", name)}
              title={mobileText("在 {0} 新建会话", name)} disabled={creating || !catalog.ready} onClick={() => onNew(project)}>
              <Plus size={19} />
            </button>
          </div>
          {open && <ul className="home-sessions" aria-label={mobileText("{0}的会话", name)}>
            {sessions.length ? sessions.map(session => row(session)) : <li className="tree-empty">{all.length ? mobileText("会话都在上方") : mobileText("暂无会话")}</li>}
          </ul>}
        </div>;
      })}
  </section>;
}

function WorkspaceSidebarBody({active, name, ready, onTool, onTab, onExit, onSettings, nativePhone, chats, children}) {
  const section = workspaceTools.some(tool => tool.id === active) ? "more" : active === "chat" && chats ? "chat" : "sessions";
  const [tab, setTab] = useState(section);
  useEffect(() => setTab(section), [section]);
  useEffect(() => onTab(tab), [onTab, tab]);
  const tabs = [{id:"sessions", name:mobileText("会话"), icon:SquareTerminal}, ...(chats ? [{id:"chat", name:mobileText("聊天"), icon:MessageCircle}] : []),
    {id:"more", name:mobileText("更多"), icon:LayoutGrid}];
  return <>
    <header className="drawer-heading"><h2>{name || mobileText("远程工作台")}<small className={ready ? "ready" : ""}>{ready ? mobileText("已连接") : mobileText("正在连接")}</small></h2>
      <button type="button" className="icon-button" aria-label={mobileText("设置")} title={mobileText("设置")} onClick={onSettings}><Settings size={20}/></button>
      <a className="icon-button" href={nativePhone ? "cage://home" : "/"} aria-label={mobileText("退出")} title={mobileText("退出")}
        onClick={event => {if (onExit()) event.preventDefault();}}><LogOut size={20}/></a></header>
    <div className="drawer-content">
      {tab === "sessions" ? children : tab === "chat" ? chats : <nav className="workspace-tools" aria-label={mobileText("远程工具")}>
        <p className="nav-note">{mobileText("以下功能传输的是电脑画面，比对话慢，也更耗流量。")}</p>
        {workspaceTools.map(({id, name:toolName, icon:Icon, note}) =>
        <button key={id} type="button" className="tool-link" aria-current={id === active ? "page" : undefined} onClick={() => onTool(id)}>
          <Icon size={20} /><span><strong>{toolName}</strong><small>{note}</small></span><ChevronRight size={17} />
        </button>)}</nav>}
    </div>
    <nav className="drawer-tabs" aria-label={mobileText("分区")}>{tabs.map(({id, name:label, icon:Icon}) =>
      <button key={id} type="button" aria-current={id === tab ? "page" : undefined} onClick={() => setTab(id)}><Icon size={20} /><span>{label}</span></button>)}</nav>
  </>;
}

export function WorkspaceSidebar(props) {
  return <aside className="workspace-sidebar" aria-label={mobileText("工作区侧栏")}>
    <WorkspaceSidebarBody {...props} />
  </aside>;
}

export function WorkspaceDrawer({open, onClose, ...bodyProps}) {
  const panel = useRef(null);
  useEffect(() => {
    const dialog = panel.current;
    let frame;
    let timer;
    if (open) {
      if (!dialog.open) { dialog.showModal(); dialog.focus(); }
      frame = requestAnimationFrame(() => { frame = requestAnimationFrame(() => { dialog.dataset.visible = "true"; }); });
    } else if (dialog.open) {
      delete dialog.dataset.visible;
      if (matchMedia("(prefers-reduced-motion: reduce)").matches) dialog.close();
      else timer = setTimeout(() => dialog.close(), 240);
    }
    return () => { cancelAnimationFrame(frame); clearTimeout(timer); };
  }, [open]);
  return <dialog className="workspace-drawer" tabIndex={-1} ref={panel} aria-label={mobileText("工作区侧栏")}
    onCancel={event => {event.preventDefault(); onClose();}}
    onClick={event => {
      if (event.target !== panel.current) return;
      const rect = panel.current.getBoundingClientRect();
      if (event.clientX < rect.left || event.clientX >= rect.right || event.clientY < rect.top || event.clientY >= rect.bottom) onClose();
    }}>
    <WorkspaceSidebarBody {...bodyProps} />
  </dialog>;
}
