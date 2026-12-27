import React, { useEffect, useId, useRef, useState } from "react";
import { createPortal } from "react-dom";
import { FolderOpen } from "lucide-react";
import { PasswordField } from "./account";
import { api, native, nativeAvailable } from "./api";
import { localizeBackendMessage } from "./backend-message.mjs";
import { clientStorageKey } from "./client-context.mjs";
import { formatBytes, isPackageJob, packageProgress, replacesEnvironment } from "./environment-package-state.mjs";
import { activeInterfaceLanguage, translate, useTranslation } from "./interface-language.mjs";
import { Modal } from "./modal";
import { isWindows } from "./platform.mjs";
import { SafetyMessage } from "./safety-message";
import { useMaintenanceJob } from "./use-maintenance-job";
import { ProgressBar } from "./progress-bar";
import "./environment-package.css";

// Whether an export or import can start or be cancelled, and what the last
// one did. It is read again with every step of a running job.
export function usePackageStatus(job, revision, request = api) {
  const [status, setStatus] = useState(null);
  const [error, setError] = useState("");
  const step = isPackageJob(job) && job.running ? packageProgress(job.message).step : "";
  useEffect(() => {
    let live = true;
    request("/environment/package")
      .then(next => { if (live) { setStatus(next); setError(""); } })
      .catch(failure => { if (live) setError(failure.message); });
    return () => { live = false; };
  }, [job?.id, job?.running, step, revision]);
  return { status, error };
}

export function EnvironmentPackage({ status }) {
  const tr = useTranslation();
  const [dialog, setDialog] = useState("");
  const { job, readError, accept } = useMaintenanceJob(clientStorageKey("cage-package-job"), isPackageJob(status.job) ? status.job : null);
  const busy = Boolean(status.job?.running || job?.running);
  const { status: packages, error } = usePackageStatus(job, `${status.job?.id}:${status.job?.running}:${status.vm_running}`);
  const blocked = packages?.import_blocked || packages?.export_blocked;
  const result = packages?.result?.kind === "export" && packages.result;
  const close = () => setDialog("");
  const started = next => { close(); accept(next); };
  return <section className="environment-versions environment-storage" aria-label={tr("导出与导入")}>
    <h4>{tr("导出与导入")}</h4>
    <p className="field-help">{tr("把整个 Linux 环境保存成一个加密文件，包含代理节点、设置、Claude 账号和密码保险箱，可用于备份或换电脑。宿主机上的项目文件夹需要另外复制。")}</p>
    <div className="storage-actions">
      <button type="button" disabled={busy || !packages || Boolean(packages.export_blocked)} onClick={() => setDialog("export")}>{tr("导出环境")}</button>
      <button type="button" disabled={busy || !packages || Boolean(packages.import_blocked)} onClick={() => setDialog("import")}>{tr("导入环境")}</button>
    </div>
    {blocked && !busy && <p className="field-help"><SafetyMessage message={blocked} /></p>}
    {job?.running && <PackageProgress job={job} cancelable={packages?.cancelable} />}
    {result && !busy && <p role="status" className="field-help">{tr("导出包已保存到 {0}（{1}）。", result.path, formatBytes(result.bytes))}</p>}
    {!busy && job?.canceled && <p role="status" className="field-help">{tr("操作已取消")}</p>}
    {(error || readError || !busy && job?.error) && <p role="alert" className="error-message"><SafetyMessage message={error || readError || job.error} /></p>}
    {dialog === "export" && <ExportEnvironment packages={packages} onClose={close} onStarted={started} />}
    {dialog === "import" && <ImportEnvironment packages={packages} onClose={close} onStarted={started} />}
  </section>;
}

