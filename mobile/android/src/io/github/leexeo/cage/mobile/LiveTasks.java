package io.github.leexeo.cage.mobile;

import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.UUID;

// What runs on all connected computers, reduced to the one task the ongoing
// notification shows. Plain Java and main thread only. Nothing here is
// written to the phone's storage.
final class LiveTasks {
    static final String RUNNING = "running", APPROVAL = "approval", DONE = "done";
    static final long DONE_MS = 6000;

    static final class Task {
        String host, session, status, title = "", tool = "", detail = "";
        String turn = "", approval = "", approvalTool = "", approvalDetail = "";
        long started;
        boolean complete, desktop;

        boolean decidable() { return APPROVAL.equals(status) && complete && !turn.isEmpty() && !approval.isEmpty(); }
        private String action() { return host + "\n" + session + "\n" + status + "\n" + approval; }
    }

    private final Map<String, List<Task>> hosts = new HashMap<>();
    private List<Task> removed = new ArrayList<>();
    private Task done;
    private long doneUntil;
    // An action button names the task it was drawn for by a random token, so
    // that a late tap cannot decide a request that came after it.
    private String token = "", tokenFor = "";
    private String sending = "", failed = "";

    void set(String host, List<Task> tasks) {
        List<Task> before = hosts.get(host);
        if (before != null) removed = before;
        if (tasks == null || tasks.isEmpty()) hosts.remove(host);
        else hosts.put(host, tasks);
    }

    void clear() {
        hosts.clear();
        removed = new ArrayList<>();
        done = null;
        token = tokenFor = sending = failed = "";
    }

    void finished(String host, String session, long now) {
        // The computer reports the end of the turn just after its last state.
        List<Task> known = new ArrayList<>(removed);
        if (hosts.containsKey(host)) known.addAll(hosts.get(host));
        Task ended = null;
        for (Task task : known) if (task.host.equals(host) && task.session.equals(session)) ended = task;
        done = new Task();
        done.host = host;
        done.session = session;
        done.status = DONE;
        done.title = ended == null ? "" : ended.title;
        doneUntil = now + DONE_MS;
    }

    int count() {
        int count = 0;
        for (List<Task> tasks : hosts.values()) count += tasks.size();
        return count;
    }

    // An approval comes first, then a turn that just ended, then the task
    // started last.
    Task shown(long now) {
        Task first = null;
        for (List<Task> tasks : hosts.values()) for (Task task : tasks) {
            boolean waits = APPROVAL.equals(task.status);
            if (first == null || waits != APPROVAL.equals(first.status) ? first == null || waits : task.started > first.started) first = task;
        }
        if (done != null && now >= doneUntil) done = null;
        return done != null && (first == null || !APPROVAL.equals(first.status)) ? done : first;
    }

    String token(Task task) {
        if (!task.action().equals(tokenFor)) {
            tokenFor = task.action();
            token = UUID.randomUUID().toString();
            sending = failed = "";
        }
        return token;
    }

    // Returns the task a button belongs to, once.
    Task take(String tapped, long now) {
        Task task = shown(now);
        if (task == null || tapped == null || !tapped.equals(token(task)) || tapped.equals(sending)) return null;
        sending = tapped;
        failed = "";
        return task;
    }

    void answered(String tapped, boolean accepted) {
        if (!tapped.equals(sending)) return;
        // Keep the buttons away until the computer reports the next state.
        if (!accepted) { sending = ""; failed = tapped; }
    }

    // Changes whenever the notification would look different.
    String describe(Task task) {
        return task == null ? "" : String.join("\n", task.action(), task.title, task.tool, task.detail, task.turn, task.approvalTool,
            task.approvalDetail, Long.toString(task.started), Integer.toString(count()), token(task), sending, failed);
    }

    boolean sending(Task task) { return token(task).equals(sending); }
    boolean failed(Task task) { return token(task).equals(failed); }
}
