package native

import (
	"image"
	"image/color"
	"math"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"

	"gioui.org/app"
	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/io/system"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"

	"sfrega/internal/language"
	"sfrega/internal/skins"
	"sfrega/internal/spectrum"
)

// Janela de menu (File / Always on top / Config>Language / About),
// aberta pelo ícone de onda do winshade. Visual de menu clássico de
// janela: titlebar da skin + itens claros com hover azul + scrollbar.

const (
	menuRowH = 17
	menuSepH = 8
)

var (
	colMenuBg     = color.NRGBA{R: 0xEC, G: 0xE9, B: 0xD8, A: 0xFF}
	colMenuText   = color.NRGBA{R: 0x20, G: 0x20, B: 0x20, A: 0xFF}
	colMenuDim    = color.NRGBA{R: 0x7A, G: 0x7A, B: 0x72, A: 0xFF}
	colMenuHover  = color.NRGBA{R: 0x31, G: 0x6A, B: 0xC5, A: 0xFF}
	colMenuHiText = color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
	colMenuSep    = color.NRGBA{R: 0xAC, G: 0xA8, B: 0x99, A: 0xFF}
	colMenuSepHi  = color.NRGBA{R: 0xFF, G: 0xFF, B: 0xF0, A: 0xFF}
	colMenuFrame  = color.NRGBA{R: 0x40, G: 0x40, B: 0x40, A: 0xFF}
	colMenuTrack  = color.NRGBA{R: 0xD0, G: 0xCC, B: 0xBC, A: 0xFF}
	colMenuThumb  = color.NRGBA{R: 0x9A, G: 0x96, B: 0x86, A: 0xFF}
	colMenuThumbD = color.NRGBA{R: 0x5A, G: 0x7A, B: 0x9A, A: 0xFF}
	colMenuUpd    = color.NRGBA{R: 0xB0, G: 0x20, B: 0x20, A: 0xFF}
	colMenuDl     = color.NRGBA{R: 0x1E, G: 0x8E, B: 0x46, A: 0xFF}
	colMenuDlHi   = color.NRGBA{R: 0x2E, G: 0xA8, B: 0x58, A: 0xFF}
)

// dlIconCache guarda o sprite de download já com o preto transparente
// (chave = imagem fonte do skin).
var dlIconCache sync.Map // *image.RGBA -> *image.RGBA

// dlIcon devolve o sprite com fundo preto tornado transparente.
func dlIcon(src *image.RGBA) *image.RGBA {
	if v, ok := dlIconCache.Load(src); ok {
		return v.(*image.RGBA)
	}
	out := image.NewRGBA(src.Bounds())
	for y := src.Bounds().Min.Y; y < src.Bounds().Max.Y; y++ {
		for x := src.Bounds().Min.X; x < src.Bounds().Max.X; x++ {
			p := src.RGBAAt(x, y)
			if p.R < 40 && p.G < 40 && p.B < 40 {
				continue // preto -> transparente
			}
			out.SetRGBA(x-src.Bounds().Min.X, y-src.Bounds().Min.Y, p)
		}
	}
	dlIconCache.Store(src, out)
	return out
}

// mrow é uma linha do menu: item, separador ou pai de submenu.
type mrow struct {
	label   string
	indent  int
	kind    int // 0=item, 1=check, 2=pai (seta)
	sep     bool
	checked bool
	hot     bool // linha com feedback de "atualizando" (fundo vermelho)
	top     bool // navegação da loja: desenhada acima do grid de fotos
	icon    string
	iconSrc image.Rectangle // sprite no lugar do label (ex.: voltar da loja)
	iconTxt string          // texto desenhado sobre o sprite (fonte TEXT.png)
	extras  []*mrow         // botões extras no fim da linha (mesmas características)
	act     func()
	onDbl   func() // duplo-clique (tem precedência sobre act)
}

// toggleMenu abre/fecha a janela de menu.
func (ui *uiState) toggleMenu() {
	ui.mu.Lock()
	defer ui.mu.Unlock()
	if androidUI() {
		if ui.panelKind == panelMenu {
			ui.panelKind = panelNone
			ui.menuOpen = false
			ui.menuAbout, ui.menuFile, ui.menuCfg, ui.menuLang = false, false, false, false
			ui.menuSkins, ui.menuCnt, ui.menuSpec = false, false, false
			ui.menuStore = false
			ui.menuScroll = 0
		} else {
			ui.closeAllPanels()
			ui.panelKind = panelMenu
			ui.menuOpen = true
		}
		saveOpenWindows(ui.eqOpen, ui.plMain.plOpen, ui.menuOpen, ui.plRadio.plOpen, ui.plVideo.plOpen)
		ui.invalidateMain()
		return
	}
	if ui.winMenu == nil {
		ui.menuScale = ui.mainScale
		w := new(app.Window)
		w.Option(
			app.Title("Menu"),
			app.Decorated(false),
			app.Size(unit.Dp(275*ui.menuScale), unit.Dp(232*ui.menuScale)),
		)
		ui.winMenu = w
		ui.menuOpen = true
		saveOpenWindows(ui.eqOpen, ui.plMain.plOpen, true, ui.plRadio.plOpen, ui.plVideo.plOpen)
		go ui.menuPlaceLoop()
		go ui.menuLoop()
		return
	}
	ui.menuOpen = false
	saveOpenWindows(ui.eqOpen, ui.plMain.plOpen, false, ui.plRadio.plOpen, ui.plVideo.plOpen)
	ui.winMenu.Perform(system.ActionClose)
	ui.winMenu = nil
}

// closeMenu fecha a janela de menu com segurança (winMenu pode já ter sido
// anulado pelo DestroyEvent enquanto um frame ainda renderiza).
func (ui *uiState) closeMenu() {
	if androidUI() {
		ui.mu.Lock()
		if ui.panelKind == panelMenu {
			ui.panelKind = panelNone
			ui.menuOpen = false
			saveOpenWindows(ui.eqOpen, ui.plMain.plOpen, false, ui.plRadio.plOpen, ui.plVideo.plOpen)
		}
		ui.mu.Unlock()
		ui.invalidateMain()
		return
	}
	ui.mu.Lock()
	w := ui.winMenu
	ui.mu.Unlock()
	if w != nil {
		w.Perform(system.ActionClose)
	}
}

