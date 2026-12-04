# AGENTS.md — sfrega

> Sempre carregar as configs globais no início: `~/.config/devin/AGENTS.md`.

## Projeto
Aplicação em **Go** multi-plataforma: Windows, Linux, macOS, Android, iOS.

## Regras
- Escreva código Go idiomático; verifique com `go build ./...` e `go vet ./...`.
- Cross-compile por GOOS/GOARCH (ex.: `GOOS=windows GOARCH=amd64`).
- Android: `GOOS=android`; iOS: `GOOS=ios` + gomobile/cgomobile quando aplicável.
- Não commit secrets, binários ou artefatos de build.
- Detalhes de ambiente local em `00-install/notas.md`.

## Deploy (padrão após mudanças de UI — SEMPRE rebuild + relaunch PC **e** APK Android)
- Build PC: `go build -o sfrega ./cmd/sfrega`.
- Reiniciar PC: `pkill -x sfrega` e subir de novo **como usuário sena** (sou root; sem env gráfico falha):
  `su sena -c 'cd /mnt/Dados/projetos/sfrega && nohup env DISPLAY=:0 XDG_RUNTIME_DIR=/run/user/1000 DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus ./sfrega >/home/sena/sfrega.log 2>&1 &'`
- Android: `./build-android.sh` → `adb install -r sfrega.apk` → `adb shell monkey -p org.gioui.sfrega -c android.intent.category.LAUNCHER 1`.
- Assinatura APK: `/tmp/debug.keystore` ou `$ANDROID_KEYSTORE`; se der `INSTALL_FAILED_UPDATE_INCOMPATIBLE`, a keystore mudou — desinstalar antes (apaga dados do app).

## Android — storage (testado no Mi 11 Lite / Android 14 / MIUI)
- `MANAGE_EXTERNAL_STORAGE` pode constar `allow` no appops e `isExternalStorageManager()` retornar true, **mas o MIUI ainda nega leitura do `/sdcard`** — `WalkDir` retorna 0. Não confiar só na flag.
- O picker SAF de árvore (`ACTION_OPEN_DOCUMENT_TREE`) abre **vazio** nesse aparelho (DocumentsUI mostra "Nenhum item" até na categoria Áudio).
- **Solução que funciona**: `MediaStore.Audio` via Java (`scanMediaStore`, pickreq modo `"4"`) — usa `READ_MEDIA_AUDIO` já concedido, devolve paths `/storage/emulated/0/...` em `picked.txt`; playback por path funciona.
- `run-as` tem domínio SELinux `runas_app` com acesso restrito ao `/sdcard` — falhas de permissão via run-as **não** representam o app real.
- `adb shell` é uid 2000 (equivale ao Shizuku para diagnóstico); app é debuggable — dados em `/sdcard/Android/data/org.gioui.sfrega/` (raiz do pacote via `Gio.dataDir`, fallback p/ `files/` interno); configs em `.local/share/sfrega/configs/` abaixo dele.
- **`/sdcard/Android/data/<pkg>` NÃO é gravável via `adb push`/`adb shell`** (scoped storage, nem com Shizuku shell uid 2000). Para configs que precisam mudar sem rebuild, o app lê override em **`/sdcard/sfrega/configs/`** (ex.: `radios.json` tem precedência sobre o config do app — ver `loadRadios` em `internal/ui/native/radio.go`). Requer `appops set org.gioui.sfrega MANAGE_EXTERNAL_STORAGE allow` e pode falhar silenciosamente no MIUI (fallback pro config normal).
