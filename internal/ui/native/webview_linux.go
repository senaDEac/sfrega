//go:build linux && !android

package native

import (
	_ "embed"
	"fmt"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

// Janela Video do desktop: uma janela GTK3+WebKit2 de verdade
// (decorada, movel, redimensionavel) que substituiu a janela Gio.
// O Go liga/desliga via plVideo.plOpen; o python le um arquivo de
// conf com a URL e grava a geometria em .geom p/ persistir entre
// sessoes. Fechar a janela (X ou Escape) desliga o estado no Go.

//go:embed webview_float.py
var webviewPY string

//go:embed webview_page.html
var webviewHTML string

var wv = struct {
	mu   sync.Mutex
	cmd  *exec.Cmd
	done chan struct{} // fechado quando o python sai
	last     string // última URL escrita no conf
	lastSkin any    // skin já exportada p/ /img/teste.png
	bad      bool   // falhou ao subir python/webkit — não tenta de novo
}{}

func wvPaths() (script, page, conf, geom string) {
	dir := os.TempDir()
	id := fmt.Sprintf("%d", os.Getuid())
	base := filepath.Join(dir, "sfrega-webview-"+id)
	return base + ".py", base + ".html", base + ".conf", base + ".geom"
}

// wvImgPath é onde o PLEDIT.png da skin corrente é exportado —
// a página referencia como sprite-sheet (file://).
func wvImgPath() string {
	dir := os.TempDir()
	id := fmt.Sprintf("%d", os.Getuid())
	return filepath.Join(dir, "sfrega-webview-"+id+"-img", "teste.png")
}

func wvEnsureFiles() bool {
	script, page, _, _ := wvPaths()
	// regrava sempre: o embed muda entre versões e o /tmp pode ter
	// ficado com arquivos velhos
	if err := os.WriteFile(script, []byte(webviewPY), 0o755); err != nil {
		return false
	}
	// /img/teste.png não é gravável p/ o usuário do app — aponta o
	// sprite-sheet para a cópia em /tmp
	html := strings.ReplaceAll(webviewHTML, `"/img/teste.png"`,
		`"file://`+wvImgPath()+`"`)
	if err := os.WriteFile(page, []byte(html), 0o644); err != nil {
		return false
	}
	if err := os.MkdirAll(filepath.Dir(wvImgPath()), 0o755); err != nil {
		return false
	}
	return true
}

// webviewURL: conteúdo da janela Video — webview_page.html (embed)
// gravado em /tmp e servido via file://.
func webviewURL() string {
	_, page, _, _ := wvPaths()
	return "file://" + page
}

// wvWriteSkinPledit exporta o PLEDIT.png da skin corrente para o
// sprite-sheet referenciado pela página da webview (file://).
func wvWriteSkinPledit(ui *uiState) {
	s := ui.skin.Load()
	if s == nil || s == wv.lastSkin {
		return
	}
	img := s.Get("PLEDIT")
	if img == nil {
		return
	}
	f, err := os.Create(wvImgPath())
	if err != nil {
		return
	}
	if png.Encode(f, img) == nil {
		wv.lastSkin = s
	}
	f.Close()
}

// webviewSync mantém a janela webview de acordo com plVideo.plOpen.
// Chamada no ticker do loop principal (com ui.mu preso).
func webviewSync(pl *plw) {
	want := pl != nil && pl.plOpen
	if !want {
		webviewStop()
		return
	}
	if wv.bad {
		return
	}

	wv.mu.Lock()
	defer wv.mu.Unlock()

	// processo morreu sozinho = usuário fechou a janela: reflete no
	// estado persistido (windows.txt) e não reabre
	if wv.cmd != nil {
		select {
		case <-wv.done:
			wv.cmd = nil
			pl.plOpen = false
			ui := pl.ui
			saveOpenWindows(ui.eqOpen, ui.plMain.plOpen, ui.menuOpen,
				ui.plRadio.plOpen, false)
			_, _, conf, _ := wvPaths()
			_ = os.Remove(conf)
			return
		default:
		}
	}

	if wv.cmd == nil {
		if _, err := exec.LookPath("python3"); err != nil {
			wv.bad = true
			return
		}
		if !wvEnsureFiles() {
			wv.bad = true
			return
		}
		wvWriteSkinPledit(pl.ui)
		script, _, conf, _ := wvPaths()
		url := webviewURL()
		if err := os.WriteFile(conf, []byte(url+"\n"), 0o644); err != nil {
			wv.bad = true
			return
		}
		cmd := exec.Command("python3", script, conf, url)
		cmd.Stdout = nil
		cmd.Stderr = nil
		if err := cmd.Start(); err != nil {
			wv.bad = true
			return
		}
		wv.cmd = cmd
		wv.done = make(chan struct{})
		done := wv.done
		go func() {
			_ = cmd.Wait()
			close(done)
		}()
		wv.last = url
		return
	}
	// url mudou (hoje é constante — conf já escrito no spawn)
	if wv.last != webviewURL() {
		_, _, conf, _ := wvPaths()
		if err := os.WriteFile(conf, []byte(webviewURL()+"\n"), 0o644); err == nil {
			wv.last = webviewURL()
		}
	}
}

// webviewStop fecha a janela webview (remove o conf — o python sai).
func webviewStop() {
	wv.mu.Lock()
	defer wv.mu.Unlock()
	_, _, conf, _ := wvPaths()
	_ = os.Remove(conf)
	if wv.cmd != nil {
		select {
		case <-wv.done:
		default:
			_ = wv.cmd.Process.Kill()
		}
	}
	wv.cmd = nil
	wv.done = nil
	wv.last = ""
}