// menuPlaceLoop posiciona a janela 50px abaixo do player assim que ela
// aparece no WM.
func (ui *uiState) menuPlaceLoop() {
	for i := 0; i < 60; i++ {
		if wmBelow("Menu", "sfrega", 50) {
			return
		}
		select {
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// menuLoop é o loop de eventos da janela de menu.
func (ui *uiState) menuLoop() {
	var ops op.Ops
	w := ui.winMenu
	for {
		switch e := w.Event().(type) {
		case app.DestroyEvent:
			wmSaveGeometry()
			ui.mu.Lock()
			ui.winMenu = nil
			ui.menuOpen = false
			delete(ui.ontopDone, "Menu")
			saveOpenWindows(ui.eqOpen, ui.plMain.plOpen, false, ui.plRadio.plOpen, ui.plVideo.plOpen)
			ui.mu.Unlock()
			ui.menuAbout = false
			ui.menuFile = false
			ui.menuCfg = false
			ui.menuLang = false
			ui.menuSkins = false
			ui.menuCnt = false
			ui.menuSpec = false
			ui.menuStore = false
			ui.menuScroll = 0
			return
		case app.FrameEvent:
			gtx := app.NewContext(&ops, e)
			sc := ui.menuScale
			if sc < 1 {
				sc = 1
			}
			// tamanho real da janela (pode ter sido redimensionada)
			gtx = beginScaledFrame(gtx, sc, image.Pt(
				gtx.Constraints.Max.X/sc, gtx.Constraints.Max.Y/sc))
			ui.layoutMenu(gtx)
			e.Frame(gtx.Ops)
		}
	}
}

// layoutMenu desenha a janela de menu: cópia fiel da janela do player
// (MAIN.png + titlebar + botões), exceto o miolo — fundo azul escuro.
func (ui *uiState) layoutMenu(gtx layout.Context) {
	R := func(x, y, w, h int) image.Rectangle { return image.Rect(x, y, x+w, y+h) }
	winW := gtx.Constraints.Max.X
	winH := gtx.Constraints.Max.Y
	if winW < 200 {
		winW = 200
	}
	if winH < 120 {
		winH = 120
	}

	ui.spr(gtx, "MAIN", R(0, 0, 275, 107), R(0, 0, winW, 107))
	// altura variável: estica laterais e base com as bordas do MAIN
	ui.spr(gtx, "MAIN", R(0, 0, 2, 107), R(0, 107, 2, winH-10))
	ui.spr(gtx, "MAIN", R(273, 0, 2, 107), R(winW-2, 107, 2, winH-10))
	ui.spr(gtx, "MAIN", R(0, 97, 275, 10), R(0, winH-10, winW, 10))
	ui.spr(gtx, "TITLEBAR", R(20, 0, 222, 11), R(47, 0, winW-6, 11))
	ui.spr(gtx, "TITLEBAR", R(6, 3, 9, 9), R(0, 0, 9, 9))

	dragArea(gtx, R(16, 0, winW-47, 11))
	dragAreaX11(gtx, R(16, 0, winW-47, 11), nil, dragTagMenu)
	if ui.spriteBtn(gtx, &ui.btnMenuMin, "TITLEBAR", R(winW-31, 3, 9, 9),
		R(9, 0, 9, 9), R(9, 9, 9, 9)) {
		minimizeWindow(ui.winMenu)
	}
	if ui.spriteBtn(gtx, &ui.btnMenuSize, "TITLEBAR", R(winW-21, 3, 9, 9),
		R(0, 18, 9, 9), R(9, 18, 9, 9)) {
		ui.mu.Lock()
		w := ui.winMenu
		ui.mu.Unlock()
		if w != nil {
			toggleWindowScale(&ui.menuScale, w, unit.Dp(275), unit.Dp(116))
		}
	}
	if ui.spriteBtn(gtx, &ui.btnMenuClose, "TITLEBAR", R(winW-11, 3, 9, 9),
		R(18, 0, 9, 9), R(18, 9, 9, 9)) {
		ui.closeMenu()
	}

	// miolo: fundo azul escuro + itens de menu
	contentTop := 12
	contentBot := winH - 2
	if androidUI() {
		contentBot = winH - 12 // Android: margem inferior p/ nav bar
	}
	availH := contentBot - contentTop
	menuBg := color.NRGBA{R: 0x2D, G: 0x32, B: 0x42, A: 0xFF}
	if ui.plMain != nil {
		menuBg = ui.plMain.plBgColor()
	}
	fillRect(gtx.Ops, R(2, contentTop, winW-4, availH), menuBg)

	if ui.menuAbout {
		cs := clip.Rect(R(2, contentTop, winW-4, availH)).Push(gtx.Ops)
		ui.menuAboutPanel(gtx, winW, contentTop, availH, R)
		cs.Pop()
		ui.menuResizeGrip(gtx, winW, winH, R)
		return
	}

	rows := ui.menuRows()
	ui.mu.Lock()
	isStore := ui.menuStore
	ui.mu.Unlock()
	var thumbs []storeEntry
	if isStore {
		thumbs = ui.storeImages()
	}
	rowsH := 0
	topH := 0
	for _, r := range rows {
		h := menuRowH
		if r.sep {
			h = menuSepH
		}
		rowsH += h
		if r.top {
			topH += h
		}
	}
	// fileiras de texto à direita menos a margem do grid (cell 52px)
	rowRight := winW - 4
	cols := ui.storeCols()
	gridH := storeGridH(len(thumbs), rowRight-12, cols)
	totalH := gridH + rowsH
	needBar := totalH > availH
	if needBar {
		// com scrollbar o rowRight encolhe -> recalcula a grade
		rowRight = winW - 17
		gridH = storeGridH(len(thumbs), rowRight-12, cols)
		totalH = gridH + rowsH
		needBar = totalH > availH
	}
	maxScroll := totalH - availH
	if maxScroll < 0 {
		maxScroll = 0
	}
	if m := float32(maxScroll); ui.menuScroll > m {
		ui.menuScroll = m
	}
	if ui.menuScroll < 0 {
		ui.menuScroll = 0
	}

	// inércia do fling: continua rolando após soltar o dedo, com
	// decaimento exponencial; cada frame agenda o próximo até parar
	if ui.menuFlingV != 0 {
		now := time.Now()
		dt := now.Sub(ui.menuFlingT).Seconds()
		ui.menuFlingT = now
		if dt <= 0 {
			dt = 0.001
		} else if dt > 0.05 {
			dt = 0.05
		}
		before := ui.menuScroll
		ui.menuScrollDelta(ui.menuFlingV*float32(dt), maxScroll)
		if ui.menuScroll == before {
			ui.menuFlingV = 0 // atingiu o limite
		}
		ui.menuFlingV *= float32(math.Exp(-2.5 * dt))
		if math.Abs(float64(ui.menuFlingV)) < 30 {
			ui.menuFlingV = 0
		}
		if ui.menuFlingV != 0 && ui.winMenu != nil {
			ui.winMenu.Invalidate()
		}
	}

	// linhas repassam a roda do mouse para o scroll do menu
	for i := range ui.menuBtns {
		ui.menuBtns[i].scrollFn = func(dy float32) {
			ui.menuScrollDelta(-dy, maxScroll)
		}
		if androidUI() {
			ui.menuBtns[i].dragFn = func(_, dy float32) {
				ui.menuScrollDrag(dy, maxScroll)
			}
			ui.menuBtns[i].dragEnd = ui.menuFlingStart
		}
	}

	ui.menuWheel(gtx, R(2, contentTop, winW-4, availH), maxScroll)
	if androidUI() {
		ui.menuDragScroll(gtx, R(2, contentTop, winW-4, availH), maxScroll)
	}

	bi := 0
	// linhas "top" (botões de navegação da loja) ficam fixas no topo,
	// fora do scroll; grade e demais entradas rolam na área restante
	y := contentTop
	csTop := clip.Rect(R(2, contentTop, winW-4, topH)).Push(gtx.Ops)
	for _, row := range rows {
		if !row.top {
			continue
		}
		h := menuRowH
		if row.sep {
			h = menuSepH
		}
		ui.menuDrawRow(gtx, row, &bi, y, rowRight, R)
		y += h
	}
	csTop.Pop()
	y = contentTop + topH - int(ui.menuScroll)
	csBot := clip.Rect(R(2, contentTop+topH, winW-4, availH-topH)).Push(gtx.Ops)
	if gridH > 0 {
		ui.storeThumbGrid(gtx, R(4, y, rowRight-8, gridH-2), thumbs, maxScroll, R)
		y += gridH
	}
	for _, row := range rows {
		if row.top {
			continue
		}
		h := menuRowH
		if row.sep {
			h = menuSepH
		}
		if y+h > contentTop+topH && y < contentBot {
			ui.menuDrawRow(gtx, row, &bi, y, rowRight, R)
		}
		y += h
	}
	csBot.Pop()

	if needBar {
		ui.menuScrollbar(gtx, winW, contentTop, availH, totalH, maxScroll, R)
	}
	ui.menuResizeGrip(gtx, winW, winH, R)
}

// menuResizeGrip desenha o grip diagonal e registra o drag de resize
// da janela (canto inferior direito, como na playlist).
func (ui *uiState) menuResizeGrip(gtx layout.Context, winW, winH int,
	R func(int, int, int, int) image.Rectangle) {
	for i := 0; i < 3; i++ {
		p := clip.Path{}
		p.Begin(gtx.Ops)
		p.MoveTo(f32.Pt(float32(winW-15+i*4), float32(winH-3)))
		p.LineTo(f32.Pt(float32(winW-3), float32(winH-15+i*4)))
		paint.FillShape(gtx.Ops, colMenuThumb,
			clip.Stroke{Path: p.End(), Width: 1}.Op())
	}
	r := R(winW-18, winH-16, 18, 14)
	if r.Empty() {
		return
	}
	cs := clip.Rect(r).Push(gtx.Ops)
	event.Op(gtx.Ops, &ui.menuResTag)
	cs.Pop()
	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target: &ui.menuResTag,
			Kinds:  pointer.Press,
		})
		if !ok {
			break
		}
		e, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		if e.Kind == pointer.Press && e.Buttons == pointer.ButtonPrimary {
			sc := ui.menuScale
			if sc < 1 {
				sc = 1
			}
			go func() {
				wmResizeDrag("Menu", winW*sc, winH*sc, 220*sc, 140*sc)
			}()
		}
	}
}

