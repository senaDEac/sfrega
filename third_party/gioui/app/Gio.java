// SPDX-License-Identifier: Unlicense OR MIT

package org.gioui;

import android.content.ClipboardManager;
import android.content.ClipData;
import android.content.Context;
import android.os.Handler;
import android.os.Looper;

import java.io.UnsupportedEncodingException;

public final class Gio {
	private static final Object initLock = new Object();
	private static boolean jniLoaded;
	private static final Handler handler = new Handler(Looper.getMainLooper());

	private static boolean migrated;

	// dataDir: dir de dados do app = raiz do pacote no external storage
	// (/sdcard/Android/data/<pkg> — visível em file managers e sem
	// permissão extra p/ o próprio app), com fallback p/ o filesDir
	// interno. Na 1ª execução migra .local e imported dos dirs antigos
	// (files/ externo e filesDir interno).
	public static java.io.File dataDir(Context ctx) {
		java.io.File ext = ctx.getExternalFilesDir(null);
		java.io.File in = ctx.getFilesDir();
		if (ext == null) return in;
		java.io.File base = ext.getParentFile();
		if (base == null) base = ext;
		synchronized (initLock) {
			if (!migrated) {
				migrated = true;
				// files/ → raiz do pacote: rename (instantâneo, ~10G)
				moveOrCopy(new java.io.File(ext, ".local"), new java.io.File(base, ".local"));
				moveOrCopy(new java.io.File(ext, "imported"), new java.io.File(base, "imported"));
				// filesDir interno → raiz do pacote (cópia, fs diferente)
				copyTree(new java.io.File(in, ".local"), new java.io.File(base, ".local"));
				copyTree(new java.io.File(in, "imported"), new java.io.File(base, "imported"));
			}
		}
		return base;
	}

	private static void moveOrCopy(java.io.File src, java.io.File dst) {
		if (src == null || !src.exists() || dst.exists()) return;
		if (src.renameTo(dst)) return;
		copyTree(src, dst);
	}

	private static void copyTree(java.io.File src, java.io.File dst) {
		java.io.File[] kids = src.listFiles();
		if (kids == null) return;
		dst.mkdirs();
		for (java.io.File k : kids) {
			java.io.File d = new java.io.File(dst, k.getName());
			if (k.isDirectory()) {
				copyTree(k, d);
			} else if (!d.exists()) {
				try {
					java.io.FileInputStream in = new java.io.FileInputStream(k);
					java.io.FileOutputStream out = new java.io.FileOutputStream(d);
					byte[] buf = new byte[65536];
					int n;
					while ((n = in.read(buf)) > 0) out.write(buf, 0, n);
					out.close(); in.close();
				} catch (Throwable ignored) {}
			}
		}
	}

	/**
	 * init loads and initializes the Go native library and runs
	 * the Go main function.
	 *
	 * It is exported for use by Android apps that need to run Go code
	 * outside the lifecycle of the Gio activity.
	 */
	public static synchronized void init(Context appCtx) {
		synchronized (initLock) {
			if (jniLoaded) {
				return;
			}
			String dataDir = dataDir(appCtx).getAbsolutePath();
			byte[] dataDirUTF8;
			try {
				dataDirUTF8 = dataDir.getBytes("UTF-8");
			} catch (UnsupportedEncodingException e) {
				throw new RuntimeException(e);
			}
			System.loadLibrary("gio");
			runGoMain(dataDirUTF8, appCtx);
			jniLoaded = true;
		}
	}

	static private native void runGoMain(byte[] dataDir, Context context);

	static void writeClipboard(Context ctx, String s) {
		ClipboardManager m = (ClipboardManager)ctx.getSystemService(Context.CLIPBOARD_SERVICE);
		m.setPrimaryClip(ClipData.newPlainText(null, s));
	}

	static String readClipboard(Context ctx) {
		ClipboardManager m = (ClipboardManager)ctx.getSystemService(Context.CLIPBOARD_SERVICE);
		ClipData c = m.getPrimaryClip();
		if (c == null || c.getItemCount() < 1) {
			return null;
		}
		return c.getItemAt(0).coerceToText(ctx).toString();
	}

	static void wakeupMainThread() {
		handler.post(new Runnable() {
			@Override public void run() {
				scheduleMainFuncs();
			}
		});
	}

	static private native void scheduleMainFuncs();
}
