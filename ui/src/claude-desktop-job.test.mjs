import test from "node:test";
import assert from "node:assert/strict";
import { adoptRunningJob, advanceProgress, progressJob, resolveTrackedJob, submittedJob } from "./claude-desktop-job.mjs";

test("a fast install followed by a fast failing start still shows the start error", () => {
  // Install A is observed and completes; run("start") creates B before the
  // status feed moves off A. seenJob must be reset so B is not discarded.
  let jobID = "A";
  let seenJob = false;

  let next = resolveTrackedJob(jobID, { id: "A", running: true, kind: "claude-desktop-install" }, seenJob);
  seenJob = next.seenJob;
  assert.equal(next.action, "wait");

  next = resolveTrackedJob(jobID, { id: "A", running: false, kind: "claude-desktop-install" }, seenJob);
  seenJob = next.seenJob;
  assert.equal(next.action, "start");
  assert.equal(next.seenJob, false, "starting a new job must reset seenJob");

  // run("start") recorded B while status still shows completed A.
  jobID = "B";
  seenJob = false;
  next = resolveTrackedJob(jobID, { id: "A", running: false, kind: "claude-desktop-install" }, seenJob);
  assert.equal(next.action, "none", "a fresh job must survive a stale status job");
  assert.equal(next.jobID, "B");

  // B fails before the next poll observes it running.
  next = resolveTrackedJob(jobID, { id: "B", running: false, kind: "claude-desktop-start", error: "启动失败" }, seenJob);
  assert.equal(next.action, "error");
  assert.equal(next.error, "启动失败");
  assert.equal(next.jobID, "");
});

test("an observed job replaced by another job releases busy", () => {
  const next = resolveTrackedJob("A", { id: "C", running: true, kind: "other" }, true);
  assert.equal(next.jobID, "");
  assert.equal(next.action, "refresh");
  assert.equal(next.seenJob, false);
});

test("a running job started between polls is adopted with a clean seen flag", () => {
  const adopted = adoptRunningJob("A", { id: "B", running: true, kind: "claude-desktop-start" });
  assert.equal(adopted, "B");
  assert.equal(adoptRunningJob("B", { id: "B", running: true, kind: "claude-desktop-start" }), "B");
  assert.equal(adoptRunningJob("B", null), "B");
});

test("the bar follows APT's percentages and never moves back within a job", () => {
  const at = (previous, step, now, running = true) => advanceProgress(previous, { id: "A", kind: "claude-desktop-update", running, step }, now);
  let state = advanceProgress(null, submittedJob, 0);
  state = at(state, undefined, 100);
  assert.ok(state.percent < 3);
  state = at(state, { name: "dependencies-install", percent: 100 }, 200);
  assert.equal(state.percent, 20);
  state = at(state, { name: "source", percent: 0 }, 300);
  assert.equal(state.percent, 20);
  state = at(state, { name: "source", percent: 0 }, 60_000);
  assert.ok(state.percent > 24 && state.percent < 25);
  state = at(state, { name: "download", percent: 50 }, 61_000);
  assert.equal(state.percent, 55);
  // A resumed download counts from the start again.
  state = at(state, { name: "download", percent: 10 }, 62_000);
  assert.equal(state.percent, 55);
  state = at(state, { name: "install", percent: 100 }, 63_000);
  assert.equal(state.percent, 95);
  // An update reopens the windows it closed.
  state = at(state, { name: "components", percent: 0 }, 64_000);
  assert.equal(state.percent, 95);
  state = at(state, { name: "window", percent: 0 }, 65_000);
  assert.equal(state.percent, 95);
  assert.equal(at(state, { name: "window", percent: 0 }, 70_000, false).percent, 100);
});

test("opening approaches the end with time and waits there for the window", () => {
  const job = { id: "A", kind: "claude-desktop-start", running: true, step: { name: "window", percent: 0 } };
  let state = advanceProgress(null, job, 0);
  assert.equal(state.percent, 30);
  let last = state.percent;
  for (const now of [500, 1500, 3500, 60_000, 180_000]) {
    state = advanceProgress(state, job, now);
    assert.ok(state.percent > last && state.percent < 99, `${state.percent}% after ${now} ms`);
    last = state.percent;
  }
  // A failure leaves the bar where it was; the next job starts over.
  assert.equal(advanceProgress(state, { ...job, running: false, error: "失败" }, 180_001).percent, last);
  assert.equal(advanceProgress(state, { ...job, id: "B" }, 180_002).percent, 30);
  // Steps of a newer controller fall back to the job's beginning.
  assert.ok(advanceProgress(null, { ...job, step: { name: "constructor", percent: 0 } }, 0).percent < 3);
});

test("the page shows progress from the click until the finished state is read", () => {
  const old = { id: "A", kind: "claude-desktop-start", running: false };
  const running = { id: "B", kind: "claude-desktop-start", running: true };
  const done = { ...running, running: false };
  assert.equal(progressJob({ job: old, jobID: "" }), null);
  // The finished job of an earlier start must not flash as 100%.
  assert.equal(progressJob({ job: old, jobID: "", submitting: true }), submittedJob);
  assert.equal(progressJob({ job: old, jobID: "B" }), submittedJob);
  assert.equal(progressJob({ job: running, jobID: "B" }), running);
  assert.equal(progressJob({ job: done, jobID: "B" }), done);
  assert.equal(progressJob({ job: done, jobID: "", finishing: true }), done);
  assert.equal(progressJob({ job: done, jobID: "" }), null);
  // Other operations keep the buttons in place.
  assert.equal(progressJob({ job: { id: "C", kind: "safety", running: true }, jobID: "" }), null);
  const account = { id: "D", kind: "desktop-instance-start", running: true };
  assert.equal(progressJob({ job: account, jobID: "" }), null);
  assert.equal(progressJob({ job: account, jobID: "", forAccount: true }), account);
});
