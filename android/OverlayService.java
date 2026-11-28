package org.gioui;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Context;
import android.content.Intent;
import android.graphics.PixelFormat;
import android.os.Build;
import android.os.Handler;
import android.os.HandlerThread;
import android.os.IBinder;
import android.os.Looper;
import android.provider.Settings;
import android.view.Gravity;
import android.view.MotionEvent;
import android.view.View;
import android.view.WindowManager;

import java.io.File;

/**
 * OverlayService hospeda um segundo GioView como janela TYPE_APPLICATION_OVERLAY.
 * O lado Go sinaliza pelo arquivo "ovl.flag" no filesDir: existe => overlay
 * visível; removido => este serviço remove a view e morre.
 */
public class OverlayService extends Service {
	private static final String FLAG = "ovl.flag";
	private static final String FULL = "ovl.full";
	private static final int DRAG_PX = 30;

	private WindowManager wm;
	private GioView view;
	private WindowManager.LayoutParams params;
	private Handler poller;
	private boolean starting;
	// main.ready precisa ser DESTE processo: um arquivo velho de run
	// anterior não pode liberar a criação da view (race do rendezvous)
	private static final long PROC_START_WALL = System.currentTimeMillis()
		- (android.os.SystemClock.elapsedRealtime() - android.os.Process.getStartElapsedRealtime());

	public static boolean canOverlay(Context c) {
		return Build.VERSION.SDK_INT < 23 || Settings.canDrawOverlays(c);
	}

	private static boolean permAsked;

	/** Chamado pela GioActivity: inicia o serviço se a flag existir e a permissão estiver ok. */
	public static void maybeStart(Context c) {
		boolean flag = new File(c.getFilesDir(), FLAG).exists();
		if (!flag) {
			permAsked = false;
			return;
		}
		if (!canOverlay(c)) {
			// permissão "exibir sobre outros apps" ausente: abre a tela de
			// configuração uma vez por pedido de overlay
			if (!permAsked) {
				permAsked = true;
				Intent i = new Intent(Settings.ACTION_MANAGE_OVERLAY_PERMISSION,
					android.net.Uri.parse("package:" + c.getPackageName()));
				i.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
				try { c.startActivity(i); } catch (Throwable ignored) {}
			}
			return;
		}
		permAsked = false;
		Intent i = new Intent(c, OverlayService.class);
		if (Build.VERSION.SDK_INT >= 26) {
			c.startForegroundService(i);
		} else {
			c.startService(i);
		}
	}

	@Override public int onStartCommand(Intent intent, int flags, int startId) {
		if (!canOverlay(this)) {
			stopSelf();
			return START_NOT_STICKY;
		}
		if (view != null || starting) {
			return START_STICKY;
		}
		starting = true;
		startForeground(1, buildNotif());
		// new GioView() bloqueia no rendezvous do Go até a janela ser pedida —
		// fora da main thread para não dar ANR. E só criamos a view depois
		// que o Go gravar main.ready (winMain já pareado): o rendezvous é
		// FIFO sem identidade — uma view prematura podia roubar o pareamento
		// do winMain e trocar janela↔superfície.
		HandlerThread ht = new HandlerThread("ovl-view");
		ht.start();
		final Handler h = new Handler(ht.getLooper());
		h.post(new Runnable() {
			int tries;
			@Override public void run() {
				File ready = new File(getFilesDir(), "main.ready");
				if ((ready.exists() && ready.lastModified() > PROC_START_WALL) || ++tries > 80) {
					setupView();
				} else {
					h.postDelayed(this, 250);
				}
			}
		});
		startPoller();
		return START_STICKY;
	}

