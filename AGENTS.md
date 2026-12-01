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

## Deploy (padrão após mudanças de UI — sempre rebuild + relaunch)
- Build PC: `go build -o sfrega ./cmd/sfrega`.
- Reiniciar PC: `pkill -x sfrega` e subir de novo **como usuário sena** (sou root; sem env gráfico falha):
  `su sena -c 'cd /mnt/Dados/projetos/sfrega && nohup env DISPLAY=:0 XDG_RUNTIME_DIR=/run/user/1000 DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus ./sfrega >/home/sena/sfrega.log 2>&1 &'`
- Android: `./build-android.sh` → `adb install -r sfrega.apk` → `adb shell monkey -p org.gioui.sfrega -c android.intent.category.LAUNCHER 1`.
- Assinatura APK: `/tmp/debug.keystore` ou `$ANDROID_KEYSTORE`; se der `INSTALL_FAILED_UPDATE_INCOMPATIBLE`, a keystore mudou — desinstalar antes (apaga dados do app).