export function PackageProgress({ job, cancelable, request = api }) {
  const tr = useTranslation();
  const [canceling, setCanceling] = useState(false);
  const [error, setError] = useState("");
  const { step, amount, done, total } = packageProgress(job.message);
  const cancel = async () => {
    setCanceling(true);
    setError("");
    try { await request("/environment/package/cancel", {}); }
    catch (failure) { setError(failure.message); setCanceling(false); }
  };
  return <div className="package-progress">
    <div><p role="status">{localizeBackendMessage(step, tr) || tr("正在处理…")}</p>{amount && <span>{amount}</span>}</div>
    <progress aria-label={localizeBackendMessage(step, tr) || tr("正在处理…")} {...(total ? { value: done, max: total } : {})} />
    {cancelable && <button type="button" disabled={canceling} onClick={cancel}>{tr("取消")}</button>}
    {error && <p role="alert" className="error-message"><SafetyMessage message={error} /></p>}
  </div>;
}

// Settings disables its whole form while a job runs, so the dialogs are
// placed outside of it.
function PackageDialog({ title, action, danger, disabled, submitting, error, onClose, onSubmit, children }) {
  const tr = useTranslation();
  const form = useId();
  return createPortal(<Modal title={title} onClose={submitting ? undefined : onClose} footer={<>
    <button type="button" disabled={submitting} onClick={onClose}>{tr("取消")}</button>
    <button className={danger ? "primary danger" : "primary"} form={form} disabled={disabled || submitting}>{submitting ? tr("正在处理…") : action}</button>
  </>}>
    <form id={form} className="modal-body project-form" onSubmit={event => { event.preventDefault(); if (!disabled && !submitting) void onSubmit(); }}>
      {children}
      {submitting && <ProgressBar label={tr("正在处理…")} />}
      {error && <p role="alert" className="error-message"><SafetyMessage message={error} /></p>}
    </form>
  </Modal>, document.body);
}

function PackagePath({ label, choose, value, disabled, onChange, onChoose }) {
  const tr = useTranslation();
  const id = useId();
  return <>
    <label htmlFor={id}>{label}</label>
    <div className="folder-input">
      <input id={id} value={value} disabled={disabled} spellCheck="false" autoComplete="off" placeholder={tr("导出包的完整路径")}
        onChange={event => onChange(event.target.value)} />
      {nativeAvailable() && <button type="button" disabled={disabled} onClick={onChoose}><FolderOpen size={15} aria-hidden="true" />{choose}</button>}
    </div>
  </>;
}

function ExportEnvironment({ packages, onClose, onStarted }) {
  const tr = useTranslation();
  const [path, setPath] = useState("");
  // The system's own dialog has asked about replacing the file it names.
  const [chosen, setChosen] = useState("");
  const [password, setPassword] = useState("");
  const [confirmation, setConfirmation] = useState("");
  const [accountPassword, setAccountPassword] = useState("");
  const [size, setSize] = useState(0);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");
  useEffect(() => {
    let live = true;
    api("/environment/package/estimate").then(next => { if (live) setSize(next.package_bytes); }).catch(() => {});
    return () => { live = false; };
  }, []);
  const choose = async () => {
    setError("");
    try {
      const selected = await native("choosePackage", { mode: "save", name: packages.default_name });
      if (selected) { setPath(selected); setChosen(selected); }
    } catch (failure) { setError(failure.message); }
  };
  const submit = async () => {
    if (password !== confirmation) { setError("两次密码不一致"); return; }
    setSubmitting(true);
    setError("");
    try {
      onStarted(await api("/environment/package/export", { path, password, account_password: accountPassword, overwrite: path === chosen && /\.cagepkg$/i.test(path) }));
    } catch (failure) { setError(failure.message); setSubmitting(false); }
  };
  return <PackageDialog title="导出环境" action={packages.running ? tr("停止环境并导出") : tr("导出环境")} submitting={submitting} error={error}
    disabled={!path.trim() || !password || !confirmation || !accountPassword} onClose={onClose} onSubmit={submit}>
    {packages.running && <p>{tr("导出时会停止环境，终端和正在运行的 Claude 会话会结束，请先保存文件。写完后环境会自动重新启动。")}</p>}
    <PackagePath label={tr("保存位置")} choose={tr("选择保存位置")} value={path} disabled={submitting} onChange={setPath} onChoose={choose} />
    {size > 0 && <p className="field-help">{tr("预计大小约 {0}", formatBytes(size))}</p>}
    <PasswordField label={tr("导出包密码")} value={password} onChange={setPassword} autoComplete="new-password" />
    <PasswordField label={tr("确认密码")} value={confirmation} onChange={setConfirmation} autoComplete="new-password" />
    <p className="field-help">{tr("导出包里有登录状态和保存的密码，请妥善保管。忘记导出包密码后无法打开。")}</p>
    <PasswordField label={tr("Cage 账户密码")} value={accountPassword} onChange={setAccountPassword} />
  </PackageDialog>;
}

