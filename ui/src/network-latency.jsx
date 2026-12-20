import React, { useEffect, useRef, useState } from "react";
import { Activity } from "lucide-react";
import { api } from "./api";
import { useTranslation } from "./interface-language.mjs";

const interval = 30000;

export function NetworkLatency({ enabled, revision, selected }) {
  const tr = useTranslation();
  const [sample, setSample] = useState(null),
    [retry, setRetry] = useState(0);
  const nextCheck = useRef(0);
  useEffect(() => {
    if (!enabled) return;
    const controller = new AbortController();
    const { signal } = controller;
    let timer;
    const measure = async () => {
      try {
        const proxy = await api("/proxy", undefined, undefined, {}, { signal });
        if (signal.aborted) return;
        if (!proxy.active || !proxy.running || !proxy.selected) {
          setSample({ label: "延迟 —", detail: "当前代理未连接" });
        } else {
          const result = await api("/proxy/delay", { node_id: proxy.selected }, undefined, {}, { signal });
          if (signal.aborted) return;
          const current = await api("/proxy", undefined, undefined, {}, { signal });
          if (signal.aborted) return;
          if (
            !current.active ||
            !current.running ||
            current.selected !== proxy.selected ||
            current.revision !== proxy.revision
          ) {
            setSample(null);
          } else if (Number.isFinite(result.delay) && result.delay > 0) {
            setSample({
              label: `${Math.round(result.delay)} ms`,
              detail: result.target ||
                "当前节点到 www.gstatic.com 的 HTTP 往返延迟（统一延迟口径），通常不含建连开销，不代表网页首开耗时。每 30 秒更新，点击重新检测；环境联网状态单独检查。",
            });
          } else {
            setSample({
              label: "延迟不可用",
              detail: "当前节点测速未成功，点击重试",
            });
          }
        }
      } catch {
        if (!signal.aborted)
          setSample({
            label: "延迟不可用",
            detail: "无法测量当前节点延迟，点击重试",
          });
      } finally {
        if (!signal.aborted) {
          nextCheck.current = Date.now() + interval;
          timer = setTimeout(measure, interval);
        }
      }
    };
    // Briefly covering the window must not trigger another network probe.
    const remaining = nextCheck.current - Date.now();
    if (remaining > 0) timer = setTimeout(measure, remaining);
    else measure();
    return () => {
      controller.abort();
      clearTimeout(timer);
    };
  }, [enabled, revision, selected, retry]);
  return (
    <button
      className="status-latency"
      aria-label={tr("网络延迟：{0}", tr(enabled ? sample?.label || "检测中" : "未连接"))}
      title={
        enabled
          ? tr(sample?.detail || "正在检测当前节点的网络延迟")
          : tr("环境启动并连接代理后检测网络延迟")
      }
      disabled={!enabled}
      onClick={() => {
        nextCheck.current = 0;
        setSample(null);
        setRetry((value) => value + 1);
      }}
    >
      <Activity size={12} />
      <span>{tr(enabled ? sample?.label || "测延迟…" : "延迟 —")}</span>
    </button>
  );
}
