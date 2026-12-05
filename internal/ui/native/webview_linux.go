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

// Janela Video do desktop: uma janela GTK3+WebKit2 de verdade
// (decorada, movel, redimensionavel) que substituiu a janela Gio.
// O Go liga/desliga via plVideo.plOpen; o python le um arquivo de
// conf com a URL e grava a geometria em .geom p/ persistir entre
// sessoes. Fechar a janela (X ou Escape) desliga o estado no Go.

//go:embed webview_float.py
var webviewPY string

var wv = struct {
	mu   sync.Mutex
	cmd  *exec.Cmd
	done chan struct{} // fechado quando o python sai
	last string        // última URL escrita no conf
	bad  bool          // falhou ao subir python/webkit — não tenta de novo
}{}

func wvPaths() (script, conf, geom string) {
	dir := os.TempDir()
	id := fmt.Sprintf("%d", os.Getuid())
	base := filepath.Join(dir, "sfrega-webview-"+id)
	return base + ".py", base + ".conf", base + ".geom"
}

func wvEnsureFiles() bool {
	script, _, _ := wvPaths()
	if _, err := os.Stat(script); err != nil {
		if err := os.WriteFile(script, []byte(webviewPY), 0o755); err != nil {
			return false
		}
	}
	return true
}

// webviewURL: conteúdo da janela Video — por ora só a letra "A"
// (teste local, sem conteúdo remoto).
func webviewURL() string {
	return "data:text/html," +
		"%3Chtml%3E%3Cbody%20style%3D%27margin%3A0%3Bheight%3A100vh%3B" +
		"display%3Aflex%3Balign-items%3Acenter%3Bjustify-content%3Acenter%3B" +
		"font-size%3A120px%27%3EA%3C/body%3E%3C/html%3E"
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
			_, conf, _ := wvPaths()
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
		script, conf, _ := wvPaths()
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
		_, conf, _ := wvPaths()
		if err := os.WriteFile(conf, []byte(webviewURL()+"\n"), 0o644); err == nil {
			wv.last = webviewURL()
		}
	}
}

// webviewStop fecha a janela webview (remove o conf — o python sai).
func webviewStop() {
	wv.mu.Lock()
	defer wv.mu.Unlock()
	_, conf, _ := wvPaths()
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
