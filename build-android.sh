#!/bin/bash
# Build APK Android (arm64) do sfrega — c-shared + empacotamento manual.
set -e
cd "$(dirname "$0")"

SDK=/mnt/Dados/android-sdk
NDK=$SDK/ndk/27.2.12479018
API=24
BT=$SDK/build-tools/36.0.0
AJ=$SDK/platforms/android-36/android.jar
TOOLCHAIN=$NDK/toolchains/llvm/prebuilt/linux-x86_64/bin
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT

echo "==> compilando libgio.so (arm64)"
GOOS=android GOARCH=arm64 CGO_ENABLED=1 \
  CC=$TOOLCHAIN/aarch64-linux-android$API-clang \
  go build -buildmode=c-shared -o "$WORK/libgio.so" ./cmd/sfrega

echo "==> compilando Java (org.gioui)"
mkdir -p "$WORK/src/org/gioui" "$WORK/classes" "$WORK/dex"
# GioView/Gio/GioActivity vêm de third_party/gioui (replace do go.mod) —
# o modcache tem o upstream puro, sem nossos patches (marshal p/ main
# thread, surface translúcida etc.).
GIO=third_party/gioui/app
cp "$GIO/Gio.java" "$GIO/GioActivity.java" "$GIO/GioView.java" "$WORK/src/org/gioui/"
cp android/OverlayService.java android/Ffmpeg.java android/WebActivity.java "$WORK/src/org/gioui/"
# SurfaceView translúcida: permite ver o wallpaper através da janela
sed -i 's|setBackgroundColor(Color.argb(0, 0, 0, 0));|setBackgroundColor(Color.argb(0, 0, 0, 0));\n\t\tgetHolder().setFormat(android.graphics.PixelFormat.TRANSLUCENT);|' "$WORK/src/org/gioui/GioView.java"
# GioView dentro de Service (overlay): os casts para Activity quebrariam — guarda instanceof
sed -i 's|((Activity) this.getContext()).setRequestedOrientation(id);|if (getContext() instanceof Activity) { ((Activity) getContext()).setRequestedOrientation(id); }|' "$WORK/src/org/gioui/GioView.java"
sed -i 's|Window window = ((Activity) this.getContext()).getWindow();|if (!(getContext() instanceof Activity)) { return; } Window window = ((Activity) this.getContext()).getWindow();|' "$WORK/src/org/gioui/GioView.java"
sed -i 's|Window window = ((Activity) context).getWindow();|if (!(context instanceof Activity)) { return; } Window window = ((Activity) context).getWindow();|' "$WORK/src/org/gioui/GioView.java"
# setHighRefreshRate: getDisplay() exige Context visual (Activity) — Service não tem
python3 - "$WORK/src/org/gioui/GioView.java" <<'PY'
import sys
p = sys.argv[1]
s = open(p).read()
old = "\t\tContext context = getContext();\n\t\tDisplay display = context.getDisplay();"
new = "\t\tContext context = getContext();\n\t\tif (!(context instanceof Activity)) { return; }\n\t\tDisplay display = context.getDisplay();"
assert old in s, "padrao nao achado"
open(p, "w").write(s.replace(old, new, 1))
PY
# Serializa as chamadas nativas de evento (on*(nhandle...)) por view:
# callbacks como onWindowInsets podem chegar de threadsBinder fora da UI
# e o eventLoop do Go (FlushEvents) não é thread-safe — duas chamadas
# concorrentes entregavam FrameEvents em paralelo e corrompiam os ops
# (panic slice bounds out of range no Decode).
python3 - "$WORK/src/org/gioui/GioView.java" <<'PY3'
import re, sys
p = sys.argv[1]
s = open(p).read()
anchor = "public final class GioView extends SurfaceView implements Choreographer.FrameCallback {"
assert anchor in s, "classe nao achada"
s = s.replace(anchor, anchor + "\n\tprivate final Object nlock = new Object(); // serializa callbacks JNI", 1)
lines = s.split("\n")
out = []
i = 0
pat = re.compile(r"^\s*(return\s+)?(this\.)?on[A-Z]\w*\(nhandle")
while i < len(lines):
    line = lines[i]
    if pat.search(line):
        stmt = line
        while ";" not in stmt and i + 1 < len(lines):
            i += 1
            stmt += "\n" + lines[i]
        indent = line[:len(line) - len(line.lstrip())]
        out.append(indent + "synchronized (nlock) {")
        out.append(stmt)
        out.append(indent + "}")
    else:
        out.append(line)
    i += 1
