package org.mpstripe.app;

import android.annotation.SuppressLint;
import android.app.Activity;
import android.content.*;
import android.graphics.Color;
import android.net.Uri;
import android.os.*;
import android.provider.Settings;
import android.webkit.*;

public class MainActivity extends Activity {
    private WebView webView;
    private final Handler handler = new Handler(Looper.getMainLooper());
    private boolean askedBattery = false;

    private class AndroidBridge {
        @JavascriptInterface
        public void copyText(String text) {
            ClipboardManager cm = (ClipboardManager) getSystemService(CLIPBOARD_SERVICE);
            if (cm != null) cm.setPrimaryClip(ClipData.newPlainText("mpstripe", text));
        }

        @JavascriptInterface
        public String readClipboard() {
            ClipboardManager cm = (ClipboardManager) getSystemService(CLIPBOARD_SERVICE);
            if (cm != null && cm.hasPrimaryClip() && cm.getPrimaryClip().getItemCount() > 0) {
                CharSequence cs = cm.getPrimaryClip().getItemAt(0).coerceToText(MainActivity.this);
                return cs != null ? cs.toString() : "";
            }
            return "";
        }

        @JavascriptInterface
        public void stopServiceAndExit() {
            Intent it = new Intent(MainActivity.this, MPStripeService.class);
            it.setAction(MPStripeService.ACTION_STOP);
            startService(it);
            finish();
        }
    }

    private void ensureService() {
        Intent it = new Intent(this, MPStripeService.class);
        it.setAction(MPStripeService.ACTION_START);
        if (Build.VERSION.SDK_INT >= 26) startForegroundService(it);
        else startService(it);
    }

    private void requestIgnoreBatteryIfNeeded() {
        if (askedBattery || Build.VERSION.SDK_INT < 23) return;
        askedBattery = true;
        try {
            PowerManager pm = (PowerManager) getSystemService(POWER_SERVICE);
            if (pm != null && !pm.isIgnoringBatteryOptimizations(getPackageName())) {
                Intent intent = new Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS);
                intent.setData(Uri.parse("package:" + getPackageName()));
                startActivity(intent);
            }
        } catch (Exception ignored) {}
    }

    @SuppressLint("SetJavaScriptEnabled")
    @Override
    protected void onCreate(Bundle savedInstanceState) {
        super.onCreate(savedInstanceState);
        if (Build.VERSION.SDK_INT >= 21) {
            getWindow().setStatusBarColor(Color.parseColor("#060A14"));
            getWindow().setNavigationBarColor(Color.parseColor("#060A14"));
        }
        if (Build.VERSION.SDK_INT >= 33) {
            requestPermissions(new String[]{"android.permission.POST_NOTIFICATIONS"}, 100);
        }
        ensureService();
        requestIgnoreBatteryIfNeeded();

        webView = new WebView(this);
        webView.setBackgroundColor(Color.parseColor("#060A14"));
        WebSettings ws = webView.getSettings();
        ws.setJavaScriptEnabled(true);
        ws.setDomStorageEnabled(true);
        webView.addJavascriptInterface(new AndroidBridge(), "AndroidBridge");
        webView.setWebChromeClient(new WebChromeClient());
        webView.setWebViewClient(new WebViewClient() {
            @Override
            public void onReceivedError(WebView view, WebResourceRequest req, WebResourceError err) {
                if (req != null && req.isForMainFrame()) {
                    handler.postDelayed(() -> view.loadUrl("http://127.0.0.1:28080/"), 800);
                }
            }
        });
        setContentView(webView);
        handler.postDelayed(() -> webView.loadUrl("http://127.0.0.1:28080/"), 500);
    }

    @Override
    protected void onResume() {
        super.onResume();
        ensureService();
        if (webView != null) {
            webView.onResume();
            webView.resumeTimers();
        }
    }

    @Override
    protected void onPause() {
        if (webView != null) {
            webView.onPause();
            webView.pauseTimers();
        }
        super.onPause();
    }
}
