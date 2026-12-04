package org.gioui;

import android.content.Context;

// O ffmpeg vai embarcado como lib/arm64-v8a/libffmpeg_exec.so — o Android
// extrai p/ o nativeLibraryDir, único lugar onde o SELinux permite exec
// de binário pelo app. Grava o path completo em <dataDir>/ffmpeg.dir e
// gera cacerts.pem (bundle de CAs do sistema) p/ o OpenSSL validar https.
public class Ffmpeg {
	public static void ensure(Context ctx) {
		try {
			String libdir = ctx.getApplicationInfo().nativeLibraryDir;
			java.io.File bin = new java.io.File(libdir, "libffmpeg_exec.so");
			if (bin.exists()) {
				java.io.File pf = new java.io.File(Gio.dataDir(ctx), "ffmpeg.dir");
				java.io.FileWriter w = new java.io.FileWriter(pf);
				w.write(bin.getAbsolutePath());
				w.close();
			}
			java.io.File ca = new java.io.File(Gio.dataDir(ctx), "cacerts.pem");
			if (!ca.exists()) {
				try {
					java.io.File dir = new java.io.File("/system/etc/security/cacerts");
					java.io.File[] certs = dir.listFiles();
					if (certs != null && certs.length > 0) {
						java.io.FileOutputStream out = new java.io.FileOutputStream(ca);
						for (java.io.File c : certs) {
							java.io.FileInputStream in = new java.io.FileInputStream(c);
							byte[] buf = new byte[8192];
							int n;
							while ((n = in.read(buf)) > 0) out.write(buf, 0, n);
							in.close();
						}
						out.close();
					}
				} catch (Throwable ignored) {}
			}
		} catch (Throwable ignored) {}
	}
}
