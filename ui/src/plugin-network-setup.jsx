import React, { useCallback, useEffect, useState } from "react";
import { api } from "./api";
import { localizeBackendMessage } from "./backend-message.mjs";
import { environmentCheck } from "./safety";
import { ProxySettings } from "./proxy-settings";
import { useTranslation } from "./interface-language.mjs";

// The importer prepares an exit; the workbench owns all route editing and
// network checks. Account data remains in the importer until this completes.
export function PluginNetworkSetup({ exitNodeID, onConfirm, onFinish }) {
  const tr = useTranslation();
  const [status, setStatus] = useState(null);
  const [setup, setSetup] = useState(null);
  const [dirty, setDirty] = useState(false);
  const [error, setError] = useState("");
  const [checking, setChecking] = useState(false);
  const refresh = useCallback(async () => setStatus(await api("/status")), []);
  useEffect(() => {
    let alive = true;
    const tick = async () => {
      try {
        const value = await api("/status");
        if (alive) setStatus(value);
      } catch (e) {
        if (alive) setError(e.message);
      }
    };
    void tick();
    const timer = setInterval(tick, 4000);
    return () => {
      alive = false;
      clearInterval(timer);
    };
  }, []);
  const applied = Boolean(
    setup?.active &&
    setup.blockReason === "ready" &&
    !setup.busy &&
    (!exitNodeID || setup.selectedID === exitNodeID) &&
    !dirty &&
    !status?.job?.running,
  );
  const ready = applied && status?.ready && status.vm_running && !status.network_paused && setup.networkOpen;
  const check = environmentCheck(status, tr, onConfirm);
  const checkNetwork = async () => {
    setChecking(true);
    setError("");
    try {
      await check.run();
      await refresh();
    } catch (e) {
      setError(e.message);
    } finally {
      setChecking(false);
    }
  };
  const finish = async () => {
    setChecking(true);
    setError("");
    try {
      const proxy = await api("/proxy");
      if (!proxy.network_open || (exitNodeID && proxy.selected !== exitNodeID))
        throw new Error(tr("网络尚未就绪，请先应用配置并通过联网检查。"));
      onFinish({ configured: true });
    } catch (e) {
      setError(e.message);
    } finally {
      setChecking(false);
    }
  };
  return (
    <div className="plugin-network-setup settings-content">
      <header>
        <h2>{tr("配置导入环境的网络")}</h2>
        <p>
          {tr(
            "中转默认沿用当前配置，可在这里调整。应用网络后，当前环境的所有账号都会使用这条线路。",
          )}
        </p>
      </header>
      {status ? (
        <ProxySettings
          importing
          status={status}
          importedExitID={exitNodeID}
          onApplied={refresh}
          onConfirm={onConfirm}
          onDirty={setDirty}
          onSetupState={setSetup}
        />
      ) : (
        <p role="status">{tr("正在读取代理配置…")}</p>
      )}
      {error && (
        <p role="alert" className="plugin-network-error">
          {localizeBackendMessage(error, tr)}
        </p>
      )}
      <footer>
        <span role="status">
          {ready
            ? tr("网络已就绪，可以继续导入账号数据。")
            : status?.job?.running ? localizeBackendMessage(status.job.message, tr) || tr("检查进行中")
            : applied && localizeBackendMessage(status?.job?.error, tr) || tr("请先配置并应用网络，通过检查后再继续。")}
        </span>
        <button
          type="button"
          disabled={checking || Boolean(setup?.busy)}
          onClick={() => onFinish({ configured: false })}
        >
          {tr("返回导入预览")}
        </button>
        {applied && !ready && (
          <button type="button" disabled={checking} onClick={checkNetwork}>
            {check.label}
          </button>
        )}
        <button
          type="button"
          className="primary"
          disabled={!ready || checking}
          onClick={finish}
        >
          {tr("下一步：导入账号数据")}
        </button>
      </footer>
    </div>
  );
}
