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
	private static final String SIZE = "ovl.size";
	private static final String APPFG = "appfg.flag";
	private static final int DRAG_PX = 36; // faixa de drag (toque) no topo
	private View circView;
	private WindowManager.LayoutParams circParams;

	private WindowManager wm;
	private GioView view;
	private WindowManager.LayoutParams params;
	private Handler poller;
	// a GioView é criada na thread "ovl-view" — updateViewLayout só pode
	// ser chamado nela (CalledFromWrongThreadException na main thread)
	private Handler viewThread;
	private long lastPickMtime;
	private long lastFgMtime;
	private long lastMpvMtime;
	private int mpvPollCount;
	private boolean mpvAvail = false;
	private boolean starting;
	private boolean fadingOut;
	private android.animation.ValueAnimator fadeAnim;
	// main.ready precisa ser DESTE processo: um arquivo velho de run
	// anterior não pode liberar a criação da view (race do rendezvous)
	private static final long PROC_START_WALL = System.currentTimeMillis()
		- (android.os.SystemClock.elapsedRealtime() - android.os.Process.getStartElapsedRealtime());

	// dir de dados = mesmo do Go (Gio.dataDir: external files dir)
	private File dataDir() { return Gio.dataDir(this); }

	public static boolean canOverlay(Context c) {
		return Build.VERSION.SDK_INT < 23 || Settings.canDrawOverlays(c);
	}

	private static boolean permAsked;

	/** Chamado pela GioActivity: inicia o serviço se a flag existir e a permissão estiver ok. */
	public static void maybeStart(Context c) {
		boolean flag = new File(Gio.dataDir(c), FLAG).exists();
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
				File ready = new File(dataDir(), "main.ready");
				if ((ready.exists() && ready.lastModified() > PROC_START_WALL) || ++tries > 80) {
					// flag pode ter desligado durante a espera — sem view
					// não há o que parear; o próximo maybeStart tenta de novo
					if (!new File(dataDir(), FLAG).exists()) {
						starting = false;
						return;
					}
					viewThread = h;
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
			// janela overlay pode ter foco: sem isso o IME não tem alvo
			// (teclado não abre p/ campos de texto) e o gesto de voltar
			// do sistema não chega ao Go
			view.setFocusable(true);
			view.setFocusableInTouchMode(true);
			// overlay não é editor de texto: não pode ser alvo do IME —
			// caso contrário o teclado dos outros apps não abre com o
			// overlay visível
			view.setNoIme(true);
			// círculo verde de feedback: aparece enquanto o dedo está na
			// faixa de drag (toques ali são consumidos pelo Java e nunca
			// chegam ao Go — sem isso o usuário não vê que acertou a área)
			circView = new View(this) {
				private final android.graphics.Paint p = new android.graphics.Paint();
				{
					p.setColor(0xAA30D040);
					p.setAntiAlias(true);
					setWillNotDraw(false); // View sem background não recebe onDraw
				}
				@Override protected void onDraw(android.graphics.Canvas c) {
					c.drawCircle(getWidth() / 2f, getHeight() / 2f, getWidth() / 2f, p);
				}
			};
			circParams = new WindowManager.LayoutParams(1, 1,
				Build.VERSION.SDK_INT >= 26
					? WindowManager.LayoutParams.TYPE_APPLICATION_OVERLAY
					: WindowManager.LayoutParams.TYPE_PHONE,
				WindowManager.LayoutParams.FLAG_NOT_TOUCHABLE
					| WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE,
				PixelFormat.TRANSLUCENT);
			circParams.gravity = Gravity.TOP | Gravity.LEFT;
			android.util.DisplayMetrics dm = getResources().getDisplayMetrics();
			// largura = a da janela principal (ovl.size, gravado pelo Go):
			// os dois lados usam escala w/275 → player em tamanho idêntico.
			// Movimenta só na vertical; a horizontal fica centralizada.
			int w = mainWidth(dm.widthPixels);
			int h = heightFor(w);
			int type = Build.VERSION.SDK_INT >= 26
				? WindowManager.LayoutParams.TYPE_APPLICATION_OVERLAY
				: WindowManager.LayoutParams.TYPE_PHONE;
			params = new WindowManager.LayoutParams(w, h, type,
				WindowManager.LayoutParams.FLAG_NOT_TOUCH_MODAL
					| WindowManager.LayoutParams.FLAG_NOT_FOCUSABLE
					| WindowManager.LayoutParams.FLAG_LAYOUT_IN_SCREEN
					| WindowManager.LayoutParams.FLAG_LAYOUT_NO_LIMITS,
				PixelFormat.TRANSLUCENT);
			// NOT_FOCUSABLE: sem isso a janela overlay (sempre no topo e
			// focável) vira o alvo de foco/IME do sistema e o teclado
			// dos OUTROS apps não abre. Toques continuam chegando
			// (NOT_TOUCH_MODAL), mas a janela nunca tem foco — teclas
			// físicas e o gesto de voltar vão p/ o app de baixo.
			params.softInputMode = WindowManager.LayoutParams.SOFT_INPUT_ADJUST_NOTHING
				| WindowManager.LayoutParams.SOFT_INPUT_STATE_UNSPECIFIED;
			params.gravity = Gravity.TOP | Gravity.CENTER_HORIZONTAL;
			// posição inicial = exatamente onde o player está na janela
			// principal: base da status bar, largura total (x=0 pelo gravity)
			params.y = statusBarH();
			params.alpha = 0f; // fade-in ao final do setupView
			wm.addView(view, params);
			// equivalente a onStart/onResume da Activity: sem isso o Go nunca
			// recebe FrameEvents (w.started/w.visible ficam falsos)
			view.start();
			view.resume();
			// gesto/botão "voltar": o Go não trata NameBack; na janela
			// overlay (não é Activity, sem onBackPressed) o fallback
			// fecha o overlay — mesmo efeito do clique longo no fechar
			view.setOnBackFallback(new Runnable() {
				@Override public void run() { overlayOff(); }
			});
			fadeIn();
			view.setOnTouchListener(new View.OnTouchListener() {
				private float downX, downY;
				private int startY;
				private boolean dragging;
				private boolean closeTouch;
				private boolean waveZone;
				private float downLX, downLY;
				private long downAt;
				private float upX, upY;
				private long lastTapAt;
				private float lastTapX, lastTapY;
				// pointerIds dos gestos do Java: sem isso um ACTION_UP de
				// OUTRO dedo (ex.: botão do Go) era consumido como fim de
				// drag e o Release nunca chegava — botão ficava preso.
				private int dragId = -1, closeId = -1, timeId = -1;
				// timeTouch: dedo segurado no mostrador de tempo (toque
				// curto = alterna decorrido/restante via flag; longo =
				// toggle compacto↔expandido). goDown: toque entregue ao
				// Go — o círculo verde precisa ser escondido no UP.
				private boolean timeTouch, goDown;
				@Override public boolean onTouch(View v, MotionEvent ev) {
					switch (ev.getAction()) {
					case MotionEvent.ACTION_DOWN:
						// círculo verde de feedback em QUALQUER toque sobre
						// o player — segurança visual p/ o usuário
						showCircle(ev.getRawX(), ev.getRawY());
						if (inCloseZone(ev)) {
							// botão fechar: só visual — círculo + toggle.
							// Toque curto alterna compacto↔expandido; clique
							// longo (3s, igual ao canto do player) desliga
							// o overlay de vez.
							closeTouch = true;
							closeId = ev.getPointerId(ev.getActionIndex());
							downAt = System.currentTimeMillis();
							showCircle(ev.getRawX(), ev.getRawY());
							return true;
						}
						if (inTimeZone(ev)) {
							// mostrador de tempo: consome o toque — o UP
							// decide entre tap (flag p/ o Go) e long-press
							// (toggleFull). Sem isso o Go veria Press sem
							// Release quando o long-press disparasse.
							timeTouch = true;
							timeId = ev.getPointerId(ev.getActionIndex());
							downAt = System.currentTimeMillis();
							return true;
						}
						if (!inDragZone(ev)) {
							goDown = true; // passa ao Go; círculo some no UP
							return false;
						}
						downX = ev.getRawX(); downY = ev.getRawY();
						startY = params.y;
						downAt = System.currentTimeMillis();
						dragging = true;
						dragId = ev.getPointerId(ev.getActionIndex());
						waveZone = inWaveZone(ev);
						float vs = params.width / 275f;
						downLX = ev.getX() / vs; downLY = ev.getY() / vs;
						showCircle(ev.getRawX(), ev.getRawY());
						return true;
					case MotionEvent.ACTION_POINTER_DOWN:
						// dedo extra (botão do Go etc.): nunca interceptar
						return false;
					case MotionEvent.ACTION_MOVE:
						if (closeTouch) return true;
						if (timeTouch) return true; // consome: nada de drag aqui
						if (!dragging) return false;
						// posição do dedo que arrasta (pode haver outros)
						int didx = ev.findPointerIndex(dragId);
						if (didx < 0) return false;
						// só vertical: a janela é centralizada na horizontal.
						// Com LAYOUT_IN_SCREEN/NO_LIMITS o y=0 é o topo real
						// da tela (sobre a status bar); limites mantêm a
						// faixa de drag sempre agarrável.
						int ny = startY + (int) (ev.getRawY(didx) - downY);
						// a status bar sempre fica POR CIMA de overlays de
						// app: se a janela subir além dela, a faixa de drag
						// fica coberta e o overlay não pode mais ser movido.
						// Limite = base da status bar.
						final int minY = statusBarH();
						final int maxY = getResources().getDisplayMetrics().heightPixels - params.height;
						if (ny < minY) ny = minY;
						if (ny > maxY) ny = maxY;
						final int fny = ny;
						postLayout(new Runnable() {
							@Override public void run() {
								params.y = fny;
								try { wm.updateViewLayout(view, params); }
								catch (Throwable ignored) {}
							}
						});
						// multi-toque: devolve p/ o Go acompanhar os outros
						// dedos (botões/sliders) — a janela já moveu acima
						return ev.getPointerCount() == 1;
					case MotionEvent.ACTION_POINTER_UP:
						// dedo extra subiu: se era o de drag/fechar, encerra
						// o gesto do Java; o evento SEMPRE propaga p/ o Go
						// (pode ser o Release de um botão pressionado)
						int pid = ev.getPointerId(ev.getActionIndex());
						if (pid == dragId) {
							dragging = false; dragId = -1;
							waveZone = false;
							if (!closeTouch) hideCircle();
						}
						if (pid == closeId) {
							closeTouch = false; closeId = -1;
							if (!dragging) hideCircle();
						}
						return false;
					case MotionEvent.ACTION_UP:
					case MotionEvent.ACTION_CANCEL:
						if (closeTouch) {
							closeTouch = false; closeId = -1;
							hideCircle();
							// clique no "fechar": toque curto alterna
							// compacto ↔ expandido (toggle do ovl.full);
							// em foreground o expandido é forçado, então o
							// curto desliga o overlay — mesmo gesto do canto
							// do player. Clique longo desliga sempre.
							if (ev.getAction() == MotionEvent.ACTION_UP) {
								if (System.currentTimeMillis() - downAt >= 2000 || appFg()) {
									overlayOff();
								} else {
									toggleFull();
								}
							}
							return true;
						}
						if (timeTouch) {
							timeTouch = false; timeId = -1;
							hideCircle();
							if (ev.getAction() == MotionEvent.ACTION_UP) {
								// toque curto = alterna tempo; segurado =
								// alterna compacto ↔ expandido
								if (System.currentTimeMillis() - downAt < 500) {
									writeTimeTap();
								} else {
									toggleFull();
								}
							}
							return true;
						}
						if (!dragging) {
							// dedo do Go: RELEASE! — esconde o círculo que
							// o DOWN mostrou p/ qualquer toque
							if (goDown) { goDown = false; hideCircle(); }
							return false;
						}
						if (ev.getAction() == MotionEvent.ACTION_UP) {
							// toque rápido sem arraste: duplo-toque na faixa
							// alterna shade/normal (arquivo ovl.full)
							long now = System.currentTimeMillis();
							float dx = ev.getRawX() - downX, dy = ev.getRawY() - downY;
							boolean tap = now - downAt < 400 && Math.abs(dx) < 24 && Math.abs(dy) < 24;
							if (tap && waveZone) {
								// zona wave+logo: toque no botão wave (x<=26
								// lógicos) pede menu ao Go via arquivo-sinal e
								// traz o app p/ frente; o resto é decoração
								// (só círculo+drag)
								if (downLX <= 26) {
									writeMenuTap();
									writeFgFlag();
								}
							} else if (tap) {
								float tx = ev.getRawX(), ty = ev.getRawY();
								if (inAlcaZone(ev)) {
									// alça (3 tracinhos) no centro da strip:
									// toque simples alterna compacto↔expandido
									toggleFull();
									lastTapAt = 0;
								} else if (now - lastTapAt < 450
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
						dragId = -1;
						waveZone = false;
						hideCircle();
						// CANCEL propaga p/ o Go resetar botões pressionados
						return ev.getAction() == MotionEvent.ACTION_UP;
					}
					return false;
				}
			});
			starting = false;
		} catch (Throwable t) {
			t.printStackTrace();
			starting = false;
			stopSelf();
		}
	}

	// fade-in: alpha 0→1 (~250ms) na thread da view
	private void fadeIn() {
		postLayout(new Runnable() {
			@Override public void run() {
				if (fadeAnim != null) fadeAnim.cancel();
				fadeAnim = android.animation.ValueAnimator.ofFloat(0f, 1f);
				fadeAnim.setDuration(250);
				fadeAnim.addUpdateListener(new android.animation.ValueAnimator.AnimatorUpdateListener() {
					@Override public void onAnimationUpdate(android.animation.ValueAnimator a) {
						params.alpha = (Float) a.getAnimatedValue();
						try { wm.updateViewLayout(view, params); }
						catch (Throwable ignored) {}
					}
				});
				fadeAnim.start();
			}
		});
	}

	// fade-out: alpha →0 (~220ms) e então cleanup; se a flag voltar no
	// meio, o poller cancela e restaura alpha=1
	private void fadeOut() {
		postLayout(new Runnable() {
			@Override public void run() {
				if (fadeAnim != null) fadeAnim.cancel();
				fadeAnim = android.animation.ValueAnimator.ofFloat(params.alpha, 0f);
				fadeAnim.setDuration(220);
				fadeAnim.addUpdateListener(new android.animation.ValueAnimator.AnimatorUpdateListener() {
					@Override public void onAnimationUpdate(android.animation.ValueAnimator a) {
						params.alpha = (Float) a.getAnimatedValue();
						try { wm.updateViewLayout(view, params); }
						catch (Throwable ignored) {}
					}
				});
				fadeAnim.addListener(new android.animation.AnimatorListenerAdapter() {
					@Override public void onAnimationEnd(android.animation.Animator a) {
						cleanup();
					}
				});
				fadeAnim.start();
			}
		});
	}

	// executa na thread da view: único lugar onde params pode mudar e
	// updateViewLayout ser chamado
	private void postLayout(final Runnable r) {
		if (viewThread != null) {
			viewThread.post(r);
		} else {
			r.run();
		}
	}

	// mostra/oculta o círculo verde de feedback no ponto do toque
	private void showCircle(float rawX, float rawY) {
		hideCircle();
		if (wm == null || circView == null || circParams == null) return;
		int d = (int) (getResources().getDisplayMetrics().widthPixels * 0.208f);
		circParams.width = d;
		circParams.height = d;
		circParams.x = (int) rawX - d / 2;
		// rawY é coord de tela; params.y é relativo à área abaixo da status
		// bar — descobre a origem real pela posição do view na tela
		int[] loc = new int[2];
		view.getLocationOnScreen(loc);
		circParams.y = (int) rawY - d / 2 - (loc[1] - params.y);
		wm.addView(circView, circParams);
	}

	private void hideCircle() {
		if (circView != null && wm != null) {
			try { wm.removeView(circView); } catch (Throwable ignored) {}
		}
	}

	// largura do overlay = largura da janela principal (ovl.size "L A"
	// gravado pelo Go a cada frame). Sem o arquivo, usa a tela inteira.
	private int mainWidth(int displayW) {
		try {
			String s = new String(java.nio.file.Files.readAllBytes(
				new File(dataDir(), SIZE).toPath())).trim();
			int sp = s.indexOf(' ');
			if (sp > 0) {
				int w = Integer.parseInt(s.substring(0, sp));
				// nunca menor que a tela: o overlay deve ir de lado a lado
				if (w > 100) return Math.max(w, displayW);
			}
		} catch (Throwable ignored) {}
		return displayW;
	}

	// app em foreground (appfg.flag gravado pela GioActivity): o overlay
	// expande p/ o retângulo exato do player, dockado e travado.
	// Em background volta ao formato persistente (ovl.full) e à posição
	// que o usuário deixou (savedY).
	private boolean appFg() {
		return new File(dataDir(), APPFG).exists();
	}

	private boolean expandedNow() {
		return appFg() || new File(dataDir(), FULL).exists();
	}

	// posição do overlay antes do dock no player — restaurada ao voltar
	// p/ background. Só tocada na thread da view (postLayout).
	private int savedY = -1;
	private boolean wasFg;

	// altura da janela em px. Expandido = EXATAMENTE o retângulo do
	// player (107 lógico escalado); compacto = strip de drag + barra.
	private int heightFor(int w) {
		float scale = w / 275f;
		return expandedNow()
			? (int) Math.ceil(107 * scale)
			: DRAG_PX + (int) Math.ceil(18 * scale);
	}

	private int statusBarH() {
		int id = getResources().getIdentifier(
			"status_bar_height", "dimen", "android");
		return id > 0 ? getResources().getDimensionPixelSize(id) : 0;
	}

	// zona de drag por modo:
	// - full: a janela É o player — o drag fica na titlebar (y<=11 lógico),
	//   exceto os botões das bordas (menu à esquerda, cluster de janela à
	//   direita), que precisam chegar ao Go.
	// - compacto: a strip de DRAG_PX px no topo.
	private boolean inDragZone(MotionEvent ev) {
		if (appFg()) return false; // travado sobre o player
		float s = params.width / 275f;
		if (expandedNow()) {
			float lx = ev.getX() / s, ly = ev.getY() / s;
			return ly <= 11 && lx >= 17 && lx <= 242;
		}
		// compacto: a janela é barra (topo) + strip invisível de drag
		// embaixo — a barra fica alinhada com o topo do player.
		// A faixa wave+logo (esquerda da barra) também é drag: o botão
		// wave e a decoração winamp são área morta para o Go.
		return ev.getY() > params.height - DRAG_PX || inWaveZone(ev);
	}

	// faixa wave+logo da barra compacta: x0-70 lógicos (wave x2-23,
	// logo x25-67, 2px de margem antes dos botões de transporte em x72),
	// altura toda da barra (18 lógicos). Mostra círculo e arrasta como
	// a strip; o toque sem arraste no botão wave (x<=26) grava
	// ovl.menutap p/ o Go abrir o menu.
	private boolean inWaveZone(MotionEvent ev) {
		if (expandedNow() || appFg()) return false;
		float s = params.width / 275f;
		float lx = ev.getX() / s, ly = ev.getY() / s;
		return lx <= 70 && ly >= 0 && ly <= 18;
	}

	private void writeMenuTap() {
		try {
			new File(dataDir(), "ovl.menutap").createNewFile();
			android.util.Log.i("OvlSvc", "menutap gravado");
		} catch (Throwable ignored) {}
	}

	// alça do modo compacto: os 3 tracinhos que o Go desenha no centro da
	// strip de drag (dy ≈ meio da faixa, dx ≈ lw/2). O glifo é minusculo
	// (~19x2 lógicos), então a zona de toque é bem maior: miolo central
	// da strip. Toque simples nela alterna compacto ↔ expandido.
	private boolean inAlcaZone(MotionEvent ev) {
		if (expandedNow() || appFg()) return false;
		if (ev.getY() <= params.height - DRAG_PX) return false;
		float s = params.width / 275f;
		float lx = ev.getX() / s;
		return lx >= 90 && lx <= 185;
	}

	// mostrador de tempo da barra compacta (Go desenha em R(220,2,43,15)
	// → lx 220-263, ly 0-18). Só no compacto: expandido/app em foreground
	// não mostram essa caixa.
	private boolean inTimeZone(MotionEvent ev) {
		if (expandedNow() || appFg()) return false;
		float s = params.width / 275f;
		float lx = ev.getX() / s, ly = ev.getY() / s;
		return lx >= 220 && lx <= 263 && ly >= 0 && ly <= 18;
	}

	// toque curto no mostrador: flag p/ o Go alternar decorrido/restante
	private void writeTimeTap() {
		try {
			File f = new File(dataDir(), "ovl.timetap");
			f.delete();
			f.createNewFile();
		} catch (Throwable ignored) {}
	}

	// mesmo efeito do ovlfg.flag escrito pelo Go (lupa): delete+create p/
	// garantir mtime novo — o poller dispara por mudança de lastModified
	private void writeFgFlag() {
		try {
			File f = new File(dataDir(), "ovlfg.flag");
			f.delete();
			f.createNewFile();
		} catch (Throwable ignored) {}
	}

	// região do cluster "2x/1x + fechar" — os botões são decorativos e o
	// clique alterna compacto ↔ expandido (toggle do ovl.full). A zona
	// cobre o cluster inteiro (não só o glifo) p/ facilitar o toque:
	// - compacto: sprites em x247-259 e x261-273, barra de 275x18.
	//   Os sliders de volume/balance do Go ocupam x203-263 — a zona de
	//   fechar foi encolhida p/ x>=264 p/ não engolir os toques deles.
	// - expandido: botões da titlebar em x254-263 e x264-273 (o de
	//   minimizar em x244-253 mantém a ação do Go)
	private boolean inCloseZone(MotionEvent ev) {
		float s = params.width / 275f;
		float lx = ev.getX() / s, ly = ev.getY() / s;
		if (expandedNow()) {
			return lx >= 254 && lx <= 275 && ly >= 0 && ly <= 16;
		}
		return lx >= 264 && lx <= 275 && ly >= 0 && ly <= 18;
	}

	// desliga o overlay por completo: equivale ao ovlOff() do Go —
	// remove ovl.flag/ovl.full e grava ovl.off p/ não voltar no boot.
	// O poller vê a flag sumir e faz fade-out; o Go fecha o ovlWin.
	private void overlayOff() {
		try {
			new File(dataDir(), FLAG).delete();
			new File(dataDir(), FULL).delete();
			File off = new File(dataDir(), "ovl.off");
			off.delete();
			off.createNewFile();
			android.util.Log.i("OvlSvc", "overlayOff");
		} catch (Throwable ignored) {}
	}

	private void toggleFull() {
		File f = new File(dataDir(), FULL);
		boolean nowFull = f.exists();
		if (nowFull) {
			f.delete();
		} else {
			try { f.createNewFile(); } catch (Throwable ignored) {}
		}
		try {
			// o Go precisa de um frame p/ reler o flag; invalidar o overlay
			new File(dataDir(), "ovl.flag").setLastModified(System.currentTimeMillis());
			postLayout(new Runnable() {
				@Override public void run() {
					params.height = heightFor(params.width);
					try { wm.updateViewLayout(view, params); }
					catch (Throwable ignored) {}
				}
			});
		} catch (Throwable ignored) {}
	}

	private void startPoller() {
		poller = new Handler(Looper.getMainLooper());
		poller.postDelayed(new Runnable() {
			@Override public void run() {
				boolean flagOn = new File(dataDir(), FLAG).exists();
				if (!flagOn) {
					// fade-out antes de remover a view; se a flag voltar
					// durante a animação, cancela e restaura alpha=1
					if (!fadingOut) {
						fadingOut = true;
						fadeOut();
					}
					poller.postDelayed(this, 500);
					return;
				}
				if (fadingOut) {
					fadingOut = false;
					postLayout(new Runnable() {
						@Override public void run() {
							if (fadeAnim != null) fadeAnim.cancel();
							params.alpha = 1f;
							try { wm.updateViewLayout(view, params); }
							catch (Throwable ignored) {}
						}
					});
				}
				// se a janela principal mudou de tamanho (ex.: botão 2x),
				// o overlay acompanha — mesma largura = mesmo desenho.
				// params só muda na thread da view (postLayout).
				if (params != null && view != null) {
					postLayout(new Runnable() {
						@Override public void run() {
							int w = mainWidth(getResources().getDisplayMetrics().widthPixels);
							int h = heightFor(w);
							int sbH = statusBarH();
							boolean fg = appFg();
							boolean moved = false;
							if (fg) {
								// dock no player: lembra a posição p/ restaurar
								if (!wasFg) savedY = params.y;
								if (params.y != sbH) { params.y = sbH; moved = true; }
							} else {
								if (wasFg && savedY >= 0) {
									params.y = savedY; savedY = -1; moved = true;
								} else if (params.y < sbH) {
									params.y = sbH; moved = true;
								}
							}
							wasFg = fg;
							if (w != params.width || h != params.height || moved) {
								params.width = w;
								params.height = h;
								try {
									wm.updateViewLayout(view, params);
									android.util.Log.i("OvlSvc", "resized -> " + w + "x" + h);
								} catch (Throwable t) {
									android.util.Log.w("OvlSvc", "updateViewLayout falhou", t);
								}
							}
						}
					});
				}
				// pedido de seletor de arquivos (botão eject): traz a
				// Activity p/ frente — ela abre o picker e grava picked.txt
				java.io.File pr = new java.io.File(dataDir(), "pickreq.flag");
				if (pr.exists() && pr.lastModified() != lastPickMtime) {
					lastPickMtime = pr.lastModified();
					try {
						Intent pi = new Intent(OverlayService.this, GioActivity.class);
						pi.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
						startActivity(pi);
					} catch (Throwable ignored) {}
				}
				// pedido de foreground (botões da lupa): traz a Activity
				// p/ frente SEM abrir o picker — flag separada do pickreq
				java.io.File fg = new java.io.File(dataDir(), "ovlfg.flag");
				if (fg.exists() && fg.lastModified() != lastFgMtime) {
					lastFgMtime = fg.lastModified();
					try {
						Intent fi = new Intent(OverlayService.this, GioActivity.class);
						fi.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
						startActivity(fi);
					} catch (Throwable ignored) {}
				}
				// mpv-android instalado? re-checa a cada ~20s p/ cobrir
				// instalação posterior ao boot do app
				if (++mpvPollCount % 40 == 1) {
					boolean ok = false;
					try {
						getPackageManager().getPackageInfo("is.xyz.mpv", 0);
						ok = true;
					} catch (Throwable ignored) {}
					if (ok != mpvAvail) {
						mpvAvail = ok;
						try {
							java.nio.file.Files.write(
								new File(dataDir(), "mpv.avail").toPath(),
								(ok ? "1" : "0").getBytes("UTF-8"));
						} catch (Throwable ignored) {}
					}
				}
				// pedido de reprodução no mpv (canal IPTV): Go grava a
				// url em mpvreq.txt — dispara VIEW intent p/ o app mpv
				java.io.File mr = new File(dataDir(), "mpvreq.txt");
				if (mr.exists() && mr.lastModified() != lastMpvMtime) {
					lastMpvMtime = mr.lastModified();
					String url = "";
					try {
						url = new String(java.nio.file.Files.readAllBytes(
							mr.toPath()), "UTF-8").trim();
					} catch (Throwable ignored) {}
					if (!url.isEmpty() && mpvAvail) {
						try {
							Intent mi = new Intent(Intent.ACTION_VIEW);
							mi.setDataAndType(android.net.Uri.parse(url), "video/*");
							mi.setClassName("is.xyz.mpv", "is.xyz.mpv.MPVActivity");
							mi.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
							startActivity(mi);
						} catch (Throwable ignored) {}
					}
				}
				poller.postDelayed(this, 500);
			}
		}, 500);
	}

	private void cleanup() {
		hideCircle();
		starting = false;
		fadingOut = false;
		// cleanup pode correr em duas threads ao mesmo tempo (fim do
		// fade na ovl-view + onDestroy na main): captura e zera view
		// atomicamente p/ destroy()/removeView() rodarem UMA vez —
		// onDestroyView duplo deleta o handle Go e o próximo callback
		// JNI (ex.: imeSnippet) entra em panic "invalid Handle"
		final GioView v;
		synchronized (this) {
			v = view;
			view = null;
		}
		// NUNCA chamar view.destroy() aqui: o onDestroyView deleta o
		// handle Go (detach) e o IME continua disparando callbacks
		// (imeSnippet/imeToUTF16/updateSelection) com o handle morto
		// → panic "runtime/cgo: misuse of an invalid Handle". Só
		// removeView: surfaceDestroyed usa handle válido e a view
		// becomes elegível p/ GC; o window Go órfão é inofensivo.
		try {
			if (v != null && wm != null) {
				wm.removeView(v);
			}
		} catch (Throwable ignored) {
		}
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