// menuRows monta a lista visível de linhas conforme os submenus abertos.
func (ui *uiState) menuRows() []mrow {
	if ui.menuStore {
		return ui.storeRows()
	}
	var rows []mrow

	rows = append(rows, mrow{label: language.T("menu.file"), kind: 2,
		act: func() { ui.menuFile = !ui.menuFile }})
	if ui.menuFile {
		rows = append(rows, mrow{label: language.T("menu.file.exit"), indent: 1,
			act: func() {
				ui.closeMenu()
				if androidUI() {
					// ActionClose é no-op no Android: remove a flag do
					// overlay (senão ele volta no próximo boot) e sai.
					_ = os.Remove(ovlFlagPath())
					os.Exit(0)
				}
				ui.winMain.Perform(system.ActionClose)
			}})
	}
	rows = append(rows, mrow{label: language.T("menu.ontop"), kind: 1,
		act: func() {
			ui.mu.Lock()
			ui.alwaysOnTop = !ui.alwaysOnTop
			on := ui.alwaysOnTop
			ui.ontopDone = map[string]bool{}
			ui.mu.Unlock()
			saveOntop(on)
			for _, n := range ontopWinNames {
				wmOntop(n, on)
			}
		}})
	if androidUI() {
		rows = append(rows, mrow{label: "Overlay", act: func() { ui.toggleOverlay() }})
	}
	updLbl := language.T("menu.update_lists")
	ui.mu.Lock()
	updBusy := ui.updPhase != 0
	ui.mu.Unlock()
	if updBusy {
		updLbl = language.T("menu.updating")
	}
	rows = append(rows, mrow{label: updLbl, hot: true,
		act: func() { ui.startUpdateLists() }})
	rows = append(rows, mrow{label: language.T("menu.config"), kind: 2,
		act: func() { ui.menuCfg = !ui.menuCfg }})
	if ui.menuCfg {
		rows = append(rows, mrow{label: "Language", indent: 1, kind: 2,
			act: func() { ui.menuLang = !ui.menuLang }})
		if ui.menuLang {
			cur := language.Current()
			for _, l := range language.Available() {
				lbl := language.Name(l)
				code := l
				rows = append(rows, mrow{label: lbl, indent: 2,
					checked: l == cur,
					act:     func() { language.Set(code) }})
			}
		}
		rows = append(rows, mrow{label: language.T("menu.skins"), indent: 1, kind: 2,
			act: func() { ui.menuSkins = !ui.menuSkins }})
		if ui.menuSkins {
			curSkin := loadSkinSel()
			if curSkin == "" {
				curSkin = "padrao"
			}
			rows = append(rows, mrow{label: language.T("menu.default"), indent: 2,
				checked: curSkin == "padrao",
				act:     func() { ui.applySkin("padrao"); saveSkinSel("padrao") }})
			for _, n := range skins.WszNames() {
				code := n
				rows = append(rows, mrow{label: trMenuName("skin.", n), indent: 2,
					checked: code == curSkin,
					act:     func() { ui.applySkin(code); saveSkinSel(code) }})
			}
		}
		rows = append(rows, mrow{label: language.T("menu.counters"), indent: 1, kind: 2,
			act: func() { ui.menuCnt = !ui.menuCnt }})
		if ui.menuCnt {
			rows = append(rows, mrow{label: language.T("menu.counters.reset_shuffle"), indent: 2,
				act: func() { ui.openConfirm(1) }})
			rows = append(rows, mrow{label: language.T("menu.counters.reset_plays"), indent: 2,
				act: func() { ui.openConfirm(2) }})
			rows = append(rows, mrow{label: language.T("menu.counters.reset_tags"), indent: 2,
				act: func() { ui.openConfirm(3) }})
		}
		rows = append(rows, mrow{label: "Folders", indent: 1, kind: 2,
			act: func() { ui.menuFolders = !ui.menuFolders }})
		if ui.menuFolders {
			for _, d := range loadDirList("pldirs.txt") {
				dir := d
				rows = append(rows, mrow{label: dir, indent: 2,
					onDbl: func() {
						ui.mu.Lock()
						ui.confirmDir = dir
						ui.mu.Unlock()
						ui.openConfirm(4)
					}})
			}
		}
		rows = append(rows, mrow{label: language.T("menu.spectrum"), indent: 1, kind: 2,
			act: func() { ui.menuSpec = !ui.menuSpec }})
		if ui.menuSpec {
			cur := ui.specName
			if cur == "" {
				cur = "padrao"
			}
			rows = append(rows, mrow{label: language.T("menu.default"), indent: 2,
				checked: cur == "padrao",
				act:     func() { ui.applySpec("padrao"); saveSpecSel("padrao") }})
			for _, n := range spectrum.SpecNames() {
				code := n
				rows = append(rows, mrow{label: trMenuName("spec.", n), indent: 2,
					checked: code == cur,
					act:     func() { ui.applySpec(code); saveSpecSel(code) }})
			}
		}
	}
	rows = append(rows, mrow{label: language.T("menu.store"),
		act: func() { ui.openStore(storeURL()) }})
	rows = append(rows, mrow{label: language.T("menu.about"),
		act: func() { ui.menuAbout = true }})
	rows = append(rows, mrow{label: language.T("about.close"),
		act: func() { ui.closeMenu() }})
	return rows
}

// trMenuName traduz um nome de variante (skin/espectro) pela chave
// prefix+nome; sem tradução, mostra o nome original.
func trMenuName(prefix, n string) string {
	k := prefix + n
	if t := language.T(k); t != k {
		return t
	}
	return n
}

