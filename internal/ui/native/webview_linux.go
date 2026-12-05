//go:build linux && !android

package native

import (
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
)

// Janela webview flutuante sobre a caixa azul da janela Video:
// um processo python3 (GTK3 + WebKit2) lê um arquivo de conf
// ("x y w h url") e se posiciona exatamente sobre o retângulo da
// caixa, seguindo movimentos/redimensionamentos da janela Video.
// Sem decorações — parece conteúdo dentro da caixa; Escape fecha.

//go:embed webview_float.py
var webviewPY string

var wv = struct {
	mu   sync.Mutex
	cmd  *exec.Cmd
	last string // última linha de conf escrita
	bad  bool   // falhou ao subir python/webkit — não tenta de novo
}{}

func wvPaths() (script, conf string) {
	dir := os.TempDir()
	id := fmt.Sprintf("%d", os.Getuid())
	return filepath.Join(dir, "sfrega-webview-"+id+".py"),
		filepath.Join(dir, "sfrega-webview-"+id+".conf")
}

func wvEnsureFiles() bool {
	script, _ := wvPaths()
	if _, err := os.Stat(script); err != nil {
		if err := os.WriteFile(script, []byte(webviewPY), 0o755); err != nil {
			return false
		}
	}
	return true
}

// webviewURL: conteúdo da caixa — o player IPTV do site (mesmo HTML
// servido em https://iptv.studioiconplace.com/).
func webviewURL() string { return "https://iptv.studioiconplace.com/" }

// webviewSync mantém a janela webview alinhada à caixa da janela
// Video. Chamada no ticker do loop principal.
func webviewSync(pl *plw) {
	want := pl != nil && pl.win != nil && pl.vdBoxOn() &&
		!pl.shadePL.on && pl.vdBoxRect.Dx() > 0
	if !want {
		webviewStop()
		return
	}
	if wv.bad {
		return
	}
	wx, wy, _, _, ok := wmGeo("Video")
	if !ok {
		return
	}
	sc := pl.plScale
	if sc < 1 {
		sc = 1
	}
	b := pl.vdBoxRect
	// inset de 3px (borda branca visível) + 22px na base: a faixa
	// inferior da caixa fica exposta p/ o gesto de resize — a janela
	// webview é always-on-top e engoliria os eventos do Gio.
	x := wx + (b.Min.X+3)*sc
	y := wy + (b.Min.Y+3)*sc
	wh := b.Dy() - 25
	if wh < 10 {
		wh = 10
	}
	line := fmt.Sprintf("%d %d %d %d %s", x, y, (b.Dx()-6)*sc, wh*sc, webviewURL())

	wv.mu.Lock()
	defer wv.mu.Unlock()
	if wv.cmd == nil || wv.cmd.ProcessState != nil {
		if _, err := exec.LookPath("python3"); err != nil {
			wv.bad = true
			return
		}
		if !wvEnsureFiles() {
			wv.bad = true
			return
		}
		script, conf := wvPaths()
		cmd := exec.Command("python3", script, conf, webviewURL())
		cmd.Stdout = nil
		cmd.Stderr = nil
		if err := cmd.Start(); err != nil {
			wv.bad = true
			return
		}
		wv.cmd = cmd
	}
	if line != wv.last {
		_, conf := wvPaths()
		if err := os.WriteFile(conf, []byte(line+"\n"), 0o644); err == nil {
			wv.last = line
		}
	}
}

// webviewStop fecha a janela webview (remove o conf — o python sai).
func webviewStop() {
	wv.mu.Lock()
	defer wv.mu.Unlock()
	_, conf := wvPaths()
	_ = os.Remove(conf)
	if wv.cmd != nil && wv.cmd.ProcessState == nil {
		_ = wv.cmd.Process.Kill()
	}
	wv.cmd = nil
	wv.last = ""
}
