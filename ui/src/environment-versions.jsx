import React, { useEffect, useRef, useState } from "react";
import { api } from "./api";
import { RefreshCw } from "lucide-react";
import { CLAUDE_DESKTOP_UPDATE_CONFIRM } from "./account-desktop-state.mjs";
import { SafetyMessage } from "./safety-message";
import { isVersionJob } from "./safety-state.mjs";
import { localizeBackendMessage } from "./backend-message.mjs";
import { useTranslation } from "./interface-language.mjs";
import { ProgressBar } from "./progress-bar";

export function EnvironmentVersions({ status, onConfirm, onJob, onDetails }) {
  const tr = useTranslation();
  const [data, setData] = useState(null), [desktop, setDesktop] = useState(null), [error, setError] = useState(""), [loading, setLoading] = useState(false), [starting, setStarting] = useState(false);
  const [jobError, setJobError] = useState(""), [jobID, setJobID] = useState("");
  const revision = useRef(0), loaded = useRef(false);
  const job = status.job, jobRunning = Boolean(job?.running);
  const refresh = async () => {
    const current = ++revision.current;
    setLoading(true);
    try {
      const [versions, desktopState] = await Promise.all([
        api("/environment/versions"),
        status.vm_running ? api("/claude-desktop").catch(() => null) : null,
      ]);
      if (current !== revision.current) return;
      loaded.current = true;
      setData(versions);
      setDesktop(desktopState?.installed ? desktopState : null);
      setError("");
    } catch (e) {
      if (current === revision.current) setError(e.message);
    } finally {
      if (current === revision.current) setLoading(false);
    }
  };
  useEffect(() => {
    // The versions change when an operation ends. Reading them as it starts
    // only makes the guest busier.
    if (!jobRunning || !loaded.current) void refresh();
  }, [status.vm_running, jobRunning]);
  useEffect(() => () => { revision.current++; }, []);
  const failure = result => result.error || (result.canceled ? tr("操作已取消") : "");
  // The workbench already follows the running operation.
  useEffect(() => {
    if (!jobID || (job?.id === jobID && job.running)) return;
    if (job?.id === jobID) setJobError(failure(job));
    setJobID("");
  }, [jobID, job]);
  const busy = jobRunning || starting;
  const start = async (path) => {
    setStarting(true); setError(""); setJobError("");
    try {
      const accepted = await api(path, {});
      if (accepted?.running) {
        onJob(accepted);
        setJobID(accepted.id);
      } else if (accepted) {
        setJobError(failure(accepted));
        await refresh();
      }
    } catch (e) { setJobError(e.message); }
    finally { setStarting(false); }
  };
  const update = async (tools) => {
    if (await onConfirm({
      title: tools ? "更新环境工具？" : "更新环境组件？",
      body: "请先保存浏览器和编辑器中的内容。浏览器、编辑器会短暂重启，编辑器内的终端可能结束；工作台终端、项目文件和登录状态会保留。",
      confirm: tools ? "更新工具" : "更新组件",
    })) await start(tools ? "/environment/tools" : "/environment/update");
  };
  const updateDesktop = async () => {
    const wasRunning = Boolean(desktop?.any_running ?? desktop?.running);
    if (!wasRunning || await onConfirm(CLAUDE_DESKTOP_UPDATE_CONFIRM)) await start("/claude-desktop/update");
  };
  const updating = isVersionJob(job);
  const componentLabels = { current: "已同步", update_required: "需要更新", stopped: "环境已停止", unknown: "暂时无法确认" };
  const toolNames = { firefox: "浏览器", code_server: "文件编辑器", claude: "Claude Code", mise: "工具版本管理器", node: "Node.js", python: "Python", git: "Git", gh: "GitHub CLI", proxy: "代理核心" };
  const toolRows = data?.tools ? Object.entries(toolNames).filter(([key]) => data.tools[key]) : [];
  return (
    <section className="environment-versions" aria-label={tr("环境版本")}>
      <h4>{tr("版本与组件")}</h4>
      <div className="setting-summary-row"><span>{tr("控制服务")}</span><strong>{data?.controller?.version || "—"}</strong></div>
      <div className="setting-summary-row"><span>{tr("环境组件")}</span><strong>{componentLabels[data?.components?.status] ? tr(componentLabels[data.components.status]) : (loading ? tr("正在读取…") : tr("暂时无法确认"))}</strong></div>
      {(toolRows.length > 0 || desktop?.installed) && <table className="environment-tool-table">
        <thead><tr><th>{tr("工具")}</th><th>{tr("当前版本")}</th><th>{tr("受管版本")}</th></tr></thead>
        <tbody>
          {toolRows.map(([key, name]) => <tr key={key}><td>{tr(name)}</td><td>{data.tools[key]?.current || "—"}</td><td>{tr(data.tools[key]?.required || "—")}</td></tr>)}
          {desktop?.installed && <tr key="claude-desktop"><td>Claude Desktop</td><td>{desktop.version ? `v${desktop.version}` : "—"}</td><td>{tr("官方软件源")}</td></tr>}
        </tbody>
      </table>}
      {(jobError || error || data?.error) && <p role="alert" className="error-message"><SafetyMessage message={jobError || error || data.error} /></p>}
      {(starting || updating) && <div className="environment-update-progress" role="status">
        <RefreshCw size={15} className="spin" aria-hidden="true" />
        <div className="environment-update-state">
          <span>{updating && job.message ? localizeBackendMessage(job.message, tr) : tr("正在处理…")}</span>
          <span className="job-progress-below"><ProgressBar job={updating ? job : undefined} label={tr("正在处理…")} /></span>
        </div>
        {updating && <button type="button" className="text-button" onClick={onDetails}>{tr("查看进度")}</button>}
      </div>}
      <div className="environment-version-actions">
        {/* A fixed label keeps the buttons after it in place while reading. */}
        <button disabled={loading || busy} aria-busy={loading} onClick={refresh}><RefreshCw size={14} className={loading ? "spin" : undefined} aria-hidden="true" />{tr("刷新版本")}</button>
        {data?.components?.update_required && <button className="primary" disabled={busy || !status.vm_running} onClick={() => update(false)}>{tr("更新环境组件")}</button>}
        <button disabled={busy || !data?.tools_update_allowed} onClick={() => update(true)}>{tr("更新环境工具")}</button>
        {desktop?.installed && <button disabled={busy || !status.vm_running} onClick={updateDesktop}>{tr("更新 Claude Desktop")}</button>}
      </div>
      <p className="field-help">{tr("组件更新保留虚拟磁盘与终端。工具更新需先启动环境并同步组件，依赖通过已选代理下载；无需放行业务网络，也不会自动恢复已暂停的外网。")}</p>
    </section>
  );
}