export function ImportEnvironment({ packages, onClose, onStarted, request = api }) {
  const tr = useTranslation();
  const [path, setPath] = useState("");
  const [answer, setAnswer] = useState(null);
  const [password, setPassword] = useState("");
  const [accountPassword, setAccountPassword] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");
  const asked = useRef("");
  const file = path.trim();
  const found = answer?.path === file ? answer : null;
  const inspect = async file => {
    asked.current = file;
    const next = await request("/environment/package/inspect", { path: file }).catch(failure => ({ problem: failure.message }));
    if (asked.current === file) setAnswer({ ...next, path: file });
  };
  // Not when the field loses the focus: the dialog grows with the answer, and
  // the click that took the focus would miss its button.
  useEffect(() => {
    if (!file || file === asked.current) return;
    const timer = setTimeout(() => void inspect(file), /\.cagepkg$/i.test(file) ? 400 : 1500);
    return () => clearTimeout(timer);
  }, [file]);
  const choose = async () => {
    setError("");
    try {
      const selected = await native("choosePackage", { mode: "open" });
      if (selected) { setPath(selected); await inspect(selected); }
    } catch (failure) { setError(failure.message); }
  };
  const submit = async () => {
    setSubmitting(true);
    setError("");
    try {
      onStarted(await request("/environment/package/import", { path: file, password, account_password: accountPassword, replace: found.replaces }));
    } catch (failure) { setError(failure.message); setSubmitting(false); }
  };
  return <PackageDialog title="导入环境" action={found?.replaces ? tr("替换并导入") : tr("导入环境")} danger={found?.replaces} submitting={submitting} error={error || found?.problem}
    disabled={!found || Boolean(found.problem) || !password || !accountPassword} onClose={onClose} onSubmit={submit}>
    <PackagePath label={tr("导出包文件")} choose={tr("选择导出包")} value={path} disabled={submitting} onChange={value => { setPath(value); setError(""); }} onChoose={choose} />
    {found?.created_at && <p className="field-help" role="status">{tr("导出于 {0} · Cage {1} · {2}，导入需要约 {3} 可用空间",
      new Date(found.created_at * 1000).toLocaleString(activeInterfaceLanguage()), found.cage_version, formatBytes(found.package_bytes), formatBytes(found.required_bytes))}</p>}
    {found?.replaces && !found.problem && <>
      <p>{tr("本机现有的环境、节点、设置、Claude 账号和密码保险箱会被替换。旧环境会保留为备份，可在「旧环境归档与恢复」中恢复或删除。")}</p>
      {packages.running && <p>{tr("校验通过后会停止当前环境，终端和正在运行的 Claude 会话会结束，请先保存文件。")}</p>}
    </>}
    <PasswordField label={tr("导出包密码")} value={password} onChange={setPassword} autoComplete="off" />
    <PasswordField label={tr("Cage 账户密码")} value={accountPassword} onChange={setAccountPassword} />
    <p className="field-help">{tr("导入后仍使用本机的 Cage 用户名和密码。")}</p>
  </PackageDialog>;
}

