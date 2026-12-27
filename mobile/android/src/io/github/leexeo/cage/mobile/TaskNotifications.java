package io.github.leexeo.cage.mobile;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import java.util.UUID;

// Called only on the main thread. The system notification and its Intent carry
// no project, computer, prompt, tool input or pairing credentials.
final class TaskNotifications {
    static final String STATUS = "task_monitor";
    static final String COMPLETION = "turn_completed";
    static final String APPROVAL = "approval_requested";
    static final String LIVE = "live_status";
    private static final String TOKEN = "task_notification_token";
    private static final int BASE = 6201;
    private static final int SLOTS = 16;

    final Context context;
    private final NotificationManager manager;
    private final SharedPreferences settings, routes;

    TaskNotifications(Context context) {
        this.context = context.getApplicationContext();
        manager = this.context.getSystemService(NotificationManager.class);
        settings = this.context.getSharedPreferences("task-notifications", Context.MODE_PRIVATE);
        routes = this.context.getSharedPreferences("task-notification-links", Context.MODE_PRIVATE);
    }

    boolean enabled() { return settings.getBoolean("enabled", false); }
    boolean selected(String kind) {
        return (COMPLETION.equals(kind) || APPROVAL.equals(kind)) && settings.getBoolean(kind, true);
    }

    boolean live() { return settings.getBoolean(LIVE, true); }
    void setLive(boolean enabled) { settings.edit().putBoolean(LIVE, enabled).apply(); }

    void setEnabled(boolean enabled) {
        if (enabled) ensureChannels();
        settings.edit().putBoolean("enabled", enabled).apply();
        if (!enabled) clear(null, null);
    }

    void select(String kind, boolean enabled) {
        settings.edit().putBoolean(kind, enabled).apply();
        if (!enabled) clear(null, kind);
    }

    void ensureChannels() {
        NotificationChannel status = new NotificationChannel(STATUS,
            context.getString(R.string.notif_channel_status), NotificationManager.IMPORTANCE_LOW);
        status.setShowBadge(false);
        status.setSound(null, null);
        manager.createNotificationChannel(status);
        // Apart from the plain service entry, which many users turn down.
        NotificationChannel live = new NotificationChannel(LIVE,
            context.getString(R.string.notif_channel_live), NotificationManager.IMPORTANCE_DEFAULT);
        live.setShowBadge(false);
        live.setSound(null, null);
        live.enableVibration(false);
        manager.createNotificationChannel(live);
        manager.createNotificationChannel(new NotificationChannel(COMPLETION,
            context.getString(R.string.notif_channel_completed), NotificationManager.IMPORTANCE_DEFAULT));
        manager.createNotificationChannel(new NotificationChannel(APPROVAL,
            context.getString(R.string.notif_channel_approval), NotificationManager.IMPORTANCE_HIGH));
    }

    private boolean allowed(String kind) {
        if (!selected(kind)) return false;
        NotificationChannel channel = manager.getNotificationChannel(kind);
        return channel != null && channel.getImportance() != NotificationManager.IMPORTANCE_NONE;
    }

    boolean canMonitor() {
        return enabled() && manager.areNotificationsEnabled() && (allowed(COMPLETION) || allowed(APPROVAL) || live());
    }

    // The exported launcher accepts only a one-use, randomly generated lookup
    // key. Bind that key to one paired computer, even after process recreation.
    static final class Target {
        final String relay, pin, session, kind, token;
        Target(String relay, String pin, String session, String kind, String token) {
            this.relay = relay;
            this.pin = pin;
            this.session = session;
            this.kind = kind;
            this.token = token;
        }
        String hostKey() { return relay + "\n" + pin; }
    }

    private Target target(int slot) { return target(Integer.toString(slot)); }

    private Target target(String slot) {
        String[] parts = routes.getString(slot, "").split("\n", -1);
        if (parts.length != 5) return null;
        return new Target(parts[0], parts[1], parts[2], parts[3], parts[4]);
    }

