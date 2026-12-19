package org.mpstripe.app;

import android.app.*;
import android.content.Intent;
import android.content.pm.ServiceInfo;
import android.os.*;
import java.io.File;

public class MPStripeService extends Service {
    public static final String ACTION_START = "org.mpstripe.app.START";
    public static final String ACTION_STOP  = "org.mpstripe.app.STOP";
    private static final String CH_ID = "mpstripe_fg";
    public static volatile boolean isRunning = false;
    private java.lang.Process proc;
    private PowerManager.WakeLock wakeLock;

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        if (intent != null && ACTION_STOP.equals(intent.getAction())) {
            stopCore();
            stopForeground(true);
            stopSelf();
            return START_NOT_STICKY;
        }
        startFgNotification("MPStripe 多路径控制台与保活服务运行中");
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
        if (proc != null && proc.isAlive()) return;
        try {
            File cfg = new File(getFilesDir(), "config.json");
            String bin = getApplicationInfo().nativeLibraryDir + "/libmpstripe.so";
            ProcessBuilder pb = new ProcessBuilder(bin, "-silent", "-ui", "127.0.0.1:28080", "-c", cfg.getAbsolutePath());
            pb.redirectErrorStream(true);
            proc = pb.start();
            isRunning = true;
            PowerManager pm = (PowerManager) getSystemService(POWER_SERVICE);
            wakeLock = pm.newWakeLock(PowerManager.PARTIAL_WAKE_LOCK, "MPStripe::CoreLock");
            wakeLock.acquire();
        } catch (Exception e) {
            isRunning = false;
        }
    }

    private synchronized void stopCore() {
        isRunning = false;
        if (proc != null) { proc.destroy(); proc = null; }
        if (wakeLock != null && wakeLock.isHeld()) { wakeLock.release(); wakeLock = null; }
    }

    @Override public void onDestroy() { stopCore(); super.onDestroy(); }
    @Override public IBinder onBind(Intent intent) { return null; }
}
