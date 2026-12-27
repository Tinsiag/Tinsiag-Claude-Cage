import React, { useEffect, useState } from "react";
import { createPortal } from "react-dom";
import { AppWindow, CopyPlus, ExternalLink, LoaderCircle } from "lucide-react";
import { api, nativeAvailable } from "./api";
import { getClientContext } from "./client-context.mjs";
import { useTranslation } from "./interface-language.mjs";
import { Modal } from "./modal";
import { ProgressBar } from "./progress-bar";
import "./app-clones.css";

export function AppClones() {
  const tr = useTranslation();
  const [shown, setShown] = useState(false);
  const context = getClientContext();
  if (!nativeAvailable() || context.client_only || !context.desktop_gateway || context.mode !== "local") return null;
  return <div className="settings-row">
    <div className="settings-row-copy">
      <strong id="app-clones-label">{tr("应用分身")}</strong>
    </div>
    <div className="settings-row-control">
      <button type="button" id="app-clones-manage" aria-labelledby="app-clones-label app-clones-manage"
        aria-haspopup="dialog" onClick={() => setShown(true)}>
        <CopyPlus size={15} />{tr("管理")}
      </button>
    </div>
    {shown && createPortal(<CloneDialog onClose={() => setShown(false)} />, document.body)}
  </div>;
}

function CloneDialog({ onClose }) {
  const tr = useTranslation();
  const [data, setData] = useState(null);
  const [name, setName] = useState("");
  const [copyProxy, setCopyProxy] = useState(false);
  const [pending, setPending] = useState("");
  const [error, setError] = useState("");
  useEffect(() => {
    const controller = new AbortController();
    api("/app-clones", undefined, "GET", {}, { signal: controller.signal })
      .then(setData).catch(e => { if (!controller.signal.aborted) setError(e.message); });
    return () => controller.abort();
  }, []);
  const launch = async (id) => {
    if (!data || pending) return;
    setPending(id || "create");
    setError("");
    try {
      await api("/app-clones", id ? { action: "open", id } :
        { action: "create", name: name.trim() || suggestion, copy_proxy: copyProxy });
      onClose();
    } catch (e) {
      setError(e.message);
      // A launch can fail after the new profile is safely on disk.
      try { setData(await api("/app-clones")); } catch { /* Keep the original error. */ }
      setPending("");
    }
  };
  let number = 1;
  const names = new Set(data?.clones.map(item => item.name));
  while (names.has(tr("分身 {0}", number))) number++;
  const suggestion = tr("分身 {0}", number);
  return <Modal title={tr("应用分身")} onClose={pending ? undefined : onClose}>
    <div className="modal-body app-clones">
      <p>{tr("新窗口使用独立的账号和磁盘，复用可用的系统镜像。关闭后可在这里重新打开。")}</p>
      <form onSubmit={event => { event.preventDefault(); launch(); }}>
        <div className="clone-create">
          <input aria-label={tr("名称")} placeholder={suggestion} maxLength={32}
            value={name} onChange={event => setName(event.target.value)} disabled={!!pending} />
          <button className="primary" disabled={!data || !!pending}>
            {pending === "create" && <LoaderCircle size={15} className="spin" />}{tr("创建并打开")}
          </button>
        </div>
        {data?.can_copy_proxy && <label className="modal-check">
          <input type="checkbox" checked={copyProxy} disabled={!!pending}
            onChange={event => setCopyProxy(event.target.checked)} />
          {tr("复制当前代理配置")}
        </label>}
        {copyProxy && <div className="field-help">{tr("包含订阅链接、节点凭据和线路。请在分身中确认并应用，后续修改互不影响。")}</div>}
      </form>
      {pending && <ProgressBar label={tr("正在处理…")} />}
      {error && <div role="alert" className="error-message">{error}</div>}
      {data?.clones.length > 0 && <div className="clone-list">
        {data.clones.map(item => <button key={item.id} type="button"
          disabled={!!pending || item.id === data.current} onClick={() => launch(item.id)}>
          <AppWindow size={17}/><bdi>{item.name}</bdi>
          {item.id === data.current ? tr("当前") : pending === item.id ?
            <LoaderCircle size={15} className="spin" /> : <ExternalLink size={15} />}
        </button>)}
      </div>}
    </div>
  </Modal>;
}