    Target consume(Intent intent) {
        if (intent == null) return null;
        String token = intent.getStringExtra(TOKEN);
        if (token == null) return null;
        intent.removeExtra(TOKEN);
        Target live = target("live");
        if (live != null && live.token.equals(token)) return enabled() ? live : null;
        for (int slot = 0; slot < SLOTS; slot++) {
            Target item = target(slot);
            if (item == null || !item.token.equals(token)) continue;
            remove(slot);
            return enabled() && allowed(item.kind) ? item : null;
        }
        return null;
    }

    private void remove(int slot) {
        routes.edit().remove(Integer.toString(slot)).apply();
        manager.cancel(BASE + slot);
    }

    void clear(String hostKey, String kind) {
        for (int slot = 0; slot < SLOTS; slot++) {
            Target item = target(slot);
            if (item != null && (hostKey == null || hostKey.equals(item.hostKey())) &&
                    (kind == null || kind.equals(item.kind))) remove(slot);
        }
    }

    private int sessionSlot(String hostKey, String session) {
        for (int i = 0; i < SLOTS; i++) {
            Target existing = target(i);
            if (existing != null && existing.hostKey().equals(hostKey) && existing.session.equals(session)) return i;
        }
        return -1;
    }

    void clearSession(String hostKey, String session) {
        int slot = sessionSlot(hostKey, session);
        if (slot >= 0) remove(slot);
    }

    // The tap target of the ongoing status, bound to one computer and session
    // like any alert. It has its own slot and survives repeated taps.
    PendingIntent openLive(String hostKey, String session) {
        String value = hostKey + "\n" + session + "\n" + LIVE + "\n";
        String saved = routes.getString("live", "");
        if (!saved.startsWith(value)) {
            saved = value + UUID.randomUUID();
            routes.edit().putString("live", saved).apply();
        }
        Intent open = new Intent(context, MainActivity.class)
            .addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP | Intent.FLAG_ACTIVITY_CLEAR_TOP)
            .putExtra(TOKEN, saved.substring(saved.lastIndexOf('\n') + 1));
        return PendingIntent.getActivity(context, BASE - 2, open, PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);
    }

    void post(String hostKey, String kind, String session, String status) {
        // A completed task no longer needs approval, even when the user
        // receives only approval alerts. Leave other sessions alone.
        if (!canMonitor() || !allowed(kind)) {
            clearSession(hostKey, session);
            return;
        }
        int slot = sessionSlot(hostKey, session);
        SharedPreferences.Editor edit = routes.edit();
        if (slot < 0) {
            slot = routes.getInt("next", 0);
            edit.putInt("next", (slot + 1) % SLOTS);
        }
        String token = UUID.randomUUID().toString();
        edit.putString(Integer.toString(slot), hostKey + "\n" + session + "\n" + kind + "\n" + token).apply();
        Intent open = new Intent(context, MainActivity.class)
            .addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP | Intent.FLAG_ACTIVITY_CLEAR_TOP)
            .putExtra(TOKEN, token);
        PendingIntent tap = PendingIntent.getActivity(context, BASE + slot, open,
            PendingIntent.FLAG_CANCEL_CURRENT | PendingIntent.FLAG_ONE_SHOT | PendingIntent.FLAG_IMMUTABLE);
        int title = APPROVAL.equals(kind) ? R.string.notif_approval_title :
            "failed".equals(status) ? R.string.notif_turn_failed_title : R.string.notif_turn_completed_title;
        Notification alert = new Notification.Builder(context, kind)
            .setSmallIcon(R.drawable.cage_notification)
            .setContentTitle(context.getString(title))
            .setContentText(context.getString(R.string.notif_open_session))
            .setCategory(Notification.CATEGORY_STATUS)
            .setVisibility(Notification.VISIBILITY_PRIVATE)
            .setAutoCancel(true)
            .setContentIntent(tap).build();
        try { manager.notify(BASE + slot, alert); }
        catch (SecurityException revoked) { remove(slot); }
    }
}
