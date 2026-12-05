// SPDX-License-Identifier: Unlicense OR MIT

package org.gioui;

import android.app.Activity;
import android.os.Bundle;
import android.os.Handler;
import android.content.Intent;
import android.content.res.Configuration;
import android.view.ViewGroup;
import android.view.View;
import android.view.ViewGroup;
import android.widget.FrameLayout;

public final class GioActivity extends Activity {
	private GioView view;
	public FrameLayout layer;
	// mpv-android: Go grava mpvreq.txt com a url do canal — este poller
	// dispara o VIEW intent p/ is.xyz.mpv/.MPVActivity. mpv.avail diz ao
	// Go se o app está instalado (re-checa a cada ~20s).
	private Thread mpvPoller;
	private volatile long lastMpvMtime;
	private volatile long lastWebMtime;
	private int mpvPollCount;
	private volatile boolean mpvAvail;

	private void mpvLoop() {
		java.io.File dir = Gio.dataDir(GioActivity.this);
		while (true) {
			try {
				if (++mpvPollCount % 40 == 1) {
					boolean ok = false;
					try {
						getPackageManager().getPackageInfo("is.xyz.mpv", 0);
						ok = true;
					} catch (Throwable ignored) {}
					if (ok != mpvAvail) {
						mpvAvail = ok;
						java.nio.file.Files.write(
							new java.io.File(dir, "mpv.avail").toPath(),
							(ok ? "1" : "0").getBytes("UTF-8"));
					}
				}
				java.io.File mr = new java.io.File(dir, "mpvreq.txt");
				if (mr.exists() && mr.lastModified() != lastMpvMtime) {
					lastMpvMtime = mr.lastModified();
					String url = new String(java.nio.file.Files.readAllBytes(
						mr.toPath()), "UTF-8").trim();
					if (!url.isEmpty() && mpvAvail) {
						final String u = url;
						runOnUiThread(new Runnable() { @Override public void run() {
							try {
								Intent mi = new Intent(Intent.ACTION_VIEW);
								mi.setDataAndType(android.net.Uri.parse(u), "video/*");
								mi.setClassName("is.xyz.mpv", "is.xyz.mpv.MPVActivity");
								mi.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
								startActivity(mi);
							} catch (Throwable ignored) {}
						}});
					}
				}
				java.io.File wr = new java.io.File(dir, "webview.req");
				if (wr.exists() && wr.lastModified() != lastWebMtime) {
					lastWebMtime = wr.lastModified();
					String wurl = new String(java.nio.file.Files.readAllBytes(
						wr.toPath()), "UTF-8").trim();
					if (!wurl.isEmpty()) {
						final String wu = wurl;
						runOnUiThread(new Runnable() { @Override public void run() {
							try {
								Intent wi = new Intent(GioActivity.this, WebActivity.class);
								wi.putExtra("url", wu);
								startActivity(wi);
							} catch (Throwable ignored) {}
						}});
					}
				}
			} catch (Throwable ignored) {}
			try { Thread.sleep(500); } catch (InterruptedException e) { return; }
		}
	}

	@Override public void onCreate(Bundle state) {
            super.onCreate(state);

            layer = new FrameLayout(this);
            view = new GioView(this);

            view.setLayoutParams(new FrameLayout.LayoutParams(
                FrameLayout.LayoutParams.MATCH_PARENT,
                FrameLayout.LayoutParams.MATCH_PARENT
            ));
            view.setFocusable(true);
            view.setFocusableInTouchMode(true);

            layer.addView(view);
            setContentView(layer);
            onNewIntent(this.getIntent());
            if (mpvPoller == null) {
                mpvPoller = new Thread(new Runnable() { @Override public void run() { mpvLoop(); } });
                mpvPoller.start();
            }
	}

	@Override public void onDestroy() {
		if (mpvPoller != null) mpvPoller.interrupt();
		// app fechado (swipe away / finish): o overlay não pode ficar
		// zumbi — remove as flags e o poller do OverlayService faz
		// fade-out + stopSelf
		try {
			java.io.File d = Gio.dataDir(this);
			new java.io.File(d, "ovl.flag").delete();
			new java.io.File(d, "ovl.full").delete();
			new java.io.File(d, "appfg.flag").delete();
		} catch (Throwable ignored) {}
		view.destroy();
		super.onDestroy();
	}

	@Override public void onStart() {
		super.onStart();
		view.start();
	}

	@Override public void onStop() {
		view.stop();
		super.onStop();
	}

	@Override public void onPause() {
        super.onPause();
        view.pause();
	}

	@Override public void onResume() {
        super.onResume();
        view.resume();
	}

	@Override public void onConfigurationChanged(Configuration c) {
		super.onConfigurationChanged(c);
		view.configurationChanged();
	}

	@Override public void onLowMemory() {
		super.onLowMemory();
		GioView.onLowMemory();
	}

	@Override public void onBackPressed() {
		if (!view.backPressed())
			super.onBackPressed();
	}

	@Override protected void onNewIntent(Intent intent) {
		super.onNewIntent(intent);
		view.onIntentEvent(intent);
	}
}
