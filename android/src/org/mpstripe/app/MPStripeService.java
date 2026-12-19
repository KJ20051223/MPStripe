package org.mpstripe.app;

import android.app.*;
import android.content.Intent;
import android.content.pm.ServiceInfo;
import android.net.*;
import android.os.*;
import java.io.File;
import java.net.HttpURLConnection;
import java.net.URL;

public class MPStripeService extends Service {
    public static final String ACTION_START = "org.mpstripe.app.START";
    public static final String ACTION_STOP  = "org.mpstripe.app.STOP";
    private static final String CH_ID = "mpstripe_fg";
    public static volatile boolean isRunning = false;

    private volatile boolean keepAlive = false;
    private java.lang.Process proc;
    private Thread watchdog;
    private PowerManager.WakeLock wakeLock;
    private ConnectivityManager.NetworkCallback netCb;
    private volatile long lastNetSwitchMs = 0;

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        if (intent != null && ACTION_STOP.equals(intent.getAction())) {
            stopCore();
            stopForeground(true);
            stopSelf();
            return START_NOT_STICKY;
        }
        startFgNotification("MPStripe 多路径聚合运行中");
        startCore();
        return START_STICKY;
    }

    private void startFgNotification(String text) {
        NotificationManager nm = (NotificationManager) getSystemService(NOTIFICATION_SERVICE);
        if (Build.VERSION.SDK_INT >= 26) {
            nm.createNotificationChannel(new NotificationChannel(CH_ID, "MPStripe 多路径保活", NotificationManager.IMPORTANCE_LOW));
        }
        PendingIntent pi = PendingIntent.getActivity(this, 0, new Intent(this, MainActivity.class), PendingIntent.FLAG_IMMUTABLE);
        Notification n = new Notification.Builder(this, CH_ID)
                .setContentTitle("MPStripe 多路径聚合")
                .setContentText(text)
                .setSmallIcon(android.R.drawable.stat_sys_upload_done)
                .setContentIntent(pi)
                .setOngoing(true)
                .build();
        if (Build.VERSION.SDK_INT >= 34) startForeground(1, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC);
        else startForeground(1, n);
    }

    private synchronized void startCore() {
        keepAlive = true;
        if (wakeLock == null) {
            PowerManager pm = (PowerManager) getSystemService(POWER_SERVICE);
            wakeLock = pm.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "MPStripe::CoreLock");
            wakeLock.acquire();
        }
        registerNetworkWatch();
        if (watchdog == null || !watchdog.isAlive()) {
            watchdog = new Thread(this::watchdogLoop, "mpstripe-watchdog");
            watchdog.start();
        }
    }

    private void watchdogLoop() {
        File devNull = new File("/dev/null");
        File cfg = new File(getFilesDir(), "config.json");
        String bin = getApplicationInfo().nativeLibraryDir + "/libmpstripe.so";
        while (keepAlive) {
            try {
                java.lang.Process p;
                synchronized (this) {
                    if (!keepAlive) break;
                    ProcessBuilder pb = new ProcessBuilder(bin, "-silent", "-ui", "127.0.0.1:28080", "-c", cfg.getAbsolutePath());
                    pb.redirectOutput(devNull);
                    pb.redirectError(devNull);
                    p = pb.start();
                    proc = p;
                    isRunning = true;
                }
                p.waitFor();
            } catch (Exception ignored) {
            }
            isRunning = false;
            if (!keepAlive) break;
            try { Thread.sleep(1500); } catch (InterruptedException ignored) {}
        }
    }

    private void registerNetworkWatch() {
        if (netCb != null) return;
        try {
            ConnectivityManager cm = (ConnectivityManager) getSystemService(CONNECTIVITY_SERVICE);
            if (cm == null) return;
            netCb = new ConnectivityManager.NetworkCallback() {
                @Override public void onAvailable(Network network) { triggerReconnect(); }
                @Override public void onLost(Network network) { triggerReconnect(); }
            };
            cm.registerDefaultNetworkCallback(netCb);
        } catch (Exception ignored) {}
    }

    private void triggerReconnect() {
        long now = System.currentTimeMillis();
        if (now - lastNetSwitchMs < 2000) return;
        lastNetSwitchMs = now;
        new Thread(() -> {
            try {
                HttpURLConnection conn = (HttpURLConnection) new URL("http://127.0.0.1:28080/api/reconnect").openConnection();
                conn.setRequestMethod("POST");
                conn.setConnectTimeout(1500);
                conn.setReadTimeout(1500);
                conn.getResponseCode();
                conn.disconnect();
            } catch (Exception ignored) {}
        }).start();
    }

    private synchronized void stopCore() {
        keepAlive = false;
        isRunning = false;
        if (netCb != null) {
            try {
                ConnectivityManager cm = (ConnectivityManager) getSystemService(CONNECTIVITY_SERVICE);
                if (cm != null) cm.unregisterNetworkCallback(netCb);
            } catch (Exception ignored) {}
            netCb = null;
        }
        if (proc != null) { proc.destroy(); proc = null; }
        if (wakeLock != null && wakeLock.isHeld()) { wakeLock.release(); wakeLock = null; }
    }

    @Override public void onDestroy() { stopCore(); super.onDestroy(); }
    @Override public IBinder onBind(Intent intent) { return null; }
}
