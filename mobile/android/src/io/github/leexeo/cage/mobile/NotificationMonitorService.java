package io.github.leexeo.cage.mobile;

import android.app.Notification;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Intent;
import android.content.pm.ServiceInfo;
import android.os.Build;
import android.os.IBinder;

// The service belongs to the current set of live, paired connections. It never
// starts from the background or recreates a connection after a process restart.
public final class NotificationMonitorService extends Service {
    private static final String STOP = "stop-notifications";
    private static final int STATUS_ID = 6200;
    private static TaskMonitor owner;
    private static NotificationMonitorService current;
    private TaskMonitor serving;

    // Redraws the ongoing notification after a task changed.
    static void refresh(TaskMonitor monitor) {
        NotificationMonitorService service = current;
        if (service == null || service.serving != monitor || !owns(monitor)) return;
        try { service.getSystemService(NotificationManager.class).notify(STATUS_ID, service.buildNotification()); }
        catch (SecurityException revoked) { /* The user withdrew the permission. */ }
    }

    private Notification buildNotification() {
        LiveTasks.Task task = serving.tasks().shown(System.currentTimeMillis());
        if (task == null) return buildStatusNotification();
        return LiveNotification.build(this, serving.tasks(), task, serving.alerts.openLive(task.host, task.session), STATUS_ID);
    }

    static boolean owns(TaskMonitor monitor) { return owner == monitor; }

    static void start(TaskMonitor monitor) {
        if (owner == monitor) return;
        if (owner != null) stop(owner);
        owner = monitor;
        try {
            monitor.alerts.context.startForegroundService(new Intent(monitor.alerts.context, NotificationMonitorService.class));
        } catch (RuntimeException unavailable) {
            owner = null;
            monitor.stopped();
        }
    }

    static void stop(TaskMonitor monitor) {
        if (!owns(monitor)) return;
        owner = null;
        monitor.stopped();
        monitor.alerts.context.stopService(new Intent(monitor.alerts.context, NotificationMonitorService.class));
    }

    @Override public int onStartCommand(Intent intent, int flags, int startId) {
        TaskMonitor monitor = owner;
        if (monitor == null) {
            stopSelf();
            return START_NOT_STICKY;
        }
        if (intent != null && STOP.equals(intent.getAction())) {
            monitor.setEnabled(false);
            return START_NOT_STICKY;
        }
        String action = intent == null ? null : intent.getAction();
        if (serving == monitor && (LiveNotification.APPROVE.equals(action) || LiveNotification.DENY.equals(action) || LiveNotification.END.equals(action))) {
            monitor.act(action, intent.getStringExtra(LiveNotification.TOKEN));
            return START_NOT_STICKY;
        }
        serving = monitor;
        current = this;
        try {
            Notification status = buildNotification();
            if (Build.VERSION.SDK_INT >= 34) {
                startForeground(STATUS_ID, status, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE);
            } else {
                startForeground(STATUS_ID, status);
            }
            monitor.started();
        } catch (RuntimeException unavailable) {
            stop(monitor);
        }
        return START_NOT_STICKY;
    }

    private Notification buildStatusNotification() {
        int flags = PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE;
        Intent open = new Intent(this, MainActivity.class).addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP | Intent.FLAG_ACTIVITY_CLEAR_TOP);
        Intent stop = new Intent(this, NotificationMonitorService.class).setAction(STOP);
        Notification.Builder builder = new Notification.Builder(this, TaskNotifications.STATUS)
            .setSmallIcon(R.drawable.cage_notification)
            .setContentTitle(getString(R.string.notif_status_title))
            .setContentText(getString(R.string.notif_status_body))
            .setGroup(TaskNotifications.STATUS)
            .setOngoing(true)
            .setContentIntent(PendingIntent.getActivity(this, STATUS_ID, open, flags))
            .addAction(new Notification.Action.Builder(null, getString(R.string.notif_stop_action),
                PendingIntent.getService(this, STATUS_ID, stop, flags)).build());
        if (Build.VERSION.SDK_INT >= 31) builder.setForegroundServiceBehavior(Notification.FOREGROUND_SERVICE_IMMEDIATE);
        return builder.build();
    }

    @Override public void onDestroy() {
        if (current == this) current = null;
        if (serving != null && serving == owner) {
            owner = null;
            serving.stopped();
        }
        super.onDestroy();
    }

    @Override public IBinder onBind(Intent intent) { return null; }
}