// menuDrawRow desenha uma linha do menu (item, separador ou pai).
func (ui *uiState) menuDrawRow(gtx layout.Context, row mrow, bi *int, y, rowRight int,
	R func(int, int, int, int) image.Rectangle) {
	if row.sep {
		mid := y + menuSepH/2
		fillRect(gtx.Ops, R(8, mid-1, rowRight-16, 1), colMenuSep)
		fillRect(gtx.Ops, R(8, mid, rowRight-16, 1), colMenuSepHi)
		return
	}
	if *bi >= len(ui.menuBtns) {
		return
	}
	b := &ui.menuBtns[*bi]
	(*bi)++
	rx, rw, rh := 4, rowRight-4, menuRowH
	hotA := float32(0)
	updPh, updEl := 0, float32(0)
	if row.hot {
		updPh, updEl = ui.updState()
		if updPh == 1 {
			hotA = updEl
			if hotA > 1 {
				hotA = 1
			}
		}
	}
	mainW := rw
	for _, ex := range row.extras {
		mainW -= ex.iconSrc.Dx() + 8
	}
	clicked := ui.button(gtx, b, R(rx, y, mainW, rh), func(gtx layout.Context, down bool) {
		lbl := row.label
		tx := colMenuHiText
		if row.hot && updPh == 2 {
			lbl = language.T("menu.updated")
			if math.Mod(float64(updEl)*4, 2) < 1 {
				tx = color.NRGBA{R: 0x00, G: 0xFF, B: 0x00, A: 0xFF}
			}
		}
		if hotA > 0 {
			c := colMenuUpd
			c.A = uint8(255 * hotA)
			fillRect(gtx.Ops, R(0, 0, mainW, rh), c)
		} else if down || b.over {
			fillRect(gtx.Ops, R(0, 0, mainW, rh), colMenuHover)
		}
		if row.kind == 1 {
			ui.mu.Lock()
			on := ui.alwaysOnTop
			ui.mu.Unlock()
			if on {
				menuCheck(gtx, 10, rh/2, tx)
			}
		} else if row.checked {
			menuCheck(gtx, 10, rh/2, tx)
		}
		drewIcon := false
		if row.icon != "" {
			x := 20 + row.indent*16
			dst := image.Rect(x, 1, x+row.iconSrc.Dx(), 1+row.iconSrc.Dy())
			drewIcon = ui.menuIconBtn(gtx, row.icon, row.iconSrc, row.iconTxt, dst)
		}
		if row.hot && updPh == 1 {
			ui.menuSpinner(gtx, image.Pt(10, rh/2), updEl)
		}
		if !drewIcon {
			ui.plTextAt(gtx, lbl, tx, image.Pt(20+row.indent*16, 2))
		}
		if row.kind == 2 {
			menuArrow(gtx, mainW-14, rh/2, tx)
		}
	})
	if clicked {
		if row.onDbl != nil {
			now := time.Now()
			if now.Sub(b.lastClick) < 500*time.Millisecond {
				b.lastClick = time.Time{}
				row.onDbl()
			} else {
				b.lastClick = now
			}
		} else {
			row.act()
		}
	}
	if len(row.extras) > 0 && !row.sep {
		bx := rx + mainW + 8
		for _, ex := range row.extras {
			if *bi >= len(ui.menuBtns) {
				break
			}
			eb := &ui.menuBtns[*bi]
			(*bi)++
			ew := ex.iconSrc.Dx()
			exPtr := ex
			eclicked := ui.button(gtx, eb, R(bx, y, ew, rh),
				func(gtx layout.Context, down bool) {
					if down || eb.over {
						fillRect(gtx.Ops, R(0, 0, ew, rh), colMenuHover)
					}
					ui.menuIconBtn(gtx, exPtr.icon, exPtr.iconSrc, exPtr.iconTxt,
						image.Rect(0, 1, ew, 1+exPtr.iconSrc.Dy()))
				})
			if eclicked && exPtr.act != nil {
				exPtr.act()
			}
			bx += ew + 8
		}
	}
}

// menuIconBtn pinta um botão-ícone: fundo na cor do pixel (20,20) do
// sprite, o recorte (1,16)-(46,29) por cima e o texto do atlas TEXT.png
// centralizado. Sem iconTxt, desenha apenas o sprite iconSrc.
func (ui *uiState) menuIconBtn(gtx layout.Context, icon string, src image.Rectangle,
	txt string, dst image.Rectangle) bool {
	if txt != "" {
		if p := ui.skin.Load().Spr(icon, image.Rect(20, 20, 21, 21)); p != nil {
			r, g, b, a := p.RGBAAt(0, 0).RGBA()
			fillRect(gtx.Ops, dst,
				color.NRGBA{R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: uint8(a >> 8)})
		}
		ui.sprFit(gtx, icon, image.Rect(1, 16, 46, 29), dst)
		ui.textGlyphs(gtx, txt, dst)
		return true
	}
	if ui.skin.Load().Spr(icon, src) == nil {
		return false
	}
	ui.sprFit(gtx, icon, src, dst)
	return true
}

// startUpdateLists dispara o re-scan das listas com feedback visual:
// fade-in de 1s no item "Update lists", espera o scan e fade-out de 1s.
func (ui *uiState) startUpdateLists() {
	ui.mu.Lock()
	if ui.updPhase != 0 {
		ui.mu.Unlock()
		return
	}
	ui.updPhase = 1
	ui.updT0 = time.Now()
	ui.mu.Unlock()
	go func() {
		ui.updateAllLists()
		ui.mu.Lock()
		ui.updPhase = 2
		ui.updT0 = time.Now()
		ui.mu.Unlock()
	}()
}

// updState devolve (fase, segundos desde o início da fase) do feedback do
// item Update lists: 1 = scan em andamento, 2 = "tudo atualizado" (2s de
// blink verde), 0 = idle.
func (ui *uiState) updState() (int, float32) {
	ui.mu.Lock()
	defer ui.mu.Unlock()
	if ui.updPhase == 0 {
		return 0, 0
	}
	el := float32(time.Since(ui.updT0).Seconds())
	if ui.updPhase == 1 {
		return 1, el
	}
	if el > 2 {
		ui.updPhase = 0
		return 0, 0
	}
	return 2, el
}

// menuSpinner desenha um spinner de 8 pontos na cor de fonte da skin
// usado durante o scan do Update lists.
func (ui *uiState) menuSpinner(gtx layout.Context, c image.Point, el float32) {
	const n = 8
	head := int(el*12) % n
	tc := ui.skinTextColor()
	for i := 0; i < n; i++ {
		d := (i - head + n) % n
		a := 255 - d*28
		if a < 30 {
			a = 30
		}
		ang := float64(i) * math.Pi / 4
		x := c.X + int(math.Round(4*math.Cos(ang)))
		y := c.Y + int(math.Round(4*math.Sin(ang)))
		fillRect(gtx.Ops, image.Rect(x-1, y-1, x+1, y+1),
			color.NRGBA{R: tc.R, G: tc.G, B: tc.B, A: uint8(a)})
	}
}

// menuScrollDelta aplica um delta de scroll com clamp em [0, maxScroll].
func (ui *uiState) menuScrollDelta(d float32, maxScroll int) {
	ui.menuScroll += d
	if ui.menuScroll < 0 {
		ui.menuScroll = 0
	}
	if m := float32(maxScroll); ui.menuScroll > m {
		ui.menuScroll = m
	}
}

// menuScrollDrag aplica o delta de um arraste de dedo de forma suave:
// acumula a fração sub-pixel para não perder movimento entre eventos.
func (ui *uiState) menuScrollDrag(dy float32, maxScroll int) {
	ui.menuFlingV = 0 // novo toque cancela a inércia
	// EMA da velocidade do dedo (px/s de scroll) para o fling no release
	now := time.Now()
	if !ui.menuVelT.IsZero() {
		if dt := now.Sub(ui.menuVelT).Seconds(); dt > 0.001 && dt < 0.5 {
			ui.menuVelY = ui.menuVelY*0.6 + (-dy/float32(dt))*0.4
		}
	}
	ui.menuVelT = now
	ui.menuScrollDelta(-dy, maxScroll)
}

// menuFlingStart converte a velocidade medida do dedo em inércia de
// scroll; chamada no Release de qualquer área de drag do menu.
func (ui *uiState) menuFlingStart() {
	v := ui.menuVelY
	if v > 4000 {
		v = 4000
	} else if v < -4000 {
		v = -4000
	}
	ui.menuFlingV = v
	ui.menuVelY, ui.menuVelT = 0, time.Time{}
	if v != 0 {
		ui.menuFlingT = time.Now()
		if ui.winMenu != nil {
			ui.winMenu.Invalidate()
		}
	}
}

