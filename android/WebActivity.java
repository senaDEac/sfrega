package org.gioui;

import android.app.Activity;
import android.os.Bundle;
import android.webkit.WebChromeClient;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;

/**
 * WebActivity: janela de conteúdo web (player IPTV do site) — WebView
 * completo com aceleração de hardware, decode de vídeo do Chromium.
 * O Go dispara via arquivo-sinal "webview.req" (url dentro); o poller
 * da GioActivity abre esta Activity com o extra "url".
 */
public class WebActivity extends Activity {
	private WebView web;

	@Override public void onCreate(Bundle state) {
		super.onCreate(state);
		web = new WebView(this);
		WebSettings s = web.getSettings();
		s.setJavaScriptEnabled(true);
		s.setDomStorageEnabled(true);
		s.setMediaPlaybackRequiresUserGesture(false);
		s.setLoadWithOverviewMode(true);
		s.setUseWideViewPort(true);
		s.setBuiltInZoomControls(true);
		s.setDisplayZoomControls(false);
		web.setWebViewClient(new WebViewClient());
		web.setWebChromeClient(new WebChromeClient());
		setContentView(web);
		String url = getIntent().getStringExtra("url");
		if (url == null || url.isEmpty()) {
			url = "https://iptv.studioiconplace.com/index-on.html";
		}
		web.loadUrl(url);
	}

	@Override public void onBackPressed() {
		if (web != null && web.canGoBack()) {
			web.goBack();
		} else {
			super.onBackPressed();
		}
	}

	@Override protected void onDestroy() {
		if (web != null) {
			web.destroy();
		}
		super.onDestroy();
	}
}
