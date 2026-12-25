// The jobs that write the whole environment to a file or take one from it.
export const isPackageJob = job => ["environment-export", "environment-import"].includes(job?.kind);

// An import, or going back to what it replaced, exchanges everything this
// page has read so far.
export const replacesEnvironment = job => ["environment-import", "device-reset-restore"].includes(job?.kind);

// Splits "正在写入导出包 · 3.2 / 22.1 GiB" into the step, which stays the same
// for minutes, and how far it is.
export function packageProgress(message = "") {
  const [, step, amount, done, total] = message.match(/^(.+) · (([\d.]+) \/ ([\d.]+) GiB)$/) || [];
  if (!step) return { step: message };
  return Number(total) > 0 ? { step, amount, done: Number(done), total: Number(total) } : { step };
}

export function formatBytes(bytes) {
  if (!bytes || bytes < 1024) return `${bytes || 0} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KiB`;
  if (bytes < 1024 * 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MiB`;
  return `${(bytes / (1024 * 1024 * 1024)).toFixed(2)} GiB`;
}