// menuDragScroll permite arrastar o conteúdo do menu com o dedo
// (Android): registrado antes das linhas, que têm precedência nos
// próprios retângulos; áreas vazias caem nesta zona.
func (ui *uiState) menuDragScroll(gtx layout.Context, r image.Rectangle, maxScroll int) {
	if r.Empty() {
		return
	}
	cs := clip.Rect(r).Push(gtx.Ops)
	event.Op(gtx.Ops, &ui.menuDragTag)
	cs.Pop()
	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target: &ui.menuDragTag,
			Kinds:  pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel,
		})
		if !ok {
			break
		}
		e, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		switch e.Kind {
		case pointer.Press:
			ui.menuDragY = e.Position.Y
			ui.menuDragDown = true
		case pointer.Drag:
			if !ui.menuDragDown {
				continue
			}
			dy := e.Position.Y - ui.menuDragY
			ui.menuDragY = e.Position.Y
			ui.menuScrollDrag(dy, maxScroll)
		case pointer.Release:
			ui.menuDragDown = false
			ui.menuFlingStart()
		case pointer.Cancel:
			ui.menuDragDown = false
			ui.menuFlingV = 0
			ui.menuVelY, ui.menuVelT = 0, time.Time{}
		}
	}
}

// menuWheel rola a lista com a roda do mouse.
func (ui *uiState) menuWheel(gtx layout.Context, r image.Rectangle, maxScroll int) {
	cs := clip.Rect(r).Push(gtx.Ops)
	event.Op(gtx.Ops, &ui.menuWheelTag)
	cs.Pop()
	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target:  &ui.menuWheelTag,
			Kinds:   pointer.Scroll,
			ScrollX: pointer.ScrollRange{Min: -1 << 30, Max: 1 << 30},
			ScrollY: pointer.ScrollRange{Min: -1 << 30, Max: 1 << 30},
		})
		if !ok {
			break
		}
		e, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		ui.menuScrollDelta(-e.Scroll.Y*wheelMul, maxScroll)
	}
}

// storeCols retorna as colunas do grid da loja: 1 dentro de spectrum/,
// 2 nos demais diretórios.
func (ui *uiState) storeCols() int {
	ui.mu.Lock()
	cur := ui.storeCur
	ui.mu.Unlock()
	if strings.Contains(strings.ToLower(cur), "/spectrum/") {
		return 1
	}
	return 2
}

// storeGridH calcula a altura do grid de thumbnails (células de 80px).
func storeGridH(n, w, cols int) int {
	if n <= 0 {
		return 0
	}
	if cols < 1 {
		cols = 1
	}
	pitch := 182
	if cols == 1 {
		pitch = 107 // spectrum: caixas laranja com 10px de intervalo
	}
	rows := (n + cols - 1) / cols
	return rows*pitch + 4
}

// storeThumbGrid desenha as imagens do diretório da loja em grade.
// maxScroll é usado no drag das células (Android).
func (ui *uiState) storeThumbGrid(gtx layout.Context, area image.Rectangle,
	thumbs []storeEntry, maxScroll int, R func(int, int, int, int) image.Rectangle) {
	if area.Empty() || len(thumbs) == 0 {
		return
	}
	for len(ui.gridBtns) < len(thumbs) {
		ui.gridBtns = append(ui.gridBtns, uibtn{})
	}
	cols := ui.storeCols()
	const cellW = 119 // cx+36..cx+155
	for i, en := range thumbs {
		// coluna encostada: imgArea (cx+22) colada à borda esquerda da janela (x=2);
		// em spectrum/ (1 coluna) a coluna fica centrada na área
		cx := area.Min.X - 24 + (i%cols)*(cellW+5)
		if cols == 1 {
			cx = (area.Min.X+area.Max.X)/2 - 96
		}
		pitch := 182
		if cols == 1 {
			pitch = 107
		}
		cy := area.Min.Y + (i/cols)*pitch
		cell := image.Rect(cx+36, cy, cx+155, cy+177)
		if cols == 1 {
			// spectrum: caixa laranja +50px de cada lado, -40px em cima e embaixo
			cell = image.Rect(cx-14, cy+40, cx+205, cy+137)
		}
		if cell.Max.Y > area.Max.Y {
			break
		}
		fillRect(gtx.Ops, cell, colMenuBg)
		if cols == 1 {
			// borda laranja da célula (spectrum)
			orange := color.NRGBA{R: 0xFF, G: 0xA5, B: 0x00, A: 0xFF}
			fillRect(gtx.Ops, image.Rect(cell.Min.X, cell.Min.Y, cell.Max.X, cell.Min.Y+1), orange)
			fillRect(gtx.Ops, image.Rect(cell.Min.X, cell.Max.Y-1, cell.Max.X, cell.Max.Y), orange)
			fillRect(gtx.Ops, image.Rect(cell.Min.X, cell.Min.Y, cell.Min.X+1, cell.Max.Y), orange)
			fillRect(gtx.Ops, image.Rect(cell.Max.X-1, cell.Min.Y, cell.Max.X, cell.Max.Y), orange)
		}
		imgArea := image.Rect(cx+22, cy+2, cx+170, cy+150)
		if cols == 1 {
			// spectrum: imagem 13px acima, mais perto do topo da caixa laranja
			ia := cell.Inset(4)
			imgArea = image.Rect(ia.Min.X, ia.Min.Y-13, ia.Max.X, ia.Max.Y-13)
		}
		img := ui.storeThumb(en.url)
		cached, _ := storeImgCache.Load(en.url)
		failed := cached != nil && img == nil
		if img != nil {
			// fade-in de ~250ms a partir do primeiro frame com a imagem
			at, ok := storeFadeAt.Load(en.url)
			if !ok {
				at = time.Now()
				storeFadeAt.Store(en.url, at)
			}
			alpha := float32(time.Since(at.(time.Time)).Seconds() / 0.25)
			if alpha > 1 {
				alpha = 1
			}
			// quadro branco ajustado à imagem + 1px de borda
			dst := fitRect(img, imgArea)
			wb := dst.Inset(-1)
			op := paint.PushOpacity(gtx.Ops, alpha)
			fillRect(gtx.Ops, wb, color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF})
			if cols == 1 {
				// borda vermelha rente à caixa branca (spectrum)
				red := color.NRGBA{R: 0xFF, G: 0x00, B: 0x00, A: 0xFF}
				fillRect(gtx.Ops, image.Rect(wb.Min.X, wb.Min.Y, wb.Max.X, wb.Min.Y+1), red)
				fillRect(gtx.Ops, image.Rect(wb.Min.X, wb.Max.Y-1, wb.Max.X, wb.Max.Y), red)
				fillRect(gtx.Ops, image.Rect(wb.Min.X, wb.Min.Y, wb.Min.X+1, wb.Max.Y), red)
				fillRect(gtx.Ops, image.Rect(wb.Max.X-1, wb.Min.Y, wb.Max.X, wb.Max.Y), red)
			}
			blit(gtx, img, dst)
			op.Pop()
		} else if !failed {
			// carregando: área transparente + spinner girando
			storeSpinner(gtx, imgArea)
		}
		// botão DL: thumbs de skin (-thumb.png) ou qualquer imagem do
		// spectrum/ (preview .png -> baixa a pasta da variante)
		isThumb := strings.HasSuffix(en.name, "-thumb.png")
		if isThumb || (cols == 1 && isStoreImage(en.name)) {
			b := &ui.gridBtns[i]
			if androidUI() {
				b.dragFn = func(_, dy float32) {
					ui.menuScrollDrag(dy, maxScroll)
				}
				b.dragEnd = ui.menuFlingStart
			}
			br := R(cx+72, cy+154, 48, 16)
			if cols == 1 {
				// spectrum: dentro da caixa laranja, junto à base
				br = R(cx-10, cy+121, 48, 16)
			}
			st, _ := storeDlState.Load(en.url)
			lbl := "DL"
			switch st {
			case "busy":
				lbl = "..."
			case "done":
				lbl = "OK"
			}
			clicked := ui.button(gtx, b, br, func(gtx layout.Context, down bool) {
				c := colMenuHiText
				if down || b.over {
					fillRect(gtx.Ops, R(0, 0, 48, 16), colMenuDlHi)
				} else {
					fillRect(gtx.Ops, R(0, 0, 48, 16), colMenuDl)
				}
				if st == nil {
					// sprite de download (VIDEO 69,56-83,64, preto
					// transparente) no lugar do texto "DL"
					if spr := ui.skin.Load().Spr("VIDEO", image.Rect(69, 56, 83, 64)); spr != nil {
						blit(gtx, dlIcon(spr), image.Rect(17, 4, 31, 12))
					}
				} else {
					ui.plTextAt(gtx, lbl, c, image.Pt(20, 2))
				}
			})
			if clicked {
				if isThumb {
					ui.downloadSkin(en)
				} else {
					ui.downloadSpec(en)
				}
			}
		}
	}
}

