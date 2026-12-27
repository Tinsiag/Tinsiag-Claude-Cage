// How far an operation has come, as a percentage, or null when nothing says
// so. An amount the page counts itself comes first. The controller places its
// jobs from the usual time of their parts; while it installs the environment,
// only the file being downloaded has a known size.
export function progressPercent({ job, done, total } = {}) {
  if (total > 0) return Math.min(100, Math.max(0, done / total * 100));
  const setup = job?.setup_progress;
  if (setup) return setup.total > 0 && setup.received <= setup.total ? setup.received / setup.total * 100 : null;
  return job?.percent > 0 ? Math.min(99, job.percent) : null;
}

// Jobs of the Claude Desktop pages, whose bar moves between two reads of the
// status. The same job must not show two different positions.
export function hasDesktopSteps(job) {
  return Boolean(job?.kind?.startsWith("claude-desktop-") || job?.kind === "desktop-instance-start");
}

// The percentage in the name of a phase, such as cloud_upload_40.
export function phasePercent(phase = "") {
  const match = /_(?:download|upload)_(\d{1,3})$/.exec(phase);
  return match ? Math.min(100, Number(match[1])) : null;
}
