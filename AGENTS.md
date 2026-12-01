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

## Deploy Android (padrão após mudanças de UI)
- Build: `./build-android.sh` → gera `sfrega.apk` (assinado com `/tmp/debug.keystore` ou `$ANDROID_KEYSTORE`).
- Instalar: `adb install -r sfrega.apk` (dispositivo `ffa19ba5`); se der `INSTALL_FAILED_UPDATE_INCOMPATIBLE`, a keystore mudou — desinstalar antes (apaga dados do app).
- Relançar: `adb shell monkey -p org.gioui.sfrega -c android.intent.category.LAUNCHER 1`.
- Binário PC local: `go build -o sfrega ./cmd/sfrega` (`go build ./...` não atualiza o executável).
