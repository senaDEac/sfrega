package native

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// ---- player dedicado: mpv em janela própria (desktop) ----
// Uma única instância mpv com IPC unix-socket: troca de canal = loadfile,
// parada = stop. Vídeo decodificado na GPU (vo/vaapi do próprio mpv) —
// bem mais leve que o preview ffmpeg→RGBA→textura do Gio.
// No Android (sem mpv) nada disso roda: vale o preview interno.

var mpvCtl = struct {
	mu     sync.Mutex
	cmd    *exec.Cmd
	exited bool
	url    string // url atualmente carregada no mpv ("" = idle/parado)
	sock   string
}{}

// mpvUsable indica se há mpv utilizável neste desktop.
func mpvUsable() bool {
	if runtime.GOOS == "android" || runtime.GOOS == "ios" {
		return false
	}
	_, err := exec.LookPath("mpv")
	return err == nil
}

func mpvSock() string {
	return filepath.Join(os.TempDir(), fmt.Sprintf("sfrega-mpv-%d.sock", os.Getuid()))
}

// mpvEnsure garante o mpv tocando url: sobe a instância se preciso ou
// manda loadfile via IPC quando o canal muda.
func mpvEnsure(url string) {
	if !mpvUsable() || url == "" {
		return
	}
	mpvCtl.mu.Lock()
	defer mpvCtl.mu.Unlock()
	if mpvCtl.cmd != nil && !mpvCtl.exited {
		if mpvCtl.url != url {
			mpvCtl.url = url
			go mpvIPC("loadfile", url)
		}
		return
	}
	sock := mpvSock()
	_ = os.Remove(sock)
	cmd := exec.Command("mpv",
		"--idle=yes",
		"--force-window=no", // janela só aparece com vídeo de verdade
		"--geometry=960x540",
		"--title=sfrega TV",
		"--input-ipc-server="+sock,
		url)
	cmd.Stdout = nil
	cmd.Stderr = nil
	if err := cmd.Start(); err != nil {
		return
	}
	mpvCtl.cmd = cmd
	mpvCtl.exited = false
	mpvCtl.url = url
	mpvCtl.sock = sock
	go func() {
		_ = cmd.Wait()
		mpvCtl.mu.Lock()
		mpvCtl.exited = true
		mpvCtl.url = ""
		mpvCtl.mu.Unlock()
	}()
}

// mpvSync para o mpv quando nenhum canal IPTV está tocando. Nunca inicia
// reprodução — isso é papel do clique no canal (mpvEnsure) ou da
// conversão de stream retomado no boot.
func mpvSync(url string) {
	if !mpvUsable() {
		return
	}
	mpvCtl.mu.Lock()
	defer mpvCtl.mu.Unlock()
	if url == "" && mpvCtl.url != "" {
		mpvCtl.url = ""
		go mpvIPC("stop")
	}
}

// mpvIPC envia um comando JSON ao socket IPC do mpv (assíncrono).
func mpvIPC(args ...string) {
	mpvCtl.mu.Lock()
	sock := mpvCtl.sock
	mpvCtl.mu.Unlock()
	if sock == "" {
		return
	}
	conn, err := net.DialTimeout("unix", sock, 500*time.Millisecond)
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	cmd := `{"command":[`
	for i, a := range args {
		if i > 0 {
			cmd += ","
		}
		cmd += fmt.Sprintf("%q", a)
	}
	cmd += "]}\n"
	_, _ = conn.Write([]byte(cmd))
	// drena a resposta para o mpv não ficar com socket sujo
	buf := make([]byte, 4096)
	_, _ = conn.Read(buf)
}

// ---- mpv-android (intent via OverlayService) ----
// O Java grava mpv.avail ("1"/"0") conforme o app está instalado; o Go
// pede reprodução gravando a url em mpvreq.txt — o serviço dispara um
// VIEW intent p/ is.xyz.mpv/.MPVActivity.

func mpvDataPath(name string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, name)
}

// mpvAndroidAvail informa se o mpv-android está instalado (flag gravada
// pelo OverlayService a cada ~20s).
func mpvAndroidAvail() bool {
	b, err := os.ReadFile(mpvDataPath("mpv.avail"))
	return err == nil && strings.TrimSpace(string(b)) == "1"
}

var mpvAndroidLast string // url já despachada p/ o mpv-android (dedup)

// mpvAndroidPlay pede ao OverlayService que abra a url no mpv.
func mpvAndroidPlay(url string) {
	if url == "" || url == mpvAndroidLast {
		return
	}
	mpvAndroidLast = url
	if p := mpvDataPath("mpvreq.txt"); p != "" {
		_ = os.WriteFile(p, []byte(url), 0o644)
	}
}

// mpvAndroidReset zera o dedup quando nada está tocando (re-play do mesmo
// canal precisa disparar o intent de novo).
func mpvAndroidReset() { mpvAndroidLast = "" }

// ---- player web (WebActivity no Android / navegador no desktop) ----
// O site iptv.studioiconplace.com roda hls.js dentro do Chromium —
// decode de vídeo por hardware sem o custo do pipeline ffmpeg→RGBA.

const webPlayerURL = "https://iptv.studioiconplace.com/index-on.html"

// openWebPlayer abre o player web: no Android grava webview.req (a
// GioActivity dispara a WebActivity); no desktop abre no navegador.
func openWebPlayer() {
	if runtime.GOOS == "android" {
		if p := mpvDataPath("webview.req"); p != "" {
			_ = os.WriteFile(p, []byte(webPlayerURL), 0o644)
		}
		return
	}
	_ = exec.Command("xdg-open", webPlayerURL).Start()
}

// playIPTVChannel toca um canal: no desktop o mpv assume A/V (janela
// dedicada); no Android com mpv instalado dispara intent p/ o app;
// sem mpv segue o PlayStream + preview interno.
func playIPTVChannel(pl *plw, name, url string) {
	if mpvUsable() {
		pl.ui.p.SetStreamInfo(name, url)
		mpvEnsure(url)
		return
	}
	if mpvAndroidAvail() {
		pl.ui.p.SetStreamInfo(name, url)
		mpvAndroidPlay(url)
		return
	}
	_ = pl.ui.p.PlayStream(name, url)
}