	private void setupView() {
		try {
			wm = (WindowManager) getSystemService(WINDOW_SERVICE);
			view = new GioView(this);
			android.util.DisplayMetrics dm = getResources().getDisplayMetrics();
			int w = (int) (dm.widthPixels * 0.92f);
			int h = heightFor(w);
			int type = Build.VERSION.SDK_INT >= 26
				? WindowManager.LayoutParams.TYPE_APPLICATION_OVERLAY
				: WindowManager.LayoutParams.TYPE_PHONE;
			params = new WindowManager.LayoutParams(w, h, type,
				WindowManager.LayoutParams.FLAG_NOT_TOUCH_MODAL,
				PixelFormat.TRANSLUCENT);
			params.gravity = Gravity.TOP | Gravity.CENTER_HORIZONTAL;
			params.y = 140;
			wm.addView(view, params);
			// equivalente a onStart/onResume da Activity: sem isso o Go nunca
			// recebe FrameEvents (w.started/w.visible ficam falsos)
			view.start();
			view.resume();
			view.setOnTouchListener(new View.OnTouchListener() {
				private float downX, downY;
				private int startX, startY;
				private boolean dragging;
				private long downAt;
				private float upX, upY;
				private long lastTapAt;
				private float lastTapX, lastTapY;
				@Override public boolean onTouch(View v, MotionEvent ev) {
					switch (ev.getAction()) {
					case MotionEvent.ACTION_DOWN:
						if (ev.getY() > DRAG_PX) return false;
						downX = ev.getRawX(); downY = ev.getRawY();
						startX = params.x; startY = params.y;
						downAt = System.currentTimeMillis();
						dragging = true;
						return true;
					case MotionEvent.ACTION_MOVE:
						if (!dragging) return false;
						params.x = startX + (int) (ev.getRawX() - downX);
						params.y = startY + (int) (ev.getRawY() - downY);
						wm.updateViewLayout(view, params);
						return true;
					case MotionEvent.ACTION_UP:
					case MotionEvent.ACTION_CANCEL:
						if (dragging) {
							// toque rápido sem arraste: duplo-toque na faixa
							// alterna shade/normal (arquivo ovl.full)
							long now = System.currentTimeMillis();
							float dx = ev.getRawX() - downX, dy = ev.getRawY() - downY;
							boolean tap = now - downAt < 400 && Math.abs(dx) < 24 && Math.abs(dy) < 24;
							if (tap) {
								float tx = ev.getRawX(), ty = ev.getRawY();
								if (now - lastTapAt < 450
									&& Math.abs(tx - lastTapX) < 40
									&& Math.abs(ty - lastTapY) < 40) {
									toggleFull();
									lastTapAt = 0;
								} else {
									lastTapAt = now; lastTapX = tx; lastTapY = ty;
								}
							}
						}
						dragging = false;
						return true;
					}
					return false;
				}
			});
		} catch (Throwable t) {
			t.printStackTrace();
			starting = false;
			stopSelf();
		}
	}

	// altura da janela em px: strip + barra compacta ou player completo
	private int heightFor(int w) {
		float scale = w / 275f;
		boolean full = new File(getFilesDir(), FULL).exists();
		return DRAG_PX + (int) Math.ceil((full ? 107 : 18) * scale) + (full ? 0 : 12);
	}

	private void toggleFull() {
		File f = new File(getFilesDir(), FULL);
		boolean nowFull = f.exists();
		if (nowFull) {
			f.delete();
		} else {
			try { f.createNewFile(); } catch (Throwable ignored) {}
		}
		try {
			params.height = heightFor(params.width);
			wm.updateViewLayout(view, params);
			// o Go precisa de um frame p/ reler o flag; invalidar o overlay
			new File(getFilesDir(), "ovl.flag").setLastModified(System.currentTimeMillis());
		} catch (Throwable ignored) {}
	}

	private void startPoller() {
		poller = new Handler(Looper.getMainLooper());
		poller.postDelayed(new Runnable() {
			@Override public void run() {
				if (!new File(getFilesDir(), FLAG).exists()) {
					cleanup();
					return;
				}
				poller.postDelayed(this, 500);
			}
		}, 500);
	}

	private void cleanup() {
		try {
			if (view != null) {
				view.destroy();
				if (wm != null) {
					wm.removeView(view);
				}
			}
		} catch (Throwable ignored) {
		}
		view = null;
		stopForeground(true);
		stopSelf();
	}

	@Override public void onDestroy() {
		if (poller != null) poller.removeCallbacksAndMessages(null);
		cleanup();
		super.onDestroy();
	}

	@Override public IBinder onBind(Intent intent) { return null; }

	private Notification buildNotif() {
		String ch = "sfrega_overlay";
		NotificationManager nm = (NotificationManager) getSystemService(NOTIFICATION_SERVICE);
		if (Build.VERSION.SDK_INT >= 26) {
			nm.createNotificationChannel(new NotificationChannel(ch, "sfrega",
				NotificationManager.IMPORTANCE_LOW));
		}
		Intent open = new Intent(this, GioActivity.class);
		PendingIntent pi = PendingIntent.getActivity(this, 0, open,
			PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
		Notification.Builder b = Build.VERSION.SDK_INT >= 26
			? new Notification.Builder(this, ch)
			: new Notification.Builder(this);
		return b.setContentTitle("sfrega")
			.setContentText("mini player ativo")
			.setSmallIcon(android.R.drawable.ic_media_play)
			.setContentIntent(pi)
			.build();
	}
}
