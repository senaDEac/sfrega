package native

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

// playIPTVChannel toca um canal: no desktop o mpv assume A/V (janela
// dedicada); no Android segue o PlayStream + preview interno.
func playIPTVChannel(pl *plw, name, url string) {
	if mpvUsable() {
		pl.ui.p.SetStreamInfo(name, url)
		mpvEnsure(url)
		return
	}
	_ = pl.ui.p.PlayStream(name, url)
}
