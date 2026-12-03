package native

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gioui.org/app"
	"gioui.org/f32"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"

	xdraw "golang.org/x/image/draw"
)

// androidMediaDirs retorna os diretórios de mídia do aparelho: nomes
// conhecidos + qualquer pasta de 1º nível do /sdcard com áudio direto.
func androidMediaDirs() []string {
	var out []string
	seen := map[string]bool{}
	add := func(d string) {
		if seen[d] {
			return
		}
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			seen[d] = true
			out = append(out, d)
		}
	}
	for _, d := range []string{
		"/sdcard/Music", "/sdcard/Music2", "/sdcard/Download",
		"/sdcard/Music/Downloaded", "/sdcard/Recordings",
		"/sdcard/Música", "/sdcard/Baixados", "/sdcard/Audiobooks",
		"/sdcard/Podcasts", "/sdcard/Ringtones", "/sdcard/Alarms",
		"/sdcard/Notifications", "/sdcard/Midia", "/sdcard/Media",
	} {
		add(d)
	}
	// pastas próprias do usuário: inclui as que têm áudio logo dentro
	if entries, err := os.ReadDir("/sdcard"); err == nil {
		for _, en := range entries {
			if !en.IsDir() {
				continue
			}
			name := en.Name()
			if name == "Android" || name == "DCIM" {
				continue
			}
			d := "/sdcard/" + name
			if sub, err := os.ReadDir(d); err == nil {
				for _, f := range sub {
					if !f.IsDir() && audioExts[strings.ToLower(filepath.Ext(f.Name()))] {
						add(d)
						break
					}
				}
			}
		}
	}
	return out
}

// androidImportMedia importa as pastas de mídia padrão para a janela pl.
func androidImportMedia(pl *plw) {
	for _, d := range androidMediaDirs() {
		pl.addDir(d)
		pl.addTracks(audioFilesInDir(d))
	}
}

// pickReqPath/pickedPath são os flags do seletor SAF: o Go grava
// pickreq.flag; a GioActivity abre o picker e grava picked.txt com os
// caminhos copiados para filesDir/imported.
func pickReqPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "pickreq.flag")
}

func pickedPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "picked.txt")
}

var pickPoll atomic.Bool

// pickedFiles aguarda picked.txt (gravado pela Activity após o usuário
// escolher arquivos no SAF) e devolve os caminhos copiados p/ imported/.
func pickedFiles() []string {
	if !pickPoll.CompareAndSwap(false, true) {
		return nil
	}
	defer pickPoll.Store(false)
	deadline := time.Now().Add(120 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(pickedPath()); err == nil {
			_ = os.Remove(pickedPath())
			// slice não-nil mesmo vazio: o Java grava picked.txt vazio
			// quando o usuário cancela o seletor — nil = picker não abriu
			files := []string{}
			for _, ln := range strings.Split(string(b), "\n") {
				if ln = strings.TrimSpace(ln); ln != "" {
					files = append(files, ln)
				}
			}
			return files
		}
		time.Sleep(500 * time.Millisecond)
	}
	return nil
}

// safPick pede à Activity que abra o seletor de arquivos (pickreq.flag):
// dir=true pede acesso total ao storage p/ varrer pastas, dir=false
// arquivos avulsos via SAF.
func safPick(dir bool) bool {
	p := pickReqPath()
	if p == "" {
		return false
	}
	mode := "1"
	if dir {
		mode = "3"
	}
	return os.WriteFile(p, []byte(mode), 0o644) == nil
}

// safPickTree pede à Activity o seletor de árvore de diretórios
// (ACTION_OPEN_DOCUMENT_TREE): o usuário navega e escolhe a pasta raiz;
// o Java coleta os arquivos de áudio recursivamente e grava picked.txt.
func safPickTree() bool {
	p := pickReqPath()
	if p == "" {
		return false
	}
	return os.WriteFile(p, []byte("2"), 0o644) == nil
}

