package org.mpstripe.app;

import android.app.*;
import android.content.Intent;
import android.content.pm.ServiceInfo;
import android.net.*;
import android.net.wifi.WifiManager;
import android.os.*;
import java.io.File;

public class MPStripeService extends Service {
    public static final String ACTION_START = "org.mpstripe.app.START";
    public static final String ACTION_STOP  = "org.mpstripe.app.STOP";
    private static final String CH_ID = "mpstripe_fg";
    public static volatile boolean isRunning = false;

    private PowerManager.WakeLock wakeLock;
    private WifiManager.WifiLock wifiLock;
    private ConnectivityManager.NetworkCallback netCb;
    private volatile Network lastNetwork = null;
    private volatile long lastNetSwitchMs = 0;

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        if (intent != null && ACTION_STOP.equals(intent.getAction())) {
            stopCore();
            stopForeground(true);
            stopSelf();
            return START_NOT_STICKY;
        }
        startFgNotification("MPStripe 同进程多路径聚合保活中");
        startCore();
        return START_STICKY;
    }

    private void startFgNotification(String text) {
        NotificationManager nm = (NotificationManager) getSystemService(NOTIFICATION_SERVICE);
        if (Build.VERSION.SDK_INT >= 26) {
            NotificationChannel ch = new NotificationChannel(CH_ID, "MPStripe 多路径保活", NotificationManager.IMPORTANCE_LOW);
            ch.setShowBadge(false);
            nm.createNotificationChannel(ch);
        }
        PendingIntent pi = PendingIntent.getActivity(this, 0, new Intent(this, MainActivity.class), PendingIntent.FLAG_IMMUTABLE);
        Notification n = new Notification.Builder(this, CH_ID)
                .setContentTitle("MPStripe 多路径聚合")
                .setContentText(text)
                .setSmallIcon(android.R.drawable.stat_sys_upload_done)
                .setContentIntent(pi)
                .setOngoing(true)
                .build();
        if (Build.VERSION.SDK_INT >= 34) {
            startForeground(1, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE);
        } else {
            startForeground(1, n);
        }
    }

    private synchronized void startCore() {
        if (wakeLock == null) {
            PowerManager pm = (PowerManager) getSystemService(POWER_SERVICE);
            if (pm != null) {
                wakeLock = pm.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "MPStripe::CoreLock");
                wakeLock.acquire();
            }
        }
        if (wifiLock == null) {
            WifiManager wm = (WifiManager) getApplicationContext().getSystemService(WIFI_SERVICE);
            if (wm != null) {
                int mode = Build.VERSION.SDK_INT >= 29
                        ? WifiManager.WIFI_MODE_FULL_LOW_LATENCY
                        : WifiManager.WIFI_MODE_FULL_HIGH_PERF;
                wifiLock = wm.createWifiLock(mode, "MPStripe::WifiLock");
                wifiLock.acquire();
            }
        }
        if (!isRunning) {
            File cfg = new File(getFilesDir(), "config.json");
            String err = NativeCore.start("127.0.0.1:28080", cfg.getAbsolutePath());
            isRunning = (err == null || err.isEmpty());
        }
        registerNetworkWatch();
    }

    private void registerNetworkWatch() {
        if (netCb != null) return;
        try {
            ConnectivityManager cm = (ConnectivityManager) getSystemService(CONNECTIVITY_SERVICE);
            if (cm == null) return;
            netCb = new ConnectivityManager.NetworkCallback() {
                @Override public void onAvailable(Network network) {
                    if (network == null) return;
                    if (lastNetwork == null) {
                        lastNetwork = network;
                        return; // initial callback on registration, do NOT drop healthy links
                    }
                    if (!network.equals(lastNetwork)) {
                        lastNetwork = network;
                        triggerReconnect();
                    }
                }
            };
            cm.registerDefaultNetworkCallback(netCb);
        } catch (Exception ignored) {}
    }

    private void triggerReconnect() {
        long now = System.currentTimeMillis();
        if (now - lastNetSwitchMs < 1500) return;
        lastNetSwitchMs = now;
        if (isRunning) {
            new Thread(NativeCore::reconnect).start();
        }
    }

    private synchronized void stopCore() {
        isRunning = false;
        if (netCb != null) {
            try {
                ConnectivityManager cm = (ConnectivityManager) getSystemService(CONNECTIVITY_SERVICE);
                if (cm != null) cm.unregisterNetworkCallback(netCb);
            } catch (Exception ignored) {}
            netCb = null;
        }
        try { NativeCore.stop(); } catch (Throwable ignored) {}
        if (wifiLock != null && wifiLock.isHeld()) { wifiLock.release(); wifiLock = null; }
        if (wakeLock != null && wakeLock.isHeld()) { wakeLock.release(); wakeLock = null; }
    }

    @Override public void onDestroy() { stopCore(); super.onDestroy(); }
    @Override public IBinder onBind(Intent intent) { return null; }
}