// textGlyphCache guarda os glifos do TEXT.png já com o fundo
// preto tornado transparente (chave = rune sanitizado).
var textGlyphCache sync.Map // rune -> *image.RGBA

// textSanitize remove acentos (NFD + tira marcas combinantes + NFC):
// o atlas TEXT.png só tem letras base — acento viraria célula vazia
// e deixaria um buraco no texto.
func textSanitize(s string) string {
	out, _, err := transform.String(
		transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC), s)
	if err != nil {
		return s
	}
	return out
}

// textCellPos devolve (linha, coluna) do glifo de ch no grid documentado
// do TEXT.bmp do Winamp: linha 0 = A-Z + " @ espaço; linha 1 = 0-9 +
// pontuação; linha 2 = Å Ö Ä ? *. Letras são case-folded (um glifo só).
// (-1,-1) = sem célula (desenhado como avanço em branco).
func textCellPos(ch rune) (int, int) {
	switch {
	case ch >= 'a' && ch <= 'z':
		return 0, int(ch - 'a')
	case ch >= 'A' && ch <= 'Z':
		return 0, int(ch - 'A')
	case ch >= '0' && ch <= '9':
		return 1, int(ch - '0')
	}
	switch ch {
	case '"':
		return 0, 26
	case '@':
		return 0, 27
	case ' ':
		return 0, 30
	case '…':
		return 1, 10
	case '.':
		return 1, 11
	case ':':
		return 1, 12
	case '(':
		return 1, 13
	case ')':
		return 1, 14
	case '-':
		return 1, 15
	case '\'':
		return 1, 16
	case '!':
		return 1, 17
	case '_':
		return 1, 18
	case '+':
		return 1, 19
	case '\\':
		return 1, 20
	case '/':
		return 1, 21
	case '[', '<':
		return 1, 22
	case ']', '>':
		return 1, 23
	case '^':
		return 1, 24
	case '&':
		return 1, 25
	case '%':
		return 1, 26
	case ',':
		return 1, 27
	case '=':
		return 1, 28
	case '$':
		return 1, 29
	case '#':
		return 1, 30
	case 'Å', 'å':
		return 2, 0
	case 'Ö', 'ö':
		return 2, 1
	case 'Ä', 'ä':
		return 2, 2
	case '?':
		return 2, 3
	case '*':
		return 2, 4
	}
	return -1, -1
}

// textGlyph devolve o glifo 5x6 do atlas TEXT.png para ch (já sem
// acento), com as cores originais da skin. nil = sem célula.
func (ui *uiState) textGlyph(ch rune) *image.RGBA {
	if rs := []rune(textSanitize(string(ch))); len(rs) > 0 {
		ch = rs[0]
	} else {
		return nil
	}
	row, col := textCellPos(ch)
	if row < 0 {
		return nil
	}
	if v, ok := textGlyphCache.Load(ch); ok {
		return v.(*image.RGBA)
	}
	src := ui.skin.Load().Spr("TEXT", image.Rect(col*5, row*6, col*5+5, row*6+6))
	if src == nil {
		return nil
	}
	out := textGlyphOf(src)
	textGlyphCache.Store(ch, out)
	return out
}

// textCellBg devolve a cor mais frequente da célula 5x6 (o fundo).
func textCellBg(src *image.RGBA) (uint8, uint8, uint8) {
	type rgb struct{ r, g, b uint8 }
	freq := map[rgb]int{}
	for y := 0; y < 6; y++ {
		for x := 0; x < 5; x++ {
			p := src.RGBAAt(x, y)
			freq[rgb{p.R, p.G, p.B}]++
		}
	}
	var bg rgb
	best := -1
	for c, n := range freq {
		if n > best {
			best, bg = n, c
		}
	}
	return bg.r, bg.g, bg.b
}

// textGlyphOf devolve o glifo 5x6 com as cores originais do TEXT.bmp:
// pixels que diferem do fundo da célula mantêm sua cor (inclui o
// anti-aliasing da skin — ex.: rosa/vermelho em vez de verde fixo).
func textGlyphOf(src *image.RGBA) *image.RGBA {
	br, bg, bb := textCellBg(src)
	out := image.NewRGBA(image.Rect(0, 0, 5, 6))
	for y := 0; y < 6; y++ {
		for x := 0; x < 5; x++ {
			p := src.RGBAAt(x, y)
			dr := int(p.R) - int(br)
			dg := int(p.G) - int(bg)
			db := int(p.B) - int(bb)
			if dr*dr+dg*dg+db*db > 48*48 {
				out.Set(x, y, p)
			}
		}
	}
	return out
}

// textGlyphMaskOf extrai a máscara 5x6 de um glifo: a cor mais frequente
// da célula é o fundo; todo pixel que difere dela (distância > 48) é
// traço do glifo. Funciona com TEXT.bmp de qualquer skin (o glifo não
// é necessariamente verde).
func textGlyphMaskOf(src *image.RGBA) *image.RGBA {
	br, bg, bb := textCellBg(src)
	out := image.NewRGBA(image.Rect(0, 0, 5, 6))
	for y := 0; y < 6; y++ {
		for x := 0; x < 5; x++ {
			p := src.RGBAAt(x, y)
			dr := int(p.R) - int(br)
			dg := int(p.G) - int(bg)
			db := int(p.B) - int(bb)
			if dr*dr+dg*dg+db*db > 48*48 {
				out.Set(x, y, color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF})
			}
		}
	}
	return out
}

// skinTextColorCache guarda a cor de fonte derivada do TEXT.bmp de cada
// skin (média dos pixels de glifo — ex.: verde na padrão, rosa na 41).
var skinTextColorCache sync.Map // *skins.Skin -> color.NRGBA

// skinTextColor devolve a cor de fonte da skin ativa, calculada dos
// glifos do TEXT.bmp (região 5x6 das 3 primeiras fileiras). Fallback:
// verde clássico (#00FF00).
func (ui *uiState) skinTextColor() color.NRGBA {
	s := ui.skin.Load()
	if s == nil {
		return color.NRGBA{R: 0x00, G: 0xFF, B: 0x00, A: 0xFF}
	}
	if v, ok := skinTextColorCache.Load(s); ok {
		return v.(color.NRGBA)
	}
	c := skinTextColorOf(s)
	skinTextColorCache.Store(s, c)
	return c
}

func skinTextColorOf(s *skins.Skin) color.NRGBA {
	fallback := color.NRGBA{R: 0x00, G: 0xFF, B: 0x00, A: 0xFF}
	img := s.Get("TEXT")
	if img == nil {
		return fallback
	}
	b := img.Bounds()
	type rgb struct{ r, g, b uint8 }
	freq := map[rgb]int{}
	for cy := 0; cy < 3; cy++ {
		for cx := 0; cx < 31; cx++ {
			x0, y0 := b.Min.X+cx*5, b.Min.Y+cy*6
			if x0+4 >= b.Max.X || y0+5 >= b.Max.Y {
				continue
			}
			br, bg, bb := textCellBgRect(img, x0, y0)
			for y := y0; y < y0+6; y++ {
				for x := x0; x < x0+5; x++ {
					p := img.RGBAAt(x, y)
					dr := int(p.R) - int(br)
					dg := int(p.G) - int(bg)
					db := int(p.B) - int(bb)
					if dr*dr+dg*dg+db*db > 48*48 {
						freq[rgb{p.R, p.G, p.B}]++
					}
				}
			}
		}
	}
	var bg rgb
	best := 0
	for c, n := range freq {
		if n > best {
			best, bg = n, c
		}
	}
	if best == 0 {
		return fallback
	}
	return color.NRGBA{R: bg.r, G: bg.g, B: bg.b, A: 0xFF}
}