// safPickMedia pede à Activity uma varredura do MediaStore.Audio (modo "4"):
// usa READ_MEDIA_AUDIO (já concedido) e devolve os paths em picked.txt.
// Não depende de MANAGE_EXTERNAL_STORAGE nem do picker SAF.
func safPickMedia() bool {
	p := pickReqPath()
	if p == "" {
		return false
	}
	return os.WriteFile(p, []byte("4"), 0o644) == nil
}

// sdcardReadable informa se o processo consegue listar o /sdcard
// (requer MANAGE_EXTERNAL_STORAGE no Android 11+).
func sdcardReadable() bool {
	_, err := os.ReadDir("/sdcard")
	return err == nil
}

// storagePermOK lê storageperm.txt, gravado a cada 500ms pela
// GioActivity com o resultado de Environment.isExternalStorageManager().
func storagePermOK() bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	b, err := os.ReadFile(filepath.Join(home, "storageperm.txt"))
	return err == nil && strings.TrimSpace(string(b)) == "1"
}

// androidScanCard varre o /sdcard atrás de arquivos de áudio. Se o acesso
// total ainda não foi concedido, abre a tela de permissões do sistema e
// aguarda o usuário autorizar.
func androidScanCard() []string {
	asked := false
	deadline := time.Now().Add(130 * time.Second)
	grace := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if storagePermOK() {
			break
		}
		if !asked && time.Now().After(grace) {
			if p := pickReqPath(); p != "" {
				_ = os.WriteFile(p, []byte("3"), 0o644)
			}
			asked = true
		}
		time.Sleep(time.Second)
	}
	if !storagePermOK() && !sdcardReadable() {
		return nil
	}
	var files []string
	_ = filepath.WalkDir("/sdcard", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch strings.ToLower(d.Name()) {
			case "android", "dcim", "roms", "retroarch", "pictures", "movies", ".thumbnails":
				return filepath.SkipDir
			}
			if strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if audioExts[strings.ToLower(filepath.Ext(d.Name()))] {
			files = append(files, path)
		}
		return nil
	})
	println("SDCARDSCAN", len(files))
	return files
}

// waitPicked aguarda picked.txt e adiciona as faixas à playlist principal.
func (ui *uiState) waitPicked() {
	if !safPick(false) {
		return
	}
	go func() {
		files := pickedFiles()
		if len(files) == 0 {
			return
		}
		ui.plMain.addTracks(files)
		ui.mu.Lock()
		open := ui.plMain.plOpen
		ui.mu.Unlock()
		if !open {
			ui.plMain.toggle()
		}
	}()
}

// wallImg é o wallpaper exportado pela GioActivity (filesDir/wallpaper.jpg).
// A SurfaceView do Android é opaca e o MIUI bloqueia o backdrop translúcido —
// desenhar o wallpaper manualmente é o substituto da "transparência".
var (
	wallImg   *image.RGBA
	wallFrame int
	wallCache sync.Map // image.Point{w,h} -> *image.RGBA (cover-crop)
)

