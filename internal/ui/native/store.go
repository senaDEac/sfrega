package native

import (
	"bytes"
	"image"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"sfrega/internal/language"
)

// storeEntry é uma linha do índice da loja (diretório ou arquivo).
type storeEntry struct {
	name string
	url  string
	dir  bool
	mod  string
	size string
}

var (
	storeLinkRe = regexp.MustCompile(`<a href="([^"]+)">([^<]*)</a>`)
	storeSizeRe = regexp.MustCompile(`align="right">\s*([^<]+?)\s*</td>`)
)

// openStore abre a "Loja" dentro da janela Menu e busca a listagem.
// Cada clique recarrega os dados da página (storeURL() pode mudar
// periodicamente via configs/store.txt).
func (ui *uiState) openStore(u string) {
	// a loja é sempre um índice de diretório: garante a barra final
	// para que links relativos resolvam dentro dela
	if !strings.HasSuffix(u, "/") {
		u += "/"
	}
	ui.mu.Lock()
	ui.menuStore = true
	ui.menuAbout = false
	ui.menuScroll = 0
	ui.storeLoading = true
	ui.storeErr = ""
	ui.mu.Unlock()
	ui.fetchStore(u)
}

// fetchStore baixa a página da loja em background e guarda as entradas.
func (ui *uiState) fetchStore(u string) {
	go func() {
		cli := &http.Client{Timeout: 15 * time.Second}
		resp, err := cli.Get(u)
		if err != nil {
			ui.storeFail(u, err.Error())
			return
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		if err != nil {
			ui.storeFail(u, err.Error())
			return
		}
		entries := parseStoreIndex(string(body), u)
		ui.mu.Lock()
		ui.storeCur = u
		ui.storeList = entries
		ui.storeLoading = false
		ui.storeErr = ""
		ui.menuScroll = 0
		ui.mu.Unlock()
		if w := ui.winMenu; w != nil {
			w.Invalidate()
		}
	}()
}

func (ui *uiState) storeFail(u, msg string) {
	ui.mu.Lock()
	ui.storeCur = u
	ui.storeList = nil
	ui.storeLoading = false
	ui.storeErr = msg
	ui.mu.Unlock()
	if w := ui.winMenu; w != nil {
		w.Invalidate()
	}
}

// parseStoreIndex extrai as entradas de um índice de diretório Apache.
func parseStoreIndex(html, cur string) []storeEntry {
	base, err := url.Parse(cur)
	if err != nil {
		return nil
	}
	var out []storeEntry
	for _, ln := range strings.Split(html, "\n") {
		if !strings.Contains(ln, "<a href=") {
			continue
		}
		lm := storeLinkRe.FindStringSubmatch(ln)
		if lm == nil {
			continue
		}
		href, name := lm[1], strings.TrimSpace(lm[2])
		if href == "" || strings.HasPrefix(href, "?") ||
			strings.Contains(href, "C=") || strings.HasPrefix(href, "/icons/") ||
			strings.Contains(href, "cdn-cgi") {
			continue
		}
		ref, err := url.Parse(href)
		if err != nil {
			continue
		}
		abs := base.ResolveReference(ref).String()
		dir := strings.HasSuffix(href, "/")
		if strings.Contains(name, "Parent Directory") {
			name = ".."
		}
		size := ""
		mod := ""
		if sm := storeSizeRe.FindAllStringSubmatch(ln, -1); len(sm) > 0 {
			// última célula align=right é o Size; a anterior é a data
			size = strings.TrimSpace(sm[len(sm)-1][1])
			if len(sm) > 1 {
				mod = strings.TrimSpace(sm[len(sm)-2][1])
			}
		}
		out = append(out, storeEntry{name: name, url: abs, dir: dir, mod: mod, size: size})
	}
	return out
}

// storeRows monta as linhas da loja para o menu.
func (ui *uiState) storeRows() []mrow {
	ui.mu.Lock()
	defer ui.mu.Unlock()
	var rows []mrow
	cur := ui.storeCur
	rows = append(rows, mrow{label: language.T("store.back"),
		act: func() {
			ui.mu.Lock()
			ui.menuStore = false
			ui.menuScroll = 0
			ui.mu.Unlock()
		}})
	if ui.storeLoading {
		return append(rows, mrow{label: language.T("store.loading")})
	}
	if ui.storeErr != "" {
		return append(rows, mrow{label: "Erro: " + ui.storeErr})
	}
	rows = append(rows, mrow{label: language.T("store.reload"),
		act: func() { ui.openStore(cur) }})
	if len(ui.storeList) == 0 {
		rows = append(rows, mrow{label: "(vazio)"})
		return rows
	}
	// diretório com imagens: mostra só as thumbs (pastas continuam
	// navegáveis; arquivos de texto ficam de fora)
	hasImgs := false
	for _, en := range ui.storeList {
		if isStoreImage(en.name) {
			hasImgs = true
			break
		}
	}
	for _, en := range ui.storeList {
		e := en
		if isStoreImage(e.name) || (hasImgs && !e.dir) {
			continue
		}
		lbl := e.name
		if e.dir && !strings.HasSuffix(lbl, "/") {
			lbl += "/"
		}
		// colunas como no índice do navegador: nome, modificado, tamanho
		if e.mod != "" {
			lbl += "   " + e.mod
		}
		if e.size != "" && e.size != "-" {
			lbl += "   " + e.size
		}
		kind := 0
		if e.dir {
			kind = 2
		}
		rows = append(rows, mrow{label: lbl, kind: kind,
			act: func() {
				if e.dir {
					ui.openStore(e.url)
				} else {
					openURL(e.url)
				}
			}})
	}
	return rows
}

// fetchSkinImgs baixa a lista de skins do servidor e guarda as
// entradas de imagem (thumbnails -thumb.png) para o submenu Skins.
func (ui *uiState) fetchSkinImgs() {
	ui.mu.Lock()
	if ui.skinImgs != nil {
		ui.mu.Unlock()
		return
	}
	ui.skinImgs = []storeEntry{}
	ui.mu.Unlock()
	u := storeURL() + "/skins/"
	go func() {
		cli := &http.Client{Timeout: 15 * time.Second}
		resp, err := cli.Get(u)
		if err != nil {
			return
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		if err != nil {
			return
		}
		var out []storeEntry
		for _, en := range parseStoreIndex(string(body), u) {
			if isStoreImage(en.name) && len(out) < 120 {
				out = append(out, en)
			}
		}
		ui.mu.Lock()
		ui.skinImgs = out
		ui.mu.Unlock()
		if w := ui.winMenu; w != nil {
			w.Invalidate()
		}
	}()
}

// skinThumbs devolve as thumbs de skin já buscadas.
func (ui *uiState) skinThumbs() []storeEntry {
	ui.mu.Lock()
	defer ui.mu.Unlock()
	return ui.skinImgs
}

// skinDownloadDir é o diretório de skins em runtime (gravável).
func skinDownloadDir() string {
	if x := os.Getenv("XDG_DATA_HOME"); x != "" {
		return filepath.Join(x, "sfrega", "skins")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share", "sfrega", "skins")
}

var storeDlState sync.Map // url do thumb -> "busy" | "done"

// downloadSkin baixa o .wsz e o -thumb.png da skin para o diretório
// de skins local — a skin fica disponível no sfrega na hora
// (WszNames re-lê o diretório a cada frame).
func (ui *uiState) downloadSkin(thumb storeEntry) {
	if !strings.HasSuffix(thumb.name, "-thumb.png") {
		return
	}
	if _, busy := storeDlState.LoadOrStore(thumb.url, "busy"); busy {
		return
	}
	wszURL := strings.TrimSuffix(thumb.url, "-thumb.png")
	dir := skinDownloadDir()
	wszName := strings.TrimSuffix(thumb.name, "-thumb.png")
	go func() {
		ok := 0
		for _, f := range [][2]string{
			{wszURL, filepath.Join(dir, wszName)},
			{thumb.url, filepath.Join(dir, thumb.name)},
		} {
			cli := &http.Client{Timeout: 60 * time.Second}
			resp, err := cli.Get(f[0])
			if err != nil {
				continue
			}
			b, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
			status := resp.StatusCode
			resp.Body.Close()
			if err != nil || status != 200 {
				continue
			}
			_ = os.MkdirAll(dir, 0o755)
			if os.WriteFile(f[1], b, 0o644) == nil {
				ok++
			}
		}
		if ok == 2 {
			storeDlState.Store(thumb.url, "done")
			notifySend("sfrega", "Skin baixada: "+wszName)
		} else {
			storeDlState.Delete(thumb.url)
			notifySend("sfrega", "Falha ao baixar: "+wszName)
		}
		if w := ui.winMenu; w != nil {
			w.Invalidate()
		}
	}()
}

// notifySend dispara uma notificação do sistema (silencioso se indisponível).
func notifySend(title, body string) {
	if runtime.GOOS == "linux" {
		_ = exec.Command("notify-send", title, body).Start()
	}
}

// isStoreImage reconhece arquivos de imagem exibidos no grid.
func isStoreImage(name string) bool {
	n := strings.ToLower(name)
	for _, ext := range []string{".png", ".jpg", ".jpeg", ".gif"} {
		if strings.HasSuffix(n, ext) {
			return true
		}
	}
	return false
}

// storeImages devolve as entradas de imagem do diretório atual.
func (ui *uiState) storeImages() []storeEntry {
	ui.mu.Lock()
	defer ui.mu.Unlock()
	var out []storeEntry
	for _, en := range ui.storeList {
		if isStoreImage(en.name) && len(out) < 60 {
			out = append(out, en)
		}
	}
	return out
}

var (
	storeImgCache sync.Map // url -> storeImgEnt
	storeImgBusy  sync.Map // url -> struct{} (fetch em andamento)
)

type storeImgEnt struct {
	img image.Image
}

// storeThumb devolve a imagem remota (cache); dispara o download uma
// única vez e invalida a janela do menu ao concluir.
func (ui *uiState) storeThumb(u string) image.Image {
	if v, ok := storeImgCache.Load(u); ok {
		return v.(storeImgEnt).img
	}
	if _, busy := storeImgBusy.LoadOrStore(u, struct{}{}); !busy {
		go func() {
			defer storeImgBusy.Delete(u)
			ent := storeImgEnt{}
			cli := &http.Client{Timeout: 15 * time.Second}
			if resp, err := cli.Get(u); err == nil {
				if b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20)); err == nil {
					if im, _, err := image.Decode(bytes.NewReader(b)); err == nil {
						ent.img = im
					}
				}
				resp.Body.Close()
			}
			storeImgCache.Store(u, ent)
			if w := ui.winMenu; w != nil {
				w.Invalidate()
			}
		}()
	}
	return nil
}