open(p, "w").write("\n".join(out))
PY3
# pede permissão de mídia em runtime (Android 13+ / ≤12) + vigia ovl.flag p/ overlay
# exporta o wallpaper do sistema p/ filesDir (fundo "transparente" do app)
python3 - "$WORK/src/org/gioui/GioActivity.java" <<'PY'
import sys
p = sys.argv[1]
s = open(p).read()
old = "setContentView(layer);"
add = """setContentView(layer);
		getWindow().setBackgroundDrawable(new android.graphics.drawable.ColorDrawable(0)); layer.setBackgroundColor(0); view.setBackgroundColor(0);"""
assert old in s, "setContentView nao achado"
s = s.replace(old, add, 1)
old = "view.destroy();"
add = "inst = null; view.destroy();"
assert old in s, "onDestroy nao achado"
s = s.replace(old, add, 1)
open(p, "w").write(s)
PY
python3 - "$WORK/src/org/gioui/GioActivity.java" <<'PY2'
import sys
p = sys.argv[1]
s = open(p).read()
old = "public final class GioActivity extends Activity {"
add = """public final class GioActivity extends Activity {
	public static GioActivity inst; // p/ OverlayService mandar p/ trás"""
assert old in s, "classe nao achada"
s = s.replace(old, add, 1)
old = "super.onCreate(state);"
add = """super.onCreate(state);
		inst = this;
		org.gioui.Ffmpeg.ensure(this);
		if (android.os.Build.VERSION.SDK_INT >= 33) { requestPermissions(new String[]{"android.permission.READ_MEDIA_AUDIO", "android.permission.POST_NOTIFICATIONS"}, 1); } else { requestPermissions(new String[]{"android.permission.READ_EXTERNAL_STORAGE"}, 1); }
		new android.os.Handler(android.os.Looper.getMainLooper()).post(new java.lang.Runnable() { public void run() { org.gioui.OverlayService.maybeStart(GioActivity.this); if (!new java.io.File(getFilesDir(),"wallcolors.txt").exists()) { try { android.app.WallpaperManager _wm = android.app.WallpaperManager.getInstance(GioActivity.this); android.app.WallpaperColors _wc = _wm.getWallpaperColors(android.app.WallpaperManager.FLAG_SYSTEM); if (_wc == null) { try { java.io.FileOutputStream _e2=new java.io.FileOutputStream(new java.io.File(getFilesDir(),"wallnull.txt")); _e2.write("null".getBytes()); _e2.close(); } catch (Throwable _x) {} } else { android.graphics.Color _c1=_wc.getPrimaryColor(), _c2=_wc.getSecondaryColor(); android.graphics.Color _c3 = android.os.Build.VERSION.SDK_INT>=31 ? _wc.getTertiaryColor() : _c2; StringBuilder _sb=new StringBuilder(); _sb.append((int)(_c1.red()*255)).append(",").append((int)(_c1.green()*255)).append(",").append((int)(_c1.blue()*255)).append("\\n"); _sb.append((int)(_c2.red()*255)).append(",").append((int)(_c2.green()*255)).append(",").append((int)(_c2.blue()*255)).append("\\n"); _sb.append((int)(_c3.red()*255)).append(",").append((int)(_c3.green()*255)).append(",").append((int)(_c3.blue()*255)).append("\\n"); java.io.FileOutputStream _fos=new java.io.FileOutputStream(new java.io.File(getFilesDir(),"wallcolors.txt")); _fos.write(_sb.toString().getBytes()); _fos.close(); } } catch (Throwable _t) { try { java.io.FileOutputStream _e=new java.io.FileOutputStream(new java.io.File(getFilesDir(),"wallerr.txt")); _e.write((_t.toString()+"\\n").getBytes()); _e.close(); } catch (Throwable _x) {} } } new android.os.Handler(android.os.Looper.getMainLooper()).postDelayed(this, 500); } });"""
