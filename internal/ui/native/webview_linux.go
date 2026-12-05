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

// webviewHTML: conteúdo inicial da caixa (arquivo local em tmp).
const webviewHTML = `<!DOCTYPE html>
<html lang="pt-br">
<head>
    <meta charset="UTF-8">
    <meta name="viewport" content="width=device-width, initial-scale=1">
    <title>Ola Mundo</title>
    <link href="https://cdn.jsdelivr.net/npm/bootstrap@5.3.8/dist/css/bootstrap.min.css" rel="stylesheet">
</head>
<body>
    <div class="container vh-100 d-flex justify-content-center align-items-center">
        <div class="text-center">
            <h1 class="mb-4">Ola Mundo!</h1>
            <button class="btn btn-success px-5" onclick="alert('OK!')">
                OK
            </button>
        </div>
    </div>
    <script src="https://code.jquery.com/jquery-3.7.1.min.js"></script>
    <script src="https://cdn.jsdelivr.net/npm/bootstrap@5.3.8/dist/js/bootstrap.bundle.min.js"></script>
</body>
</html>
`

var wv = struct {
	mu   sync.Mutex
	cmd  *exec.Cmd
	last string // última linha de conf escrita
	bad  bool   // falhou ao subir python/webkit — não tenta de novo
}{}

func wvPaths() (script, conf, html string) {
	dir := os.TempDir()
	id := fmt.Sprintf("%d", os.Getuid())
	return filepath.Join(dir, "sfrega-webview-"+id+".py"),
		filepath.Join(dir, "sfrega-webview-"+id+".conf"),
		filepath.Join(dir, "sfrega-webview-"+id+".html")
}

func wvEnsureFiles() bool {
	script, conf, html := wvPaths()
	if _, err := os.Stat(script); err != nil {
		if err := os.WriteFile(script, []byte(webviewPY), 0o755); err != nil {
			return false
		}
	}
	if _, err := os.Stat(html); err != nil {
		if err := os.WriteFile(html, []byte(webviewHTML), 0o644); err != nil {
			return false
		}
	}
	_ = conf
	return true
}

func wvURL() string {
	_, _, html := wvPaths()
	return "file://" + html
}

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
	line := fmt.Sprintf("%d %d %d %d %s", x, y, (b.Dx()-6)*sc, wh*sc, wvURL())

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
		script, conf, _ := wvPaths()
		cmd := exec.Command("python3", script, conf, wvURL())
		cmd.Stdout = nil
		cmd.Stderr = nil
		if err := cmd.Start(); err != nil {
			wv.bad = true
			return
		}
		wv.cmd = cmd
	}
	if line != wv.last {
		_, conf, _ := wvPaths()
		if err := os.WriteFile(conf, []byte(line+"\n"), 0o644); err == nil {
			wv.last = line
		}
	}
}

// webviewStop fecha a janela webview (remove o conf — o python sai).
func webviewStop() {
	wv.mu.Lock()
	defer wv.mu.Unlock()
	_, conf, _ := wvPaths()
	_ = os.Remove(conf)
	if wv.cmd != nil && wv.cmd.ProcessState == nil {
		_ = wv.cmd.Process.Kill()
	}
	wv.cmd = nil
	wv.last = ""
}