func androidWallpaper() *image.RGBA {
	if wallImg != nil {
		return wallImg
	}
	wallFrame++
	if wallFrame%30 != 0 { // tenta a cada ~30 frames até o Java gravar
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	// 1) wallpaper.jpg — exportação direta (precisa permissão de storage,
	// que o Android 14+ nega; mantido p/ tentativas)
	if f, err := os.Open(filepath.Join(home, "wallpaper.jpg")); err == nil {
		im, _, derr := image.Decode(f)
		f.Close()
		if derr == nil {
			b := im.Bounds()
			wallImg = image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
			draw.Draw(wallImg, wallImg.Bounds(), im, b.Min, draw.Src)
			return wallImg
		}
	}
	// 2) wallcolors.txt — paleta do wallpaper via WallpaperColors
	// (sem permissão de bitmap); geramos um gradiente vertical
	if b, err := os.ReadFile(filepath.Join(home, "wallcolors.txt")); err == nil {
		wallImg = androidGradFromColors(string(b))
		if wallImg != nil {
			return wallImg
		}
	}
	return nil
}

// androidGradFromColors gera um RGBA 360×640 com gradiente vertical
// usando as 3 cores "r,g,b" (uma por linha) exportadas pela Activity.
func androidGradFromColors(txt string) *image.RGBA {
	var cols [3]color.NRGBA
	n := 0
	for _, ln := range strings.Split(txt, "\n") {
		var r, g, b int
		if _, err := fmt.Sscanf(ln, "%d,%d,%d", &r, &g, &b); err != nil {
			continue
		}
		if n < 3 {
			cols[n] = color.NRGBA{R: uint8(r), G: uint8(g), B: uint8(b), A: 0xff}
			n++
		}
	}
	if n == 0 {
		return nil
	}
	for ; n < 3; n++ {
		cols[n] = cols[0]
	}
	const w, h = 360, 640
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		// topo = cor1, meio = cor2, base = cor3 (suavizado por segmento)
		var c color.NRGBA
		switch {
		case y < h/2:
			t := float64(y) / float64(h/2)
			c = lerpNRGBA(cols[0], cols[1], t)
		default:
			t := float64(y-h/2) / float64(h-h/2)
			c = lerpNRGBA(cols[1], cols[2], t)
		}
		for x := 0; x < w; x++ {
			out.Set(x, y, c)
		}
	}
	return out
}

func lerpNRGBA(a, b color.NRGBA, t float64) color.NRGBA {
	l := func(x, y uint8) uint8 {
		return uint8(float64(x)*(1-t) + float64(y)*t + 0.5)
	}
	return color.NRGBA{R: l(a.R, b.R), G: l(a.G, b.G), B: l(a.B, b.B), A: 0xff}
}

// androidWallpaperCover devolve o wallpaper escalado p/ cobrir dw×dh
// (recorte central), cacheado por tamanho.
func androidWallpaperCover(w *image.RGBA, dw, dh int) *image.RGBA {
	key := image.Pt(dw, dh)
	if v, ok := wallCache.Load(key); ok {
		return v.(*image.RGBA)
	}
	bw, bh := w.Bounds().Dx(), w.Bounds().Dy()
	sc := float64(dw) / float64(bw)
	if float64(dh)/float64(bh) > sc {
		sc = float64(dh) / float64(bh)
	}
	sw, sh := int(float64(bw)*sc)+1, int(float64(bh)*sc)+1
	tmp := image.NewRGBA(image.Rect(0, 0, sw, sh))
	xdraw.CatmullRom.Scale(tmp, tmp.Bounds(), w, w.Bounds(), xdraw.Over, nil)
	x0, y0 := (sw-dw)/2, (sh-dh)/2
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	out := image.NewRGBA(image.Rect(0, 0, dw, dh))
	draw.Draw(out, out.Bounds(), tmp, image.Pt(x0, y0), draw.Src)
	wallCache.Store(key, out)
	return out
}

