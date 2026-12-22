package io.github.leexeo.cage.mobile;

import android.os.Handler;
import android.os.Looper;
import cagemobile.Client;
import cagemobile.Notifications;
import java.util.HashMap;
import java.util.HashSet;
import java.util.Map;
import java.util.concurrent.Executor;

// The activity and service share one controller on the main thread. Only the
// blocking read runs in a worker. Replacing a connection retires its reader
// before any delayed callbacks can deliver an alert for the previous pairing.
final class TaskMonitor {
    final TaskNotifications alerts;
    private final Executor lifecycle;
    private final Handler main = new Handler(Looper.getMainLooper());
    private final Map<String, Host> hosts = new HashMap<>();
    private String visibleHost;
    private boolean background, running;

    TaskMonitor(TaskNotifications alerts, Executor lifecycle) {
        this.alerts = alerts;
        this.lifecycle = lifecycle;
    }

    void sync(Map<String, Client> clients, String visibleHost) {
        this.visibleHost = visibleHost;
        for (String key : new HashSet<>(hosts.keySet())) {
            if (clients.get(key) != hosts.get(key).client) {
                hosts.remove(key).stop();
                alerts.clear(key, null);
            }
        }
        for (Map.Entry<String, Client> entry : clients.entrySet()) {
            if (!hosts.containsKey(entry.getKey())) hosts.put(entry.getKey(), new Host(entry.getKey(), entry.getValue()));
        }
        update();
    }

    // A task may finish during the Home transition, before onStop runs.
    void pause() { visibleHost = null; }

    void setBackground(boolean background) {
        this.background = background;
        if (background) pause();
    }

    boolean keeping(String key) {
        Host host = hosts.get(key);
        return host != null && !host.unsupported && NotificationMonitorService.owns(this) && alerts.canMonitor();
    }

    boolean hasUnsupportedHost() {
        for (Host host : hosts.values()) if (host.unsupported) return true;
        return false;
    }

    void setEnabled(boolean enabled) {
        // An explicit re-enable can pick up a computer updated in place.
        if (enabled && !alerts.enabled()) {
            for (Host host : hosts.values()) host.unsupported = false;
        }
        alerts.setEnabled(enabled);
        update();
    }

    void update() {
        boolean supported = false;
        for (Host host : hosts.values()) if (!host.unsupported) supported = true;
        if (!supported || !alerts.canMonitor()) {
            NotificationMonitorService.stop(this);
        } else if (running) {
            for (Host host : hosts.values()) host.start();
        } else if (!background) {
            NotificationMonitorService.start(this);
        }
    }

    void started() {
        running = true;
        update();
    }

    void stopped() {
        running = false;
        for (Host host : hosts.values()) {
            host.stop();
            if (background && !host.unsupported) lifecycle.execute(host.client::suspend);
        }
    }

    void close() {
        NotificationMonitorService.stop(this);
        hosts.clear();
    }

    private final class Host {
        final String key;
        final Client client;
        boolean unsupported;
        volatile Notifications reader;
        Thread worker;

        Host(String key, Client client) {
            this.key = key;
            this.client = client;
        }

        void start() {
            if (unsupported || reader != null) return;
            Notifications current = client.notifications();
            reader = current;
            worker = new Thread(() -> poll(current), "task-notifications");
            worker.start();
        }

        void stop() {
            if (reader == null) return;
            reader.close();
            reader = null;
            worker.interrupt();
            worker = null;
        }

        private void poll(Notifications current) {
            long retry = 2000;
            while (reader == current && !Thread.currentThread().isInterrupted()) {
                int status;
                try {
                    status = (int) current.poll((kind, session, result) -> main.post(() -> {
                        if (reader != current) return;
                        // Opening via the launcher leaves the previous alert in the shade.
                        if (key.equals(visibleHost)) alerts.clearSession(key, session);
                        else alerts.post(key, kind, session, result);
                    }));
                } catch (Exception offline) {
                    status = 0;
                }
                if (reader != current) return;
                final int code = status;
                main.post(() -> {
                    if (reader != current) return;
                    // Removing a paired phone can close its transport before
                    // a rejection arrives. Retire old taps on lost contact,
                    // but allow a temporary network outage to recover.
                    if (code != 200) alerts.clear(key, null);
                    if (code == 401 || code == 403 || code == 404) {
                        unsupported = true;
                        stop();
                        if (background) lifecycle.execute(client::suspend);
                    }
                    update();
                });
                if (status == 401 || status == 403 || status == 404) return;
                if (status == 200) {
                    retry = 2000;
                    continue;
                }
                try { Thread.sleep(status == 423 ? 15000 : retry); }
                catch (InterruptedException stopped) { return; }
                retry = Math.min(30000, retry * 2);
            }
        }
    }
}
