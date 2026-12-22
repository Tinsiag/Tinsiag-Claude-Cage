import React, { useEffect, useState } from "react";
import { api } from "./api";
import { InlineSelect } from "./inline-select";
import { useTranslation } from "./interface-language.mjs";

function egressNICOption(nic, tr) {
  if (!nic.up) return { label: tr("{0}（未启用）", nic.name), disabled: true };
  if (!nic.ipv4) return { label: tr("{0}（无 IPv4）", nic.name), disabled: true };
  const label = nic.tunnel_ipv4 ? `${nic.name} · ${nic.tunnel_ipv4}` : nic.name;
  return { label, disabled: false };
}

export function EgressInterfaceRow({ value = "", onChange, disabled, apiClient = api }) {
  const tr = useTranslation();
  const [interfaces, setInterfaces] = useState(null);
  const [error, setError] = useState("");
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    const controller = new AbortController();
    apiClient("/host/interfaces", undefined, "GET", {}, { signal: controller.signal })
      .then((result) => {
        if (controller.signal.aborted) return;
        setError("");
        setInterfaces(result.interfaces);
      })
      .catch((err) => {
        if (!controller.signal.aborted) setError(err.message);
      });
    return () => controller.abort();
  }, [apiClient, revision]);
  const options = interfaces || [];
  const selectedName = value?.split("/")[0];
  const current = options.find((nic) => nic.name === selectedName);
  const missing = Boolean(value) && (current?.selection || current?.name) !== value;

  return (
    <div
      className="settings-row egress-interface-row"
      title={tr("代理核心经此网卡连接节点。默认自动按主机路由选择。手动指定的网卡不存在、未启用或没有 IPv4 时，外网保持关闭，不会改用其他网卡。")}
    >
      <div className="settings-row-copy">
        <strong>{tr("出口网卡")}</strong>
        {error && <small role="alert">{error}</small>}
      </div>
      <div className="settings-row-control settings-row-control--wide">
        <InlineSelect
          aria-label={tr("出口网卡")}
          value={value}
          onValueChange={onChange}
          onOpen={() => setRevision(r => r + 1)}
          disabled={disabled || (!interfaces && !error)}
        >
          <option value="">{tr("自动")}</option>
          {missing && (
            <option value={value} disabled>
              {current ? tr("{0}（请重新选择）", selectedName)
                : interfaces ? tr("{0}（不存在）", selectedName) : selectedName}
            </option>
          )}
          {options.map((nic) => {
            const option = egressNICOption(nic, tr);
            const selection = nic.selection || nic.name;
            return (
              <option key={selection} value={selection} disabled={option.disabled}>
                {option.label}
              </option>
            );
          })}
        </InlineSelect>
      </div>
    </div>
  );
}
