// Pure job-state transitions for Claude Desktop. The React component owns the
// refs; keeping the decisions here makes the user-visible busy/error behavior
// testable without a DOM.
export function adoptRunningJob(jobID, statusJob) {
  if (!statusJob?.running || !statusJob.id || statusJob.id === jobID) return jobID;
  return statusJob.id;
}

// Decide what to do when a tracked job is seen again. seenJob records whether
// this component ever observed the tracked job in the status feed.
export function resolveTrackedJob(jobID, statusJob, seenJob) {
  if (!jobID) return { jobID: "", seenJob: false, action: "none" };
  if (statusJob?.id === jobID) {
    if (statusJob.running) return { jobID, seenJob: true, action: "wait" };
    return {
      jobID: "",
      seenJob: false,
      action: statusJob.error
        ? "error"
        : statusJob.kind === "claude-desktop-install"
          ? "start"
          : "refresh",
      error: statusJob.error || "",
    };
  }
  // A different job replaced ours after we observed it. Release the stale
  // id so busy clears; the new job is adopted by adoptRunningJob if it runs.
  if (seenJob && statusJob?.id) {
    return { jobID: "", seenJob: false, action: "refresh" };
  }
  return { jobID, seenJob, action: "none" };
}

// Where each step of a job sits on the progress bar. APT reports how far a
// download or an installation has come. The other steps cannot: they move
// with time, halfway after `usual` milliseconds, and wait before the next one.
const progressSteps = {
  "": { from: 0, to: 3, usual: 5000 },
  "dependencies-download": { from: 3, to: 14 },
  "dependencies-install": { from: 14, to: 20 },
  source: { from: 20, to: 25, usual: 5000 },
  download: { from: 25, to: 85 },
  install: { from: 85, to: 95 },
  components: { from: 0, to: 30, usual: 1000 },
  window: { from: 30, to: 99, usual: 1500 },
};

const closing = { from: 0, to: 99, usual: 1000 };

// Shown from the click until the controller's own job is known.
export const submittedJob = { id: "", running: true, message: "正在准备…" };

// The job whose progress the page shows, or null. finishing is set while the
// page still reads the state that the completed job left behind. An account's
// page also follows the start of that account's own Desktop.
export function progressJob({ job, jobID, submitting, finishing, forAccount }) {
  if (submitting) return submittedJob;
  if (forAccount && job?.running && job.kind === "desktop-instance-start") return job;
  const tracked = Boolean(jobID) && job?.id === jobID;
  if (job?.kind?.startsWith("claude-desktop-") && (job.running || finishing || tracked)) return job;
  return jobID && !tracked ? submittedJob : null;
}

// The bar's next state. It never moves back within a job: a retried download,
// or the reopening after an update, reports earlier positions again.
export function advanceProgress(previous, job, now) {
  const state = previous && (previous.id === job.id || previous.id === submittedJob.id)
    ? previous : { step: "", entered: now, percent: 0 };
  if (!job.running) return { ...state, id: job.id, percent: job.error ? state.percent : 100 };
  const step = Object.hasOwn(progressSteps, job.step?.name ?? "") ? job.step?.name ?? "" : "";
  const entered = step === state.step ? state.entered : now;
  const { from, to, usual } = job.kind === "claude-desktop-stop" ? closing : progressSteps[step];
  const done = usual ? (now - entered) / (now - entered + usual) : job.step.percent / 100;
  return { id: job.id, step, entered, percent: Math.max(state.percent, from + (to - from) * done) };
}
