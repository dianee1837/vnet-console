package com.dianee.vnet;

import android.app.Activity;
import android.content.Intent;
import android.graphics.Color;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.view.View;
import android.view.Window;
import android.webkit.JavascriptInterface;
import android.webkit.WebChromeClient;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;

public class MainActivity extends Activity {
    private WebView web;
    private LanBridge lanBridge;

    // 供网页调用的原生桥接：扫描局域网成员 / 认领
    private class JsApi {
        @JavascriptInterface
        public String scan() {
            return lanBridge.scan();
        }
        @JavascriptInterface
        public String join(String ip, String signal, String token) {
            return lanBridge.join(ip, signal, token);
        }
    }

    @Override
    protected void onCreate(Bundle b) {
        super.onCreate(b);
        Window w = getWindow();
        int bg = Color.parseColor("#0d1220");
        w.setStatusBarColor(bg);
        w.setNavigationBarColor(bg);
        if (Build.VERSION.SDK_INT >= 30) {
            w.setDecorFitsSystemWindows(true);
        }

        web = new WebView(this);
        web.setBackgroundColor(bg);
        WebSettings s = web.getSettings();
        s.setJavaScriptEnabled(true);
        s.setDomStorageEnabled(true);
        s.setDatabaseEnabled(true);
        s.setAllowFileAccess(true);
        s.setAllowContentAccess(true);
        s.setLoadsImagesAutomatically(true);
        s.setMediaPlaybackRequiresUserGesture(false);
        s.setMixedContentMode(WebSettings.MIXED_CONTENT_ALWAYS_ALLOW);
        s.setTextZoom(100);
        s.setUseWideViewPort(false);
        s.setLoadWithOverviewMode(false);
        if (Build.VERSION.SDK_INT >= 26) {
            s.setSafeBrowsingEnabled(false);
        }

        // 注入局域网扫描桥接
        lanBridge = new LanBridge(this);
        web.addJavascriptInterface(new JsApi(), "VnetLan");

        web.setWebChromeClient(new WebChromeClient());
        web.setWebViewClient(new WebViewClient() {
            @Override
            public void onPageFinished(WebView v, String url) {
                // 告诉网页这是软件外壳 + 安卓平台，并挂上 bridge
                v.evaluateJavascript(
                    "(function(){window.__SHELL__=window.__SHELL__||{};window.__SHELL__.app=true;"
                    + "window.__SHELL__.platform='android';window.__SHELL__.bridge={"
                    + "scan:function(){return JSON.parse(VnetLan.scan());},"
                    + "join:function(ip,s,t){return JSON.parse(VnetLan.join(ip,s,t));}"
                    + "};document.documentElement.setAttribute('data-plat','android');})();", null);
            }
            @Override
            public boolean shouldOverrideUrlLoading(WebView v, String url) {
                if (url == null) return false;
                if (url.startsWith("file://") || url.startsWith("about:")) return false;
                try {
                    startActivity(new Intent(Intent.ACTION_VIEW, Uri.parse(url)));
                } catch (Exception ignored) {
                }
                return true;
            }
        });

        setContentView(web);
        web.loadUrl("file:///android_asset/index.html");
    }

    @Override
    public void onBackPressed() {
        if (web != null && web.canGoBack()) {
            web.goBack();
        } else {
            super.onBackPressed();
        }
    }

    @Override
    protected void onDestroy() {
        if (web != null) {
            web.destroy();
            web = null;
        }
        super.onDestroy();
    }
}
