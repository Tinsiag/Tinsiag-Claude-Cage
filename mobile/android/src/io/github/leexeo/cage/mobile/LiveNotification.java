package io.github.leexeo.cage.mobile;

import android.app.Notification;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Context;
import android.content.Intent;
import android.os.Build;
import java.util.ArrayList;
import java.util.List;
import org.json.JSONArray;
import org.json.JSONObject;

// Draws the running task into the service's ongoing notification. On Android
// 16 it asks to be a Live Update: a chip in the status bar, which ColorOS
// shows as its fluid cloud. Older systems show an ordinary notification.
final class LiveNotification {
    static final String APPROVE = "task-approve", DENY = "task-deny", END = "task-stop", TOKEN = "task_action";

    private LiveNotification() {}

    static List<LiveTasks.Task> parse(String host, String json) {
        List<LiveTasks.Task> tasks = new ArrayList<>();
        try {
            JSONArray list = new JSONArray(json);
            for (int i = 0; i < list.length() && i < 50; i++) {
                JSONObject item = list.getJSONObject(i);
                LiveTasks.Task task = new LiveTasks.Task();
                task.host = host;
                task.session = item.getString("session_id");
                task.status = item.getString("status");
                task.title = item.optString("title");
                task.tool = item.optString("tool");
                task.detail = item.optString("detail");
                task.started = item.optLong("started_ms");
                task.turn = item.optString("turn_id");
                task.desktop = item.optBoolean("desktop");
                JSONObject approval = item.optJSONObject("approval");
                if (approval != null) {
                    task.approval = approval.optString("id");
                    task.approvalTool = approval.optString("tool");
                    task.approvalDetail = approval.optString("detail");
                    task.complete = approval.optBoolean("complete");
                }
                tasks.add(task);
            }
        } catch (org.json.JSONException invalid) { return new ArrayList<>(); }
        return tasks;
    }

    static boolean promotable(Context context) {
        return Build.VERSION.SDK_INT >= 36 && context.getSystemService(NotificationManager.class).canPostPromotedNotifications();
    }

    private static String status(Context context, LiveTasks.Task task) {
        return context.getString(LiveTasks.APPROVAL.equals(task.status) ? R.string.live_approval
            : LiveTasks.DONE.equals(task.status) ? R.string.live_done : R.string.live_running);
    }

    private static String step(Context context, LiveTasks.Task task) {
        int label;
        switch (task.tool) {
            case "": return context.getString(R.string.live_thinking);
            case "Edit": case "Write": case "MultiEdit": case "NotebookEdit": label = R.string.live_step_edit; break;
            case "Read": case "NotebookRead": label = R.string.live_step_read; break;
            case "Bash": case "PowerShell": label = R.string.live_step_command; break;
            case "Grep": case "Glob": label = R.string.live_step_search; break;
            case "WebFetch": case "WebSearch": label = R.string.live_step_web; break;
            case "Task": case "Agent": label = R.string.live_step_agent; break;
            default: label = R.string.live_step_tool;
        }
        return (context.getString(label) + " " + task.detail).trim();
    }

    private static Notification.Action action(Service service, int label, String name, String token, int code) {
        Intent intent = new Intent(service, NotificationMonitorService.class).setAction(name).putExtra(TOKEN, token);
        Notification.Action.Builder action = new Notification.Action.Builder(null, service.getString(label),
            PendingIntent.getService(service, code, intent, PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE));
        if (Build.VERSION.SDK_INT >= 31) action.setAuthenticationRequired(true);
        return action.build();
    }

    static Notification build(Service service, LiveTasks tasks, LiveTasks.Task task, PendingIntent open, int id) {
        String status = status(service, task), token = tasks.token(task);
        boolean approval = LiveTasks.APPROVAL.equals(task.status), running = LiveTasks.RUNNING.equals(task.status);
        String text = running ? step(service, task) : status;
        if (approval && !task.approvalTool.isEmpty())
            text = task.approvalTool + (task.approvalDetail.isEmpty() ? "" : ": " + task.approvalDetail);
        if (tasks.sending(task)) text = service.getString(R.string.live_sending);
        else if (tasks.failed(task)) text = service.getString(R.string.live_failed);
        // The lock screen names neither the session nor what it does.
        Notification.Builder locked = new Notification.Builder(service, TaskNotifications.LIVE)
            .setSmallIcon(R.drawable.cage_notification).setContentTitle(status);
        Notification.Builder builder = new Notification.Builder(service, TaskNotifications.LIVE)
            .setSmallIcon(R.drawable.cage_notification)
            .setContentTitle(task.title.isEmpty() ? status : task.title)
            .setContentText(text)
            .setSubText(tasks.count() > 1 ? service.getString(R.string.live_count, status, tasks.count()) : status)
            .setCategory(Notification.CATEGORY_PROGRESS)
            .setVisibility(Notification.VISIBILITY_PRIVATE)
            .setPublicVersion(locked.build())
            .setOnlyAlertOnce(true)
            .setOngoing(true)
            .setContentIntent(open);
        if (approval) builder.setStyle(new Notification.BigTextStyle().bigText(text));
        if (running && task.started > 0) builder.setWhen(task.started).setShowWhen(true).setUsesChronometer(true);
        else builder.setShowWhen(false);
        if (Build.VERSION.SDK_INT >= 36) {
            // The key instead of the setter: Android 16's first release lacks it.
            builder.getExtras().putBoolean("android.requestPromotedOngoing", true);
            // While running, the chip shows the elapsed time.
            if (!running) builder.setShortCriticalText(status);
        }
        if (Build.VERSION.SDK_INT >= 31) {
            builder.setForegroundServiceBehavior(Notification.FOREGROUND_SERVICE_IMMEDIATE);
            // Before Android 12 a button also works on a locked phone.
            if (!tasks.sending(task) && !task.desktop) {
                if (task.decidable()) {
                    builder.addAction(action(service, R.string.live_approve, APPROVE, token, id + 1));
                    builder.addAction(action(service, R.string.live_deny, DENY, token, id + 2));
                } else if (running) builder.addAction(action(service, R.string.live_stop, END, token, id + 3));
            }
        }
        builder.addAction(new Notification.Action.Builder(null, service.getString(R.string.live_open), open).build());
        return builder.build();
    }
}
