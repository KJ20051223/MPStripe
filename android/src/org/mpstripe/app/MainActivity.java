package org.mpstripe.app;

import android.annotation.SuppressLint;
import android.app.Activity;
import android.content.*;
import android.graphics.Color;
import android.os.*;
import android.webkit.*;

public class MainActivity extends Activity {
    private WebView webView;
    private final Handler handler = new Handler(Looper.getMainLooper());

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
        Intent it = new Intent(this, MPStripeService.class);
        it.setAction(MPStripeService.ACTION_START);
        if (Build.VERSION.SDK_INT >= 26) startForegroundService(it);
        else startService(it);

        webView = new WebView(this);
        webView.setBackgroundColor(Color.parseColor("#0B1120"));
        WebSettings ws = webView.getSettings();
        ws.setJavaScriptEnabled(true);
        ws.setDomStorageEnabled(true);
        webView.addJavascriptInterface(new AndroidBridge(), "AndroidBridge");
        webView.setWebChromeClient(new WebChromeClient());
        webView.setWebViewClient(new WebViewClient());
        setContentView(webView);

        handler.postDelayed(() -> webView.loadUrl("http://127.0.0.1:28080/"), 600);
    }
}