// textCellBgRect é textCellBg para uma célula em (x0,y0) de img.
func textCellBgRect(img *image.RGBA, x0, y0 int) (uint8, uint8, uint8) {
	type rgb struct{ r, g, b uint8 }
	freq := map[rgb]int{}
	for y := y0; y < y0+6; y++ {
		for x := x0; x < x0+5; x++ {
			p := img.RGBAAt(x, y)
			freq[rgb{p.R, p.G, p.B}]++
		}
	}
	var bg rgb
	best := -1
	for c, n := range freq {
		if n > best {
			best, bg = n, c
		}
	}
	return bg.r, bg.g, bg.b
}

// textWidth devolve a largura em px de s renderizado com os glifos do
// TEXT.png (avanço fixo de 5px por rune, células coladas).
func textWidth(s string) int {
	return utf8.RuneCountInString(textSanitize(s)) * 5
}

// textGlyphs desenha s com os glifos do TEXT.png a partir de x0,y0
// (avanço de 5px por caractere).
func (ui *uiState) textGlyphsAt(gtx layout.Context, s string, x0, y0 int) {
	x := x0
	for _, r := range textSanitize(s) {
		if g := ui.textGlyph(r); g != nil {
			blit(gtx, g, image.Rect(x, y0, x+5, y0+6))
			x += 5
			continue
		}
		x += ui.plFallbackChar(gtx, r, ui.skinTextColor(), image.Pt(x, y0-1))
	}
}

// textGlyphs desenha s centralizado em dst com os glifos do TEXT.png
// (5px de avanço por caractere).
func (ui *uiState) textGlyphs(gtx layout.Context, s string, dst image.Rectangle) {
	w := ui.plTextWidth(gtx, s)
	x := dst.Min.X + (dst.Dx()-w)/2
	y := dst.Min.Y + (dst.Dy()-6)/2
	ui.textGlyphsAt(gtx, s, x, y)
}

// textMaskCache guarda a máscara 5x6 de cada rune (branco com alfa nos
// pixels de glifo), extraída dos pixels verdes do TEXT.png.
var textMaskCache sync.Map // rune -> *image.RGBA

// glyphTintCache guarda o glifo já tingido por cor (chave rune+cor).
var glyphTintCache sync.Map // glyphTintKey -> *image.RGBA

type glyphTintKey struct {
	r rune
	c color.NRGBA
}

// textGlyphMask devolve a máscara 5x6 do glifo de ch (nil = sem célula).
func (ui *uiState) textGlyphMask(ch rune) *image.RGBA {
	if rs := []rune(textSanitize(string(ch))); len(rs) > 0 {
		ch = rs[0]
	} else {
		return nil
	}
	row, col := textCellPos(ch)
	if row < 0 {
		return nil
	}
	if v, ok := textMaskCache.Load(ch); ok {
		return v.(*image.RGBA)
	}
	src := ui.skin.Load().Spr("TEXT", image.Rect(col*5, row*6, col*5+5, row*6+6))
	if src == nil {
		return nil
	}
	out := textGlyphMaskOf(src)
	textMaskCache.Store(ch, out)
	return out
}

// textGlyphTint devolve o glifo 5x6 de ch tingido na cor c (nil = sem célula).
func (ui *uiState) textGlyphTint(ch rune, c color.NRGBA) *image.RGBA {
	if rs := []rune(textSanitize(string(ch))); len(rs) > 0 {
		ch = rs[0]
	} else {
		return nil
	}
	k := glyphTintKey{ch, c}
	if v, ok := glyphTintCache.Load(k); ok {
		return v.(*image.RGBA)
	}
	m := ui.textGlyphMask(ch)
	if m == nil {
		return nil
	}
	out := image.NewRGBA(image.Rect(0, 0, 5, 6))
	for y := 0; y < 6; y++ {
		for x := 0; x < 5; x++ {
			if m.RGBAAt(x, y).A > 0 {
				out.Set(x, y, c)
			}
		}
	}
	glyphTintCache.Store(k, out)
	return out
}

// plTextAt desenha s com os glifos 5x6 do TEXT.png na cor c, a partir de
// pos (mesma convenção de textAt: pos = topo da linha; +3 centraliza o
// glifo de 6px na linha de ~12px do texto vetorial). Acentos são
// removidos por textSanitize.
func (ui *uiState) plTextAt(gtx layout.Context, s string, c color.NRGBA, pos image.Point) {
	x := pos.X
	for _, r := range textSanitize(s) {
		if g := ui.textGlyphTint(r, c); g != nil {
			blit(gtx, g, image.Rect(x, pos.Y+3, x+5, pos.Y+9))
			x += 5
			continue
		}
		x += ui.plFallbackChar(gtx, r, c, image.Pt(x, pos.Y))
	}
}

// plFallbackSp é o corpo da fonte vetorial usada para runes sem célula
// no atlas TEXT.png (CJK, cirílico, árabe...).
const plFallbackSp = unit.Sp(8)

var plFallbackAdv sync.Map // rune -> int (px)

// plAdvOf devolve o avanço horizontal de um rune sem glifo: mede uma
// vez com a fonte vetorial e cacheia (o resultado não depende de cor).
func (ui *uiState) plAdvOf(gtx layout.Context, r rune) int {
	if v, ok := plFallbackAdv.Load(r); ok {
		return v.(int)
	}
	m := op.Record(gtx.Ops)
	paint.ColorOp{Color: color.NRGBA{A: 0xFF}}.Add(gtx.Ops)
	mat := m.Stop()
	rec := op.Record(gtx.Ops)
	ui.shapeMu.Lock()
	d := widget.Label{MaxLines: 1}.Layout(gtx, ui.shaper, ui.fontMenu, plFallbackSp, string(r), mat)
	ui.shapeMu.Unlock()
	_ = rec.Stop() // ops gravados no macro nunca são Add -> nada desenha
	w := d.Size.X
	if w <= 0 {
		w = 6
	}
	plFallbackAdv.Store(r, w)
	return w
}

// plFallbackChar desenha um rune sem glifo no atlas TEXT.png com a
// fonte vetorial e devolve o avanço horizontal em px.
func (ui *uiState) plFallbackChar(gtx layout.Context, r rune, c color.NRGBA, pos image.Point) int {
	w := ui.plAdvOf(gtx, r)
	ui.textAt(gtx, ui.fontMenu, plFallbackSp, string(r), c, image.Pt(pos.X, pos.Y-1))
	return w
}

// plTextWidth é textWidth ciente de glifos: runes cobertos pelo atlas
// avançam 5px; os demais usam a fonte vetorial (plAdvOf).
func (ui *uiState) plTextWidth(gtx layout.Context, s string) int {
	w := 0
	for _, r := range textSanitize(s) {
		if row, _ := textCellPos(r); row >= 0 {
			w += 5
		} else {
			w += ui.plAdvOf(gtx, r)
		}
	}
	return w
}

// plTextCtr desenha s centralizado em dst com os glifos do TEXT.png.
func (ui *uiState) plTextCtr(gtx layout.Context, s string, dst image.Rectangle, c color.NRGBA) {
	x := dst.Min.X + (dst.Dx()-ui.plTextWidth(gtx, s))/2
	y := dst.Min.Y + (dst.Dy()-6)/2
	ui.plTextAt(gtx, s, c, image.Pt(x, y-3))
}

