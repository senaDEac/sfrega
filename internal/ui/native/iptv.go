package native

import (
	"bufio"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"sfrega/internal/audio"
	"sfrega/internal/language"

	xdraw "golang.org/x/image/draw"

	"gioui.org/layout"
	"gioui.org/op/clip"
	"gioui.org/unit"
)

// ---- playlists IPTV: um arquivo .m3u por categoria, TVs dentro ----
// Cada categoria vira uma "estação" na grade; dentro dela as TVs seguem o
// mesmo layout das linhas de rádio (ícone tvg-logo + nome).

type iptvChannel struct {
	Name string
	URL  string
	Logo string
}

type iptvCategory struct {
	Name     string
	Channels []iptvChannel
}

var (
	iptvOnce sync.Once
	iptvCats []iptvCategory
)

// iptvDir devolve o diretório com os *.m3u (primeiro que existir).
func iptvDir() string {
	if d := os.Getenv("SFREGA_IPTV_DIR"); d != "" {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			return d
		}
	}
	for _, d := range []string{
		"/mnt/Dados/projetos/iptv",
		"/sdcard/sfrega/iptv",
		filepath.Join(filepath.Dir(configPath("x")), "iptv"),
	} {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			return d
		}
	}
	return ""
}

// iptvCatRe remove o prefixo de origem do nome do arquivo
// ("BR - Animacao.m3u" → "Animacao", "INT-PT - Series.m3u" → "Series").
var iptvCatRe = regexp.MustCompile(`(?i)^\s*(INT-PT|BR)\s*-\s*`)

var (
	iptvLogoRe = regexp.MustCompile(`tvg-logo="([^"]*)"`)
	iptvNameRe = regexp.MustCompile(`tvg-name="([^"]*)"`)
)

// parseIPTVFile lê um .m3u e devolve a categoria com seus canais.
func parseIPTVFile(path string) iptvCategory {
	cat := iptvCategory{
		Name: iptvCatRe.ReplaceAllString(
			strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)), ""),
	}
	f, err := os.Open(path)
	if err != nil {
		return cat
	}
	defer f.Close()

	var pending *iptvChannel
	flush := func() {
		if pending != nil && pending.URL != "" {
			cat.Channels = append(cat.Channels, *pending)
		}
		pending = nil
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#EXTINF:") {
			flush()
			ch := iptvChannel{}
			if m := iptvLogoRe.FindStringSubmatch(line); m != nil {
				ch.Logo = m[1]
			}
			if i := strings.LastIndex(line, ","); i >= 0 {
				ch.Name = strings.TrimSpace(line[i+1:])
			}
			if ch.Name == "" {
				if m := iptvNameRe.FindStringSubmatch(line); m != nil {
					ch.Name = m[1]
				}
			}
			pending = &ch
			continue
		}
		if strings.HasPrefix(line, "#") {
			continue // EXTVLCOPT e cia: a URL vem na linha seguinte
		}
		if pending != nil {
			pending.URL = line
			flush()
		}
	}
	flush()
	return cat
}

// loadIPTV lê (uma vez) todas as categorias do diretório de IPTV.
func loadIPTV() []iptvCategory {
	iptvOnce.Do(func() {
		dir := iptvDir()
		if dir == "" {
			return
		}
		ents, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		var names []string
		for _, e := range ents {
			if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".m3u") {
				names = append(names, e.Name())
			}
		}
		sort.Strings(names) // "BR - ..." antes de "INT-PT - ..."
		for _, fn := range names {
			cat := parseIPTVFile(filepath.Join(dir, fn))
			if len(cat.Channels) > 0 {
				iptvCats = append(iptvCats, cat)
			}
		}
	})
	return iptvCats
}

// logoOf devolve o logo representativo da categoria (1º canal com logo).
func iptvLogoOf(c *iptvCategory) string {
	for _, ch := range c.Channels {
		if ch.Logo != "" {
			return ch.Logo
		}
	}
	return ""
}

// ---- view: categorias → canais, mesmo layout da grade de rádios ----