assert old in s, "super.onCreate nao achado"
open(p, "w").write(s.replace(old, add, 1))
PY2
# appfg.flag: OverlayService/Go sabem se o app está em foreground —
# com o app ativo o overlay vira a barra compacta dockada no player.
python3 - "$WORK/src/org/gioui/GioActivity.java" <<'PY4'
import sys
p = sys.argv[1]
s = open(p).read()
old = """	@Override public void onPause() {
        super.onPause();
        view.pause();
	}"""
add = """	@Override public void onPause() {
        super.onPause();
        view.pause();
        try { new java.io.File(getFilesDir(), "appfg.flag").delete(); } catch (Throwable ignored) {}
	}"""
assert old in s, "onPause nao achado"
s = s.replace(old, add, 1)
old = """	@Override public void onResume() {
        super.onResume();
        view.resume();
	}"""
add = """	@Override public void onResume() {
        super.onResume();
        view.resume();
        try { new java.io.File(getFilesDir(), "appfg.flag").createNewFile(); } catch (Throwable ignored) {}
	}"""
assert old in s, "onResume nao achado"
s = s.replace(old, add, 1)
open(p, "w").write(s)
PY4
python3 - "$WORK/src/org/gioui/GioActivity.java" <<'PY3'
import sys
p = sys.argv[1]
s = open(p).read()
# checkPickReq dentro do runnable de 500ms (antes do reagendamento)
old = "new android.os.Handler(android.os.Looper.getMainLooper()).postDelayed(this, 500); } });"
assert old in s, "ponto do runnable nao achado"
s = s.replace(old, "checkPickReq(); updateStoragePerm(); " + old, 1)
# metodos do seletor SAF antes do } final da classe
methods = '''
	private java.io.File dataDir() { return org.gioui.Gio.dataDir(this); }

	private void checkPickReq() {
		java.io.File f = new java.io.File(getFilesDir(), "pickreq.flag");
		if (!f.exists()) return;
		String mode = "1";
		try {
			java.io.FileInputStream fi = new java.io.FileInputStream(f);
			byte[] b = new byte[(int) f.length()];
			int n = fi.read(b); fi.close();
			if (n > 0) mode = new String(b, 0, n).trim();
		} catch (Throwable ignored) {}
		if (f.delete()) {
			if ("3".equals(mode)) launchManageStorage();
			else if ("2".equals(mode)) launchTreePicker();
			else if ("4".equals(mode)) scanMediaStore();
			else launchPicker();
		}
	}

	private void updateStoragePerm() {
		try {
			String v = "1";
			if (android.os.Build.VERSION.SDK_INT >= 30 &&
				!android.os.Environment.isExternalStorageManager()) v = "0";
			java.io.FileOutputStream fo = new java.io.FileOutputStream(
				new java.io.File(getFilesDir(), "storageperm.txt"));
			fo.write(v.getBytes()); fo.close();
		} catch (Throwable ignored) {}
	}

	private void launchManageStorage() {
		try {
			if (android.os.Build.VERSION.SDK_INT >= 30) {
				android.content.Intent i = new android.content.Intent(
					android.provider.Settings.ACTION_MANAGE_APP_ALL_FILES_ACCESS_PERMISSION);
				i.setData(android.net.Uri.parse("package:" + getPackageName()));
				startActivity(i);
			} else {
				launchTreePicker();
			}
		} catch (Throwable t) { t.printStackTrace(); }
	}

	private void launchPicker() {
		try {
			android.content.Intent i = new android.content.Intent(android.content.Intent.ACTION_OPEN_DOCUMENT);
			i.addCategory(android.content.Intent.CATEGORY_OPENABLE);
			// "*/*": o filtro "audio/*" dependia do MIME reportado pelo
			// provider e deixava pastas com MP3 vazias em vários aparelhos;
			// o filtro real por extensão acontece no onActivityResult
			i.setType("*/*");
			i.putExtra(android.content.Intent.EXTRA_ALLOW_MULTIPLE, true);
			startActivityForResult(i, 777);
		} catch (Throwable t) { t.printStackTrace(); }
	}

	private void launchTreePicker() {
		try {
			android.content.Intent i = new android.content.Intent(android.content.Intent.ACTION_OPEN_DOCUMENT_TREE);
			i.addFlags(android.content.Intent.FLAG_GRANT_READ_URI_PERMISSION | android.content.Intent.FLAG_GRANT_WRITE_URI_PERMISSION | android.content.Intent.FLAG_GRANT_PERSISTABLE_URI_PERMISSION);
			// raiz inicial = armazenamento interno: sem isso o MIUI abre o
			// picker vazio (só a pasta inicial, sem conteúdo)
			i.putExtra("android.provider.extra.INITIAL_URI",
				android.net.Uri.parse("content://com.android.externalstorage.documents/tree/primary%3A"));
			startActivityForResult(i, 778);
		} catch (Throwable t) { t.printStackTrace(); }
	}

	private static final String[] AUDIO_EXT = {".mp3",".wav",".ogg",".oga",".flac",".m4a",".aac",".opus",".wma",".aif",".aiff",".alac",".mp4",".mka",".ape"};

	private static final String[] MUSIC_DIRS = {"music","musica","musicas","song","songs","canciones"};

	// isMusicPath: true se algum segmento do path é nome de pasta de
	// coleção musical — evita importar assets/ringtones de outros dirs.
	private boolean isMusicPath(String path) {
		if (path == null) return false;
		String l = path.toLowerCase();
		String[] segs = l.split("/");
		for (int i = 0; i < segs.length; i++) {
			for (int j = 0; j < MUSIC_DIRS.length; j++)
				if (segs[i].equals(MUSIC_DIRS[j])) return true;
		}
		return false;
	}

	private boolean isAudioName(String name) {
		if (name == null) return false;
		String l = name.toLowerCase();
		for (int i = 0; i < AUDIO_EXT.length; i++) if (l.endsWith(AUDIO_EXT[i])) return true;
		return false;
	}

	private String displayName(android.net.Uri u) {
		android.database.Cursor c = null;
		try {
			c = getContentResolver().query(u,
				new String[]{android.provider.OpenableColumns.DISPLAY_NAME},
				null, null, null);
			if (c != null && c.moveToFirst()) {
				String dn = c.getString(0);
				if (dn != null && !dn.isEmpty()) return dn;
			}
		} catch (Throwable ignored) {
		} finally { if (c != null) c.close(); }
		String seg = u.getLastPathSegment();
		return seg == null ? "" : seg;
	}

	private void collectTree(android.net.Uri tree, String docId, java.util.ArrayList<android.net.Uri> out) {
		android.database.Cursor c = null;
		try {
			android.net.Uri children = android.provider.DocumentsContract.buildChildDocumentsUriUsingTree(tree, docId);
			c = getContentResolver().query(children,
				new String[]{android.provider.DocumentsContract.Document.COLUMN_DOCUMENT_ID,
					android.provider.DocumentsContract.Document.COLUMN_MIME_TYPE,
					android.provider.DocumentsContract.Document.COLUMN_DISPLAY_NAME},
				null, null, null);
			if (c == null) return;
			while (c.moveToNext()) {
				String id = c.getString(0), mime = c.getString(1), dn = c.getString(2);
				if (android.provider.DocumentsContract.Document.MIME_TYPE_DIR.equals(mime)) {
					collectTree(tree, id, out);
				} else if ((mime != null && mime.startsWith("audio/")) || isAudioName(dn)) {
					out.add(android.provider.DocumentsContract.buildDocumentUriUsingTree(tree, id));
				}
			}
		} catch (Throwable ignored) {
		} finally { if (c != null) c.close(); }
	}

	// scanMediaStore: modo "4" — consulta MediaStore.Audio (READ_MEDIA_AUDIO
	// já concedido) e grava os paths em picked.txt. Independe de
	// MANAGE_EXTERNAL_STORAGE e do picker SAF, que abre vazio no MIUI.
	private void scanMediaStore() {
		new Thread(new Runnable() { public void run() {
			try {
				StringBuilder sb = new StringBuilder();
				android.database.Cursor c = getContentResolver().query(
					android.provider.MediaStore.Audio.Media.EXTERNAL_CONTENT_URI,
					new String[]{android.provider.MediaStore.Audio.Media.DATA},
					null, null,
					android.provider.MediaStore.Audio.Media.DATA + " ASC");
				if (c != null) {
					while (c.moveToNext()) {
						String d = c.getString(0);
						// MediaStore.Audio do MIUI vaza .mp4/.avi e pastas
						// que não são de música — filtra ext + pasta musical
						if (d != null && !d.isEmpty() && isAudioName(d) && isMusicPath(d))
							sb.append(d).append("\\n");
					}
					c.close();
				}
				java.io.FileOutputStream pf = new java.io.FileOutputStream(
					new java.io.File(getFilesDir(), "picked.txt"));
				pf.write(sb.toString().getBytes()); pf.close();
			} catch (Throwable t) { t.printStackTrace(); }
		}}).start();
	}

	private void copyUris(java.util.ArrayList<android.net.Uri> uris) {
		try {
			java.io.File dir = new java.io.File(getFilesDir(), "imported");
			dir.mkdirs();
			StringBuilder sb = new StringBuilder();
			for (int i = 0; i < uris.size(); i++) {
				android.net.Uri u = uris.get(i);
				java.io.InputStream in = null;
				try { in = getContentResolver().openInputStream(u); } catch (Throwable ignored) {}
				if (in == null) continue;
				String name = u.getLastPathSegment();
				if (name == null || name.isEmpty()) name = "track";
				name = name.replaceAll("[^A-Za-z0-9._-]", "_") + "_" + i + "_" + System.currentTimeMillis();
				java.io.File out = new java.io.File(dir, name);
				java.io.FileOutputStream fos = new java.io.FileOutputStream(out);
				byte[] buf = new byte[65536]; int n;
				while ((n = in.read(buf)) > 0) fos.write(buf, 0, n);
				fos.close(); in.close();
				sb.append(out.getAbsolutePath()).append("\\n");
			}
			java.io.FileOutputStream pf = new java.io.FileOutputStream(new java.io.File(getFilesDir(), "picked.txt"));
			pf.write(sb.toString().getBytes()); pf.close();
		} catch (Throwable t) { t.printStackTrace(); }
	}

	// treeToPath resolve a URI de árvore SAF p/ o path real no storage
	// (docId "primary:Musics/Rock" → /sdcard/Musics/Rock; volumes
	// removíveis "0000-1234:dir" → /storage/0000-1234/dir). null = não
	// resolveu → o caller cai na cópia via DocumentsContract.
	private String treeToPath(android.net.Uri tree) {
		try {
			String docId = android.provider.DocumentsContract.getTreeDocumentId(tree);
			if (docId == null) return null;
			int c = docId.indexOf(':');
			String vol = c >= 0 ? docId.substring(0, c) : "";
			String path = c >= 0 ? docId.substring(c + 1) : docId;
			path = android.net.Uri.decode(path);
			if (path == null) path = "";
			String base = null;
			if ("primary".equals(vol)) base = "/sdcard";
			else if (vol.matches("[0-9A-Fa-f-]{7,}")) base = "/storage/" + vol;
			if (base == null) return null;
			return path.isEmpty() ? base : base + "/" + path;
		} catch (Throwable t) { return null; }
	}

	private void writePickedFile(String content) {
		try {
			java.io.FileOutputStream pf = new java.io.FileOutputStream(
				new java.io.File(dataDir(), "picked.txt"));
			pf.write(content.getBytes()); pf.close();
		} catch (Throwable t) { t.printStackTrace(); }
	}

	@Override protected void onActivityResult(int req, int res, android.content.Intent data) {
		super.onActivityResult(req, res, data);
		if (res != RESULT_OK || data == null) {
			// cancel do seletor: picked.txt vazio p/ o Go sair do wait
			// imediatamente (senão pickedFiles espera o timeout de 120s)
			writePickedFile("");
			return;
		}
		if (req == 777) {
			final java.util.ArrayList<android.net.Uri> uris = new java.util.ArrayList<>();
			if (data.getClipData() != null) {
				for (int i = 0; i < data.getClipData().getItemCount(); i++)
					uris.add(data.getClipData().getItemAt(i).getUri());
			} else if (data.getData() != null) {
				uris.add(data.getData());
			}
			new Thread(new Runnable() { public void run() {
				java.util.ArrayList<android.net.Uri> audio = new java.util.ArrayList<>();
				for (int i = 0; i < uris.size(); i++) {
					android.net.Uri u = uris.get(i);
					if (isAudioName(displayName(u))) audio.add(u);
				}
				copyUris(audio);
			}}).start();
			return;
		}
		if (req == 778) {
			final android.net.Uri tree = data.getData();
			if (tree == null) { writePickedFile(""); return; }
			// resolve a árvore p/ path real do storage: o Go varre o dir
			// direto — dedup por path real e sem cópia p/ imported/
			final String real = treeToPath(tree);
			if (real != null) {
				writePickedFile(real + "\\n");
				return;
			}
			try {
				getContentResolver().takePersistableUriPermission(tree,
					android.content.Intent.FLAG_GRANT_READ_URI_PERMISSION);
			} catch (Throwable ignored) {}
			new Thread(new Runnable() { public void run() {
				try {
					java.util.ArrayList<android.net.Uri> uris = new java.util.ArrayList<>();
					collectTree(tree, android.provider.DocumentsContract.getTreeDocumentId(tree), uris);
					copyUris(uris);
				} catch (Throwable t) { t.printStackTrace(); }
			}}).start();
		}
	}
}
'''
t = s.rstrip()
assert t.endswith("}"), "fim de classe nao achado"
s = t[: t.rfind("}")] + methods
open(p, "w").write(s)
PY3
# flags/arquivos auxiliares no mesmo dir do Go (Gio.dataDir = external files dir)
sed -i 's/getFilesDir()/dataDir()/g' "$WORK/src/org/gioui/GioActivity.java"
javac --release 8 -nowarn -cp "$AJ" -d "$WORK/classes" "$WORK"/src/org/gioui/*.java
"$BT/d8" --lib "$AJ" --output "$WORK/dex" "$WORK"/classes/org/gioui/*.class

echo "==> manifest + resources"
cat > "$WORK/AndroidManifest.xml" <<'MANIFEST'
<?xml version="1.0" encoding="utf-8"?>
<manifest xmlns:android="http://schemas.android.com/apk/res/android"
    package="org.gioui.sfrega">
    <uses-sdk android:minSdkVersion="24" android:targetSdkVersion="36"/>
    <uses-permission android:name="android.permission.INTERNET"/>
    <uses-permission android:name="android.permission.READ_EXTERNAL_STORAGE" android:maxSdkVersion="32"/>
    <uses-permission android:name="android.permission.READ_MEDIA_AUDIO"/>
    <uses-permission android:name="android.permission.READ_MEDIA_IMAGES"/>
    <uses-permission android:name="android.permission.MANAGE_EXTERNAL_STORAGE"/>
    <uses-permission android:name="android.permission.POST_NOTIFICATIONS"/>
    <uses-permission android:name="android.permission.SYSTEM_ALERT_WINDOW"/>
    <uses-permission android:name="android.permission.FOREGROUND_SERVICE"/>
    <uses-permission android:name="android.permission.FOREGROUND_SERVICE_MEDIA_PLAYBACK"/>
    <queries>
        <package android:name="is.xyz.mpv"/>
    </queries>
    <application android:label="sfrega" android:icon="@mipmap/ic_launcher"
        android:extractNativeLibs="true"
        android:theme="@style/SfregaTheme" android:debuggable="true">
        <activity android:name="org.gioui.GioActivity"
            android:exported="true"
            android:configChanges="orientation|screenSize|keyboardHidden|screenLayout|uiMode|smallestScreenSize|density|fontScale|locale|layoutDirection"
            android:launchMode="singleTask">
            <intent-filter>
                <action android:name="android.intent.action.MAIN"/>
                <category android:name="android.intent.category.LAUNCHER"/>
            </intent-filter>
        </activity>
        <activity android:name="org.gioui.WebActivity"
            android:exported="false"
            android:configChanges="orientation|screenSize|keyboardHidden|screenLayout|uiMode|smallestScreenSize|density|fontScale|locale|layoutDirection"/>
        <service android:name="org.gioui.OverlayService" android:exported="false"
            android:foregroundServiceType="mediaPlayback"/>
    </application>
</manifest>
MANIFEST
for spec in "mipmap-mdpi 48" "mipmap-hdpi 72" "mipmap-xhdpi 96" "mipmap-xxhdpi 144" "mipmap-xxxhdpi 192"; do
  set -- $spec
  mkdir -p "$WORK/res/$1"
  magick assets/icon.png -resize ${2}x${2} "$WORK/res/$1/ic_launcher.png"
done
mkdir -p "$WORK/res/values"
cat > "$WORK/res/values/styles.xml" <<'STYLES'
<?xml version="1.0" encoding="utf-8"?>
<resources>
    <style name="SfregaTheme" parent="android:Theme.Translucent.NoTitleBar">
        <item name="android:windowBackground">@null</item>
        <item name="android:colorBackground">@android:color/transparent</item>
        <item name="android:windowContentOverlay">@null</item>
        <item name="android:windowIsTranslucent">true</item>
        <item name="android:windowNoTitle">true</item>
        <item name="android:windowShowWallpaper">true</item>
    </style>
</resources>
STYLES
"$BT/aapt2" compile --dir "$WORK/res" -o "$WORK/res.zip"
"$BT/aapt2" link -o "$WORK/base.apk" -I "$AJ" --manifest "$WORK/AndroidManifest.xml" \
  "$WORK/res.zip"

echo "==> montando APK"
cp "$WORK/base.apk" sfrega.apk
python3 - "$WORK" <<'PY'
import sys, zipfile, os
w = sys.argv[1]
with zipfile.ZipFile('sfrega.apk', 'a', compression=zipfile.ZIP_STORED) as z:
    z.write(os.path.join(w, 'dex/classes.dex'), 'classes.dex')
    z.write(os.path.join(w, 'libgio.so'), 'lib/arm64-v8a/libgio.so')
    # ffmpeg p/ rádios: vai como "lib" p/ o Android extrair no
    # nativeLibraryDir — único dir onde o SELinux permite exec pelo app
    z.write('dist/ffmpeg/android-arm64/ffmpeg', 'lib/arm64-v8a/libffmpeg_exec.so')
    z.write('dist/ffmpeg/android-arm64/libc++_shared.so', 'lib/arm64-v8a/libc++_shared.so')
PY

echo "==> alinhando e assinando"
"$BT/zipalign" -f 4 sfrega.apk sfrega-aligned.apk
KS=${ANDROID_KEYSTORE:-/tmp/debug.keystore}
if [ ! -f "$KS" ]; then
  keytool -genkeypair -keystore "$KS" -alias androiddebugkey -keyalg RSA \
    -keysize 2048 -validity 10000 -storepass android -keypass android \
    -dname "CN=Android Debug,O=Android,C=US" >/dev/null 2>&1
fi
"$BT/apksigner" sign --ks "$KS" --ks-pass pass:android --key-pass pass:android \
  --out sfrega.apk sfrega-aligned.apk
rm -f sfrega-aligned.apk
echo "OK: $(pwd)/sfrega.apk"