// Goes back to the environment that an import replaced.
export function RestoreEnvironment({ archive, onClose, onStarted }) {
  const tr = useTranslation();
  const [password, setPassword] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState("");
  const submit = async () => {
    setSubmitting(true);
    setError("");
    try {
      onStarted(await api("/environment/device-reset/restore", { kind: "archive", id: archive.id, account_password: password }));
    } catch (failure) { setError(failure.message); setSubmitting(false); }
  };
  return <PackageDialog title="回滚到这个旧环境？" action={tr("确认回滚旧机")} submitting={submitting} error={error}
    disabled={archive.needs_password && !password} onClose={onClose} onSubmit={submit}>
    <p>{tr("将停止当前环境，换回导入前的环境、节点、设置、Claude 账号和密码保险箱。当前环境会保留为归档。")}</p>
    {archive.needs_password && <PasswordField label={tr("导入前的 Cage 账户密码")} value={password} onChange={setPassword} />}
  </PackageDialog>;
}

const acknowledged = "cage-environment-replaced";
export const acknowledgeResult = result => {
  try { localStorage.setItem(acknowledged, String(result.completed_at_ms)); } catch { /* Shown again without storage. */ }
};

// The desktop pet lives in the app, with settings of its own.
export const reloadCompanion = async () => {
  if (isWindows && nativeAvailable()) await native("companion", { operation: "reload" }).catch(() => {});
};

// Tells what is left to do once another environment is in place, and loads
// the page anew: all it shows belongs to the environment before.
export function EnvironmentReplaced({ job, onNotice }) {
  const tr = useTranslation();
  const [result, setResult] = useState(null);
  const known = useRef(0);
  const finished = job?.id && !job.running && (isPackageJob(job) || replacesEnvironment(job)) ? job : null;
  useEffect(() => {
    api("/environment/package").then(({ result: last }) => {
      if (!last || last.completed_at_ms === known.current) return;
      known.current = last.completed_at_ms;
      const stale = last.completed_at_ms > performance.timeOrigin;
      if (last.kind === "export") {
        if (stale) onNotice(translate("导出包已保存到 {0}（{1}）。", last.path, formatBytes(last.bytes)));
        return;
      }
      try { if (localStorage.getItem(acknowledged) === String(last.completed_at_ms)) return; } catch { /* Shown again without storage. */ }
      if (stale) void reloadCompanion();
      setResult({ ...last, stale, error: finished?.error });
    }).catch(() => {});
  }, [finished?.id]);
  if (!result) return null;
  const proceed = () => {
    acknowledgeResult(result);
    if (result.stale) location.reload();
    else setResult(null);
  };
  return <Modal title={result.kind === "import" ? "环境已导入" : result.kind === "restore" ? "已恢复旧环境" : "已换回原来的环境"}
    footer={<button className="primary" autoFocus onClick={proceed}>{result.stale ? tr("进入工作台") : tr("知道了")}</button>}>
    <div className="modal-body">
      <ul className="package-notes">
        {result.kind === "recovered" && <li>{tr("上次导入没有完成，Cage 已恢复到导入前的状态，数据没有丢失。")}</li>}
        {result.needs_node && <li>{tr("没有可用的代理节点。请在「设置 → 网络与代理」中选择节点，再启动环境。")}</li>}
        {result.dropped_nodes > 0 && <li>{tr("{0} 个节点依赖原电脑上的文件或网卡，没有导入。", result.dropped_nodes)}</li>}
        {result.kind === "import" && result.key_changed && <li>{tr("本机原来的恢复密钥已失效，请在「设置 → 账户」重新生成并保存。")}</li>}
        {result.kind === "import" && <li>{tr("项目文件夹不在导出包里。请从原电脑复制，再在 Cage 中重新打开。")}</li>}
        {result.archive_id && <li>{tr("之前的环境保留在「设置 → 环境与恢复 → 旧环境归档与恢复」，确认不再需要后可以删除。")}</li>}
      </ul>
      {result.error && <p role="alert" className="error-message"><SafetyMessage message={result.error} /></p>}
    </div>
  </Modal>;
}