// plIPTVView desenha a view IPTV no lugar da lista de faixas (janela
// Video, botão TV ativo): categorias primeiro; clicando numa categoria
// mostra as TVs dela. Duplo-clique toca o stream.
func (pl *plw) plIPTVView(gtx layout.Context, listR image.Rectangle) {
	cats := loadIPTV()

	// itens visíveis: na visão de categoria a 1ª linha é "voltar"
	type item struct {
		back bool
		cat  *iptvCategory
		ch   *iptvChannel
	}
	var items []item
	if pl.iptvCat == "" {
		for i := range cats {
			items = append(items, item{cat: &cats[i]})
		}
	} else {
		items = append(items, item{back: true})
		for _, c := range cats {
			if c.Name == pl.iptvCat {
				for i := range c.Channels {
					items = append(items, item{ch: &c.Channels[i]})
				}
				break
			}
		}
	}

	rows := len(items)
	contentH := rows * radioRowH
	maxScroll := contentH - listR.Dy()
	if maxScroll < 0 {
		maxScroll = 0
	}
	if pl.iptvScrollAcc != 0 {
		pl.iptvScroll -= pl.iptvScrollAcc
		pl.iptvScrollAcc = 0
	}
	if pl.iptvScroll > float32(maxScroll) {
		pl.iptvScroll = float32(maxScroll)
	}
	if pl.iptvScroll < 0 {
		pl.iptvScroll = 0
	}

	cs := clip.Rect(listR).Push(gtx.Ops)
	defer cs.Pop()

	streamTitle := pl.ui.p.StreamTitle()
	for len(pl.iptvBtns) < rows {
		pl.iptvBtns = append(pl.iptvBtns, uibtn{})
	}

	if rows == 0 {
		pl.ui.plTextAt(gtx, language.T("iptv.empty"), colRadioDim,
			image.Pt(listR.Min.X+6, listR.Min.Y+6))
		return
	}

	visTop := int(pl.iptvScroll) / radioRowH
	visBot := (int(pl.iptvScroll) + listR.Dy() + radioRowH - 1) / radioRowH
	for row := visTop; row <= visBot && row < rows; row++ {
		if row < 0 {
			continue
		}
		it := items[row]
		ry := listR.Min.Y + row*radioRowH - int(pl.iptvScroll)
		line := image.Rect(listR.Min.X, ry, listR.Max.X, ry+radioRowH-1)
		if line.Max.Y < listR.Min.Y || line.Min.Y > listR.Max.Y {
			continue
		}

		var name, info, logo string
		playing := false
		if it.back {
			name = "« " + language.T("iptv.cats")
		} else if it.cat != nil {
			name = it.cat.Name
			logo = iptvLogoOf(it.cat)
			info = fmt.Sprintf(language.T("iptv.channels"), len(it.cat.Channels))
		} else {
			name = it.ch.Name
			logo = it.ch.Logo
			playing = streamTitle != "" && streamTitle == it.ch.Name
		}

		fillRect(gtx.Ops, line, colRadioBg)
		if playing {
			rrectBorder(gtx, line, 4, 2, color.NRGBA{R: 0x30, G: 0xD0, B: 0x40, A: 0xFF})
		}

		ir := image.Rect(line.Min.X+4, ry+4, line.Min.X+44, ry+44)
		pl.iptvRowIcon(gtx, ir, name, logo)
		if playing {
			rrectBorder(gtx, ir, 6, 2, color.NRGBA{R: 0x30, G: 0xD0, B: 0x40, A: 0xFF})
		}

		nc := clip.Rect(image.Rect(line.Min.X+50, ry+2, line.Max.X-16, ry+radioRowH-2)).Push(gtx.Ops)
		pl.ui.textAt(gtx, pl.ui.fontUI, unit.Sp(10), name, colRadioTxt,
			image.Pt(line.Min.X+50, ry+8))
		if info != "" {
			pl.ui.textAt(gtx, pl.ui.fontUI, unit.Sp(8), info, colRadioDim,
				image.Pt(line.Min.X+50, ry+28))
		}
		nc.Pop()

		b := &pl.iptvBtns[row]
		if pl.radioPop == nil {
			b.scrollFn = func(dy float32) { pl.iptvScrollAcc += dy }
			b.dragFn = func(dx, dy float32) { pl.iptvScrollAcc += dy }
		} else {
			b.scrollFn = nil
			b.dragFn = nil
		}
		if pl.ui.button(gtx, b, line, func(gtx layout.Context, down bool) {
			if down {
				fillRect(gtx.Ops, image.Rect(0, 0, line.Dx(), line.Dy()),
					color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0x14})
			}
		}) {
			now := time.Now()
			dbl := now.Sub(b.lastClick) < 500*time.Millisecond
			b.lastClick = now
			if it.back {
				pl.iptvCat = ""
				pl.iptvScroll = 0
				pl.saveJSON()
			} else if it.cat != nil && !dbl {
				pl.iptvCat = it.cat.Name
				pl.iptvScroll = 0
				pl.saveJSON()
			} else if it.ch != nil && dbl {
				b.lastClick = time.Time{}
				_ = pl.ui.p.PlayStream(it.ch.Name, it.ch.URL)
			}
		}
	}
}

// iptvBoxOn informa se o quadro do canal corrente aparece: janela Video
// com a view TVS ativa ou sempre que um canal IPTV estiver tocando —
// não depende de qual botão GENEX está pressionado.
func (pl *plw) iptvBoxOn() bool {
	return pl.key == "vd" && (pl.showIPTV || pl.iptvNowPlaying() != nil)
}

