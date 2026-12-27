export function isSafetyCheckMessage(message) {
  return typeof message === "string" && /关键(?:检查|检测)(?:尚未|未|失败|证据不完整)|完成关键检查|外网(?:未放行|保持关闭)|浏览器配置检查未通过/.test(message);
}

const waitLabels = {
  static_ip: "等待绑定的静态 IP 恢复",
  guest_memory: "等待客机内存缓解",
  host_memory: "等待主机内存缓解",
  both_memory: "等待客机和主机内存缓解",
  memory: "等待内存缓解",
  browser_check: "浏览器检查未通过",
};

// The status bar uses the backend's wait token. Unrecognized values stay on
// the ordinary exit label.
export function exitStatusLabel(status) {
  return waitLabels[status?.network_interruption?.wait] || "";
}

export function networkState(status, now = Date.now()) {
  if (!status?.vm_running) return { mode: "stopped", label: "环境已停止" };
  const gate = status.safety?.gate;
  if (!gate) return { mode: "unknown", label: "外网状态待确认" };
  const until = Date.parse(gate.until);
  if (gate.mode === "open" && Number.isFinite(until) && until > now) {
    // DNS availability affects the health display, not the exit permission.
    if (gate.dns_unavailable)
      return { mode: "open", healthy: false, dnsUnavailable: true, label: "连接失败" };
    return { mode: "open", healthy: true, label: "外网已放行" };
  }
  if (gate.mode === "checking" && Number.isFinite(until) && until > now)
    return { mode: "checking", label: "正在检查" };
  if (gate.mode === "closed" || (Number.isFinite(until) && until <= now))
    return { mode: "closed", label: "外网已关闭" };
  return { mode: "unknown", label: "外网状态待确认" };
}

const networkJobs = new Set(["safety", "network-recovery", "proxy-network"]);

// These jobs hold the environment's operation lock only to check or restore
// the network. Nothing in the environment stops, so whatever does not need
// that lock stays available while they run.
export function isNetworkJob(job) {
  return Boolean(job?.running && networkJobs.has(job.kind));
}

const updateJobs = new Set(["environment-tools", "claude-desktop-install", "claude-desktop-update", "desktop-app-install", "desktop-app-update"]);

// These jobs take minutes to download and install packages. Terminals and
// project files stay available meanwhile.
export function isUpdateJob(job) {
  return Boolean(job?.running && updateJobs.has(job.kind));
}

const versionJobs = new Set(["environment-update", "environment-tools", "claude-desktop-update"]);

// The operations started, and followed, in the version section of the settings.
export function isVersionJob(job) {
  return Boolean(job?.running && versionJobs.has(job.kind));
}

export function canRepairShare(status) {
  return Boolean(status?.ready && !status.network_paused && networkState(status).mode === "closed" &&
    status.safety?.report?.checks?.some(check =>
      check.id === "filesystem_boundary" && check.state === "failed" && check.can_repair_share === true));
}

export function networkLabel(network, tr) {
  return network.dnsUnavailable
    ? `${tr("加密 DNS")} · ${tr(network.label)}`
    : tr(network.label);
}

export function canonicalExitPolicy(value = {}) {
  return {
    mode: value.mode || "dynamic",
    scope: value.scope || "country",
    ip: (value.ip || "").trim(),
    country_code: (value.country_code || "").trim().toUpperCase(),
    region: (value.region || "").trim().replace(/\s+/g, " "),
    city: (value.city || "").trim().replace(/\s+/g, " "),
  };
}

export function reportForSharing(report) {
  return {
    policy: report.policy,
    created_at: report.created_at,
    checks: report.checks,
    scope: "采样与运行时策略检查；不代表平台账号资格或完整虚拟化审计",
  };
}

export function isGuestLocalURL(value) {
  if (value === "about:blank") return true;
  try {
    const url = new URL(value);
    return (
      ["http:", "https:"].includes(url.protocol) &&
      ["localhost", "127.0.0.1", "[::1]"].includes(url.hostname)
    );
  } catch {
    return false;
  }
}
