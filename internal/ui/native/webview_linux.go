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
	// regrava sempre: o embed muda entre versões e o /tmp pode ter
	// ficado com script velho
	if err := os.WriteFile(script, []byte(webviewPY), 0o755); err != nil {
		return false
	}
	return true
}

// webviewURL: conteúdo da janela Video — HTML básico com Bootstrap
// e tabela 3x3 numerada (teste local, sem conteúdo remoto próprio).
func webviewURL() string {
	return "data:text/html;charset=utf-8," +
		"%3C%21doctype%20html%3E%0A%3Chtml%20lang%3D%22pt-br%22%3E%0A%3Chead%3E%0A" +
		"%3Cmeta%20charset%3D%22utf-8%22%3E%0A" +
		"%3Cmeta%20name%3D%22viewport%22%20content%3D%22width%3Ddevice-width%2C%20initial-scale%3D1%22%3E%0A" +
		"%3Clink%20href%3D%22https%3A%2F%2Fcdn.jsdelivr.net%2Fnpm%2Fbootstrap%405.3.3%2Fdist%2Fcss%2Fbootstrap.min.css%22%20rel%3D%22stylesheet%22%3E%0A" +
		"%3Ctitle%3EVideo%3C%2Ftitle%3E%0A%3Cstyle%3E%0A" +
		"table%20%7B%20border-collapse%3A%20collapse%3B%20width%3A%20100%25%3B%20height%3A%20100%25%3B%20%7D%0A" +
		"td%20%7B%20border%3A%202px%20solid%20red%3B%20text-align%3A%20center%3B%20font-size%3A%202rem%3B%20%7D%0A" +
		"%3C%2Fstyle%3E%0A%3C%2Fhead%3E%0A%3Cbody%20class%3D%22p-2%22%3E%0A" +
		"%3Ctable%20class%3D%22table%20table-bordered%22%3E%0A" +
		"%3Ctr%3E%3Ctd%3E1%3C%2Ftd%3E%3Ctd%3E2%3C%2Ftd%3E%3Ctd%3E3%3C%2Ftd%3E%3C%2Ftr%3E%0A" +
		"%3Ctr%3E%3Ctd%3E4%3C%2Ftd%3E%3Ctd%3E5%3C%2Ftd%3E%3Ctd%3E6%3C%2Ftd%3E%3C%2Ftr%3E%0A" +
		"%3Ctr%3E%3Ctd%3E7%3C%2Ftd%3E%3Ctd%3E8%3C%2Ftd%3E%3Ctd%3E9%3C%2Ftd%3E%3C%2Ftr%3E%0A" +
		"%3C%2Ftable%3E%0A" +
		"%3Cscript%20src%3D%22https%3A%2F%2Fcdn.jsdelivr.net%2Fnpm%2Fbootstrap%405.3.3%2Fdist%2Fjs%2Fbootstrap.bundle.min.js%22%3E%3C%2Fscript%3E%0A" +
		"%3C%2Fbody%3E%0A%3C%2Fhtml%3E"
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