// iptvBoxH devolve a altura configurada do quadro (0 = padrão 80).
func (pl *plw) iptvBoxH() int {
	if pl.iptvVH > 0 {
		return pl.iptvVH
	}
	return 80
}

// iptvPad devolve o espaço extra no topo da janela Video quando o quadro
// está visível: os botões GENEX descem junto, sem sair do lugar.
func (pl *plw) iptvPad() int {
	if pl.iptvBoxOn() {
		return pl.iptvBoxH() + 4
	}
	return 0
}

// iptvNowPlaying devolve o canal que está tocando: casa pela URL do
// stream (StreamKey) e cai no nome (StreamTitle) se a URL não bater.
func (pl *plw) iptvNowPlaying() *iptvChannel {
	key := pl.ui.p.StreamKey()
	title := pl.ui.p.StreamTitle()
	if key == "" && title == "" {
		return nil
	}
	var byName *iptvChannel
	for _, c := range loadIPTV() {
		for i := range c.Channels {
			ch := &c.Channels[i]
			if key != "" && ch.URL == key {
				return ch
			}
			if byName == nil && title != "" && ch.Name == title {
				byName = ch
			}
		}
	}
	return byName
}

// ---- preview de vídeo do canal corrente (ffmpeg → rawvideo RGBA) ----

var iptvPrev = struct {
	mu  sync.Mutex
	cur *audio.VideoPreview
	url string
}{}

// iptvPreviewSync mantém um decoder de vídeo rodando para url ("" para
// parar). Chamado pelo ticker lento — barato quando a url não muda.
func iptvPreviewSync(url string) {
	iptvPrev.mu.Lock()
	defer iptvPrev.mu.Unlock()
	if url == iptvPrev.url {
		return
	}
	if iptvPrev.cur != nil {
		iptvPrev.cur.Close()
		iptvPrev.cur = nil
	}
	iptvPrev.url = url
	if url == "" {
		return
	}
	if vp, err := audio.OpenVideoPreview(url); err == nil {
		iptvPrev.cur = vp
	} else {
		iptvPrev.url = ""
	}
}

// iptvPreviewSeq devolve o seq do frame mais recente (0 = sem preview).
// O ticker rápido usa para invalidar a janela só quando há frame novo.
func iptvPreviewSeq() uint64 {
	iptvPrev.mu.Lock()
	defer iptvPrev.mu.Unlock()
	if iptvPrev.cur == nil {
		return 0
	}
	_, seq := iptvPrev.cur.Frame()
	return seq
}

// iptvPreviewFrame devolve o frame mais recente do preview.
func iptvPreviewFrame() (*image.RGBA, uint64) {
	iptvPrev.mu.Lock()
	defer iptvPrev.mu.Unlock()
	if iptvPrev.cur == nil {
		return nil, 0
	}
	return iptvPrev.cur.Frame()
}

// plIPTVNowBox desenha o quadro fixo do canal corrente acima dos botões
// GENEX (janela Video + TVS ativo). Fica parado como os botões — não
// rola com a lista.
func (pl *plw) plIPTVNowBox(gtx layout.Context, r image.Rectangle) {
	fillRect(gtx.Ops, r, color.NRGBA{R: 0x10, G: 0x10, B: 0x18, A: 0xFF})
	rrectBorder(gtx, r, 4, 1, color.NRGBA{R: 0x80, G: 0x00, B: 0x20, A: 0xFF})
	ch := pl.iptvNowPlaying()
	if ch == nil {
		return
	}
	// vídeo ao vivo do canal (frames ~30fps do preview ffmpeg)
	if img, seq := iptvPreviewFrame(); img != nil {
		pl.blitIPTVFrame(gtx, img, seq, r.Inset(2))
		return
	}
	if ch.Logo == "" {
		pl.ui.textAt(gtx, pl.ui.fontUI, unit.Sp(8), ch.Name, colRadioDim,
			image.Pt(r.Min.X+4, r.Min.Y+6))
		return
	}
	if img := radioIcon(radioStation{Icon: ch.Logo, Name: ch.Name}); img != nil {
		blitFit(gtx, img, r.Inset(2))
	} else {
		pl.ui.textAt(gtx, pl.ui.fontUI, unit.Sp(8), ch.Name, colRadioDim,
			image.Pt(r.Min.X+4, r.Min.Y+6))
	}
}

// iptvFrameCache guarda a última versão escalonada do frame de vídeo —
// o affine do Gio não escala de forma confiável (mesmo motivo do
// sprFit), então o escalonamento é feito em Go, uma vez por frame.
var iptvFrameCache struct {
	mu   sync.Mutex
	seq  uint64
	w, h int
	img  *image.RGBA
}