// layoutAndroid desenha tudo na janela única do Android:
// player no topo (centralizado) e UM painel na área livre abaixo.
// Coordenadas internas são "lógicas" (px/s) — a affine escala tudo.
func (ui *uiState) layoutAndroid(gtx layout.Context, e app.FrameEvent) {
	W, H := e.Size.X, e.Size.Y
	// desconta a barra de navegação: e.Size cobre a janela inteira,
	// mas o conteúdo não pode ultrapassar o limite visível da tela
	if b := e.Insets.Bottom; b > 0 {
		H -= int(float32(b) * e.Metric.PxPerDp)
	}

	// o player ocupa toda a extensão horizontal: escala = largura/275
	// (fracionária — sprites escalam junto, sem sobra nas laterais)
	s := float32(W) / 275
	if s < 1 {
		s = 1
	}
	op.Affine(f32.Affine2D{}.Scale(f32.Pt(0, 0), f32.Pt(s, s))).Add(gtx.Ops)

	lw := int(float32(W) / s)
	lh := int(float32(H) / s)

	// fundo da janela = cor do pixel (140,105) do MAIN.png do tema
	// corrente; fallback = cor sólida escura
	bgR := image.Rect(0, 0, lw, lh)
	bgc := color.NRGBA{R: 0x14, G: 0x14, B: 0x18, A: 0xff}
	if main := ui.skin.Load().Get("MAIN"); main != nil {
		if b := main.Bounds(); b.Dx() > 140 && b.Dy() > 105 {
			r, g, bl, a := main.At(140, 105).RGBA()
			bgc = color.NRGBA{R: uint8(r >> 8), G: uint8(g >> 8),
				B: uint8(bl >> 8), A: uint8(a >> 8)}
		}
	}
	paint.FillShape(gtx.Ops, bgc, clip.Rect(bgR).Op())

	pw, ph := 275, 107 // Android: player sempre aberto, tamanho único
	ox := (lw - pw) / 2
	if ox < 0 {
		ox = 0
	}

	mk := func(w, h int) layout.Context {
		c := gtx
		c.Constraints = layout.Constraints{Max: image.Pt(w, h)}
		// desktop assume 1px por dp/sp; no Android a densidade (~3x)
		// inflaria todos os textos/insets — forçamos 1:1 lógico
		c.Metric = unit.Metric{PxPerDp: 1, PxPerSp: 1}
		return c
	}

	// ---- player no topo ----
	poff := op.Offset(image.Pt(ox, 0)).Push(gtx.Ops)
	ui.layoutMain(mk(pw, ph))
	poff.Pop()

	// overlay desligado: a janela overlay some, então o flash vermelho
	// do toggle é desenhado aqui, contornando o player (só ~450ms —
	// com o overlay ligado a borda dele já aparece na janela overlay)
	if !ui.ovlOpen.Load() {
		ui.ovlStateBorder(gtx, image.Rect(ox, 0, ox+pw, ph))
	}

	// ---- área do painel: resto da tela abaixo do player ----
	top := ph
	avail := lh - top
	if avail <= 0 {
		return
	}
	// Android: painéis expandem p/ todo o espaço livre abaixo do player;
	// exceção = EQ, que mantém o tamanho fixo 275x116
	hasPanel := ui.panelPL != nil || ui.panelKind != panelNone
	if !hasPanel && !ui.confirmOpen {
		return
	}

	// clip impede o painel de invadir a área do player
	cc := clip.Rect(image.Rect(0, top, lw, lh)).Push(gtx.Ops)
	poff2 := op.Offset(image.Pt(0, top)).Push(gtx.Ops)

	// EQ (quando ligado) fica colado no player; Playlist/Menu ocupam
	// o restante abaixo dele
	eqH := 0
	if ui.panelKind == panelEQ {
		eqH = 116
		eoff := op.Offset(image.Pt((lw-275)/2, 0)).Push(gtx.Ops)
		ui.layoutEQ(mk(275, 116))
		eoff.Pop()
	}
	rest := avail - eqH
	if rest <= 0 {
		return
	}
	poff3 := op.Offset(image.Pt(0, eqH)).Push(gtx.Ops)
	switch {
	case ui.panelPL != nil:
		ui.panelPL.layoutPL(mk(lw, rest))
	case ui.panelKind == panelMenu:
		// menu ocupa todo o espaço livre abaixo do player
		ui.layoutMenu(mk(lw, rest))
	}
	poff3.Pop()

	// confirmação: overlay centralizado sobre o painel
	if ui.confirmOpen {
		cx := (lw - 250) / 2
		cy := (avail - 80) / 2
		if cx < 0 {
			cx = 0
		}
		if cy < 0 {
			cy = 0
		}
		coff := op.Offset(image.Pt(cx, cy)).Push(gtx.Ops)
		ui.layoutConfirm(mk(250, 80))
		coff.Pop()
	}

	poff2.Pop()
	cc.Pop()
}