// storeFadeAt marca quando cada thumb ficou pronta (fade-in).
var storeFadeAt sync.Map // url -> time.Time

// storeSpinner desenha um spinner de 8 pontos girando no centro de r.
func storeSpinner(gtx layout.Context, r image.Rectangle) {
	if r.Empty() {
		return
	}
	cx := float32(r.Min.X+r.Max.X) / 2
	cy := float32(r.Min.Y+r.Max.Y) / 2
	rad := float32(min(r.Dx(), r.Dy())) * 0.22
	if rad < 6 {
		rad = 6
	}
	phase := float64(time.Now().UnixMilli()%1000) / 1000 * 2 * math.Pi
	col := color.NRGBA{R: 0x40, G: 0x40, B: 0x40, A: 0xFF}
	for i := 0; i < 8; i++ {
		a := phase + float64(i)*math.Pi/4
		// rastro: pontos "atrás" do fase ficam mais apagados
		d := math.Mod(phase-float64(i)*math.Pi/4+2*math.Pi, 2*math.Pi)
		c := col
		c.A = uint8(40 + 215*math.Max(0, 1-d/(math.Pi/2)))
		x := int(cx + rad*float32(math.Cos(a)))
		y := int(cy + rad*float32(math.Sin(a)))
		fillRect(gtx.Ops, image.Rect(x-1, y-1, x+2, y+2), c)
	}
}

// fitRect calcula o retângulo de destino preservando a proporção
// (letterbox) dentro de box.
func fitRect(src image.Image, box image.Rectangle) image.Rectangle {
	sb := src.Bounds()
	sx, sy := float32(sb.Dx()), float32(sb.Dy())
	bx, by := float32(box.Dx()), float32(box.Dy())
	scale := bx / sx
	if sy*scale > by {
		scale = by / sy
	}
	dw, dh := int(sx*scale+0.5), int(sy*scale+0.5)
	return image.Rect(box.Min.X+(box.Dx()-dw)/2, box.Min.Y+(box.Dy()-dh)/2,
		box.Min.X+(box.Dx()+dw)/2, box.Min.Y+(box.Dy()+dh)/2)
}

// blitFit desenha src em box preservando a proporção (letterbox).
func blitFit(gtx layout.Context, src image.Image, box image.Rectangle) {
	sb := src.Bounds()
	if sb.Empty() || box.Empty() {
		return
	}
	blit(gtx, src, fitRect(src, box))
}

// menuScrollTo converte posição do thumb na barra para o offset de scroll.
func (ui *uiState) menuScrollTo(thumbY float32, top float32, availH, thumbH, maxScroll int) {
	maxT := float32(availH - thumbH)
	if maxT <= 0 || maxScroll <= 0 {
		return
	}
	ny := thumbY - top
	if ny < 0 {
		ny = 0
	}
	if ny > maxT {
		ny = maxT
	}
	ui.menuScroll = ny * float32(maxScroll) / maxT
}

// menuScrollbar desenha e processa a barra de rolagem vertical.
func (ui *uiState) menuScrollbar(gtx layout.Context, winW, top, availH, totalH, maxScroll int,
	R func(int, int, int, int) image.Rectangle) {
	sbX := winW - 13
	track := R(sbX, top, 9, availH)
	fillRect(gtx.Ops, track, colMenuTrack)
	fillRect(gtx.Ops, image.Rect(track.Min.X, track.Min.Y, track.Max.X, track.Min.Y+1), colMenuSepHi)
	fillRect(gtx.Ops, image.Rect(track.Min.X, track.Max.Y-1, track.Max.X, track.Max.Y), colMenuSep)

	thumbH := availH * availH / totalH
	if thumbH < 18 {
		thumbH = 18
	}
	if thumbH > availH {
		thumbH = availH
	}
	thumbY := top
	if maxScroll > 0 {
		thumbY = top + int(float32(availH-thumbH)*ui.menuScroll/float32(maxScroll))
	}
	thumbCol := colMenuThumb
	if ui.menuBarDown {
		thumbCol = colMenuThumbD
	}
	fillRect(gtx.Ops, R(sbX+1, thumbY, 7, thumbH), thumbCol)

	cs := clip.Rect(track).Push(gtx.Ops)
	event.Op(gtx.Ops, &ui.menuBarTag)
	cs.Pop()
	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target:  &ui.menuBarTag,
			Kinds:   pointer.Press | pointer.Drag | pointer.Release | pointer.Cancel | pointer.Scroll,
			ScrollX: pointer.ScrollRange{Min: -1 << 30, Max: 1 << 30},
			ScrollY: pointer.ScrollRange{Min: -1 << 30, Max: 1 << 30},
		})
		if !ok {
			break
		}
		e, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		switch e.Kind {
		case pointer.Press:
			ui.menuBarDown = true
			ui.menuBarGrab = float32(e.Position.Y) - float32(thumbY)
			if e.Position.Y < float32(thumbY) || e.Position.Y > float32(thumbY+thumbH) {
				ui.menuBarGrab = float32(thumbH) / 2
				ui.menuScrollTo(e.Position.Y-ui.menuBarGrab,
					float32(top), availH, thumbH, maxScroll)
			}
		case pointer.Drag:
			ui.menuScrollTo(e.Position.Y-ui.menuBarGrab,
				float32(top), availH, thumbH, maxScroll)
		case pointer.Scroll:
			ui.menuScrollDelta(-e.Scroll.Y*wheelMul, maxScroll)
		case pointer.Release, pointer.Cancel:
			ui.menuBarDown = false
		}
	}
}

// menuAboutPanel mostra o painel About no estilo do menu.
func (ui *uiState) menuAboutPanel(gtx layout.Context, winW, top, availH int,
	R func(int, int, int, int) image.Rectangle) {
	y := top + 8
	ui.plTextAt(gtx, language.T("about.title"), colMenuHiText, image.Pt(14, y+4))
	y += 20
	for _, ln := range strings.Split(language.T("about.body"), "\n") {
		ui.plTextAt(gtx, ln, colMenuHiText, image.Pt(14, y+1))
		y += 14
	}
	y += 8
	b := &ui.menuBtns[0]
	rx, rw, rh := 8, winW-16, menuRowH
	clicked := ui.button(gtx, b, R(rx, y, rw, rh), func(gtx layout.Context, down bool) {
		tx := colMenuHiText
		if down || b.over {
			fillRect(gtx.Ops, R(0, 0, rw, rh), colMenuHover)
		}
		ui.plTextAt(gtx, language.T("about.close"), tx, image.Pt(12, 2))
	})
	if clicked {
		ui.menuAbout = false
	}
}

// menuCheck desenha um checkmark vectorial.
func menuCheck(gtx layout.Context, cx, cy int, c color.NRGBA) {
	p := clip.Path{}
	p.Begin(gtx.Ops)
	p.MoveTo(f32.Pt(float32(cx-3), float32(cy)))
	p.LineTo(f32.Pt(float32(cx-1), float32(cy+2)))
	p.LineTo(f32.Pt(float32(cx+4), float32(cy-4)))
	paint.FillShape(gtx.Ops, c, clip.Stroke{Path: p.End(), Width: 1.8}.Op())
}

// menuArrow desenha a seta de submenu (triângulo pequeno à direita).
func menuArrow(gtx layout.Context, x, cy int, c color.NRGBA) {
	p := clip.Path{}
	p.Begin(gtx.Ops)
	p.MoveTo(f32.Pt(float32(x), float32(cy-3)))
	p.LineTo(f32.Pt(float32(x), float32(cy+3)))
	p.LineTo(f32.Pt(float32(x+4), float32(cy)))
	p.Close()
	paint.FillShape(gtx.Ops, c, clip.Outline{Path: p.End()}.Op())
}
