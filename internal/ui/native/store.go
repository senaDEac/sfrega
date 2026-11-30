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
	"sfrega/internal/spectrum"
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
	reload := func() { ui.openStore(cur) }
	voltar := &mrow{icon: "GENEX", iconSrc: image.Rect(0, 0, 46, 14), iconTxt: "voltar"}
	rows = append(rows, mrow{label: language.T("store.back"), top: true,
		icon: "GENEX", iconSrc: image.Rect(0, 0, 46, 14), iconTxt: "Menu",
		extras: []*mrow{voltar,
			{icon: "GENEX", iconSrc: image.Rect(0, 0, 56, 14),
				iconTxt: "Recarregar", act: reload}},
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
		act := func() {
			if e.dir {
				ui.openStore(e.url)
			} else {
				openURL(e.url)
			}
		}
		if e.name == ".." {
			voltar.act = act
			continue
		}
		rows = append(rows, mrow{label: lbl, kind: kind,
			act: act})
	}
	return rows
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

// downloadSpec baixa a variante de espectro inteira para a pasta local
// de spectrum: o preview <nome>.png e o conteúdo da pasta irmã <nome>/
// (config.json + PNGs) vão para SpecDir()/<nome>.png e SpecDir()/<nome>/.
func (ui *uiState) downloadSpec(thumb storeEntry) {
	name := strings.TrimSuffix(thumb.name, ".png")
	if name == thumb.name || name == "" {
		return
	}
	base := strings.TrimSuffix(thumb.url, thumb.name)
	if _, busy := storeDlState.LoadOrStore(thumb.url, "busy"); busy {
		return
	}
	go func() {
		cli := &http.Client{Timeout: 60 * time.Second}
		// a pasta da variante pode divergir do preview em caixa
		// (VU-Leds-80/ vs vu-leds-80.png): resolve o nome real no índice
		dirName := resolveSpecDir(cli, base, name)
		if dirName == "" {
			storeDlState.Delete(thumb.url)
			notifySend("sfrega", "Falha ao baixar: "+name)
			if w := ui.winMenu; w != nil {
				w.Invalidate()
			}
			return
		}
		ok, folder := fetchSpecFiles(cli, base+dirName+"/", thumb, dirName)
		if folder && ok > 0 {
			storeDlState.Store(thumb.url, "done")
			notifySend("sfrega", "Espectro baixado: "+dirName)
		} else {
			storeDlState.Delete(thumb.url)
			notifySend("sfrega", "Falha ao baixar: "+dirName)
		}
		if w := ui.winMenu; w != nil {
			w.Invalidate()
		}
	}()
}

// resolveSpecDir procura no índice base a pasta cujo nome (sem /)
// corresponda ao preview name, ignorando caixa. "" se não achar.
func resolveSpecDir(cli *http.Client, base, name string) string {
	resp, err := cli.Get(base)
	if err != nil {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	status := resp.StatusCode
	resp.Body.Close()
	if err != nil || status != 200 {
		return ""
	}
	var fuzzy string
	for _, e := range parseStoreIndex(string(body), base) {
		if !e.dir {
			continue
		}
		d := strings.TrimSuffix(e.name, "/")
		if strings.EqualFold(d, name) {
			return d
		}
		// fallback: nome do preview pode ter letra a mais/menos
		// (Classic.png -> Clasic/, Osciloscope.png -> Oscilloscope/)
		if fuzzy == "" && (subseqFold(name, d) || subseqFold(d, name)) {
			fuzzy = d
		}
	}
	return fuzzy
}

// subseqFold reports whether a é subsequência de b, ignorando caixa.
func subseqFold(a, b string) bool {
	ai := 0
	for i := 0; i < len(b) && ai < len(a); i++ {
		if lowerAt(a, ai) == lowerAt(b, i) {
			ai++
		}
	}
	return ai == len(a)
}

func lowerAt(s string, i int) byte {
	c := s[i]
	if c >= 'A' && c <= 'Z' {
		return c + 32
	}
	return c
}

// fetchSpecFiles baixa o preview .png para SpecDir()/ e cada arquivo da
// pasta dirName para SpecDir()/dirName/. Retorna total e se a pasta veio.
func fetchSpecFiles(cli *http.Client, idxURL string, thumb storeEntry, dirName string) (int, bool) {
	ok := 0
	get := func(u, dst string) bool {
		r, err := cli.Get(u)
		if err != nil {
			return false
		}
		b, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
		st := r.StatusCode
		r.Body.Close()
		if err != nil || st != 200 {
			return false
		}
		_ = os.MkdirAll(filepath.Dir(dst), 0o755)
		return os.WriteFile(dst, b, 0o644) == nil
	}
	// 1) a imagem preview na raiz da pasta spectrum local
	if get(thumb.url, filepath.Join(spectrum.SpecDir(), thumb.name)) {
		ok++
	}
	// 2) conteúdo da pasta da variante
	resp, err := cli.Get(idxURL)
	if err != nil {
		return ok, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	status := resp.StatusCode
	resp.Body.Close()
	if err != nil || status != 200 {
		return ok, false
	}
	dir := filepath.Join(spectrum.SpecDir(), dirName)
	folder := false
	for _, e := range parseStoreIndex(string(body), idxURL) {
		if e.dir || e.name == ".." {
			continue
		}
		if get(e.url, filepath.Join(dir, filepath.Base(e.name))) {
			ok++
			folder = true
		}
	}
	return ok, folder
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