// blitIPTVFrame desenha o frame 320x180 em box com escala uniforme,
// pré-escalonado em Go (letterbox igual ao blitFit).
func (pl *plw) blitIPTVFrame(gtx layout.Context, src *image.RGBA, seq uint64, box image.Rectangle) {
	if src == nil || box.Empty() {
		return
	}
	dst := fitRect(src, box)
	if dst.Empty() {
		return
	}
	dw, dh := dst.Dx(), dst.Dy()
	iptvFrameCache.mu.Lock()
	if iptvFrameCache.seq == seq && iptvFrameCache.w == dw && iptvFrameCache.h == dh && iptvFrameCache.img != nil {
		img := iptvFrameCache.img
		iptvFrameCache.mu.Unlock()
		blit(gtx, img, dst)
		return
	}
	iptvFrameCache.mu.Unlock()
	out := image.NewRGBA(image.Rect(0, 0, dw, dh))
	xdraw.BiLinear.Scale(out, out.Bounds(), src, src.Bounds(), xdraw.Over, nil)
	iptvFrameCache.mu.Lock()
	iptvFrameCache.seq, iptvFrameCache.w, iptvFrameCache.h, iptvFrameCache.img = seq, dw, dh, out
	iptvFrameCache.mu.Unlock()
	blit(gtx, out, dst)
}

// plIPTVResize desenha a orelha de resize (triângulo branco) no canto
// inferior direito do quadro e registra o drag — mesmo gesto do
// favResize da janela Radio. O tamanho fica salvo no vd.json.
func (pl *plw) plIPTVResize(gtx layout.Context, boxR image.Rectangle, winW, botY int) {
	// triângulo decorativo
	tr := image.Rect(boxR.Max.X-16, boxR.Max.Y-16, boxR.Max.X-2, boxR.Max.Y-2)
	fillRect(gtx.Ops, image.Rect(tr.Min.X, tr.Max.Y-1, tr.Max.X, tr.Max.Y), color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF})
	fillRect(gtx.Ops, image.Rect(tr.Max.X-1, tr.Min.Y, tr.Max.X, tr.Max.Y), color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF})
	for i := 0; i <= tr.Dx(); i++ {
		y := tr.Max.Y - 1 - i
		fillRect(gtx.Ops, image.Rect(tr.Min.X+i, y, tr.Min.X+i+1, y+1), color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF})
	}
	hr := image.Rect(boxR.Max.X-20, boxR.Max.Y-20, boxR.Max.X-1, boxR.Max.Y-1)
	b := &pl.iptvResize
	b.dragFn = func(dx, dy float32) {
		if pl.win != nil {
			pl.win.Invalidate()
		}
	}
	pl.ui.button(gtx, b, hr, func(gtx layout.Context, down bool) {
		if down {
			fillRect(gtx.Ops, image.Rect(0, 0, hr.Dx(), hr.Dy()),
				color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0x14})
		}
	})
	if b.down && !pl.iptvResizeOn {
		pl.iptvResizeOn = true
		pl.iptvResizeW0, pl.iptvResizeH0 = boxR.Dx(), boxR.Dy()
	}
	if pl.iptvResizeOn {
		nw := pl.iptvResizeW0 + int(b.dragDX)
		nh := pl.iptvResizeH0 + int(b.dragDY)
		if nw < 88 {
			nw = 88
		}
		if nh < 44 {
			nh = 44
		}
		if nw > winW-41 {
			nw = winW - 41
		}
		// deixa espaço p/ GENEX + uma lista mínima abaixo do quadro
		if maxH := botY - plTopH - 53; nh > maxH {
			nh = maxH
		}
		pl.iptvVW, pl.iptvVH = nw, nh
	}
	if b.released {
		pl.iptvResizeOn = false
		if b.moved {
			pl.saveJSON()
		}
		b.moved = false
		b.dragDX, b.dragDY = 0, 0
	}
}

// iptvRowIcon desenha o ícone da linha: logo remota (cache de ícones de
// rádio) ou placeholder com a inicial, igual à grade de rádios.
func (pl *plw) iptvRowIcon(gtx layout.Context, ir image.Rectangle, name, logo string) {
	if logo != "" {
		if img := radioIcon(radioStation{Icon: logo, Name: name}); img != nil {
			blit(gtx, img, ir)
			return
		}
	}
	fillRect(gtx.Ops, ir, colRadioPh)
	if img := radioFallbackIcon(); img != nil {
		blit(gtx, img, ir)
	} else if name != "" {
		r := []rune(name)
		pl.ui.textAt(gtx, pl.ui.fontBold, unit.Sp(16), strings.ToUpper(string(r[0])),
			colRadioTxt, image.Pt(ir.Min.X+15, ir.Min.Y+12))
	}
}
