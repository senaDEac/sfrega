package native

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"sfrega/internal/language"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
)

// ---- playlists de rádios (grupos Rock/Pop/NewAge + personalizadas) ----
// Persistidas em configs/radioPlaylists.json.

// radioPlEntry é uma estação dentro de uma playlist de rádio.
type radioPlEntry struct {
	Name     string      `json:"name"`
	URL      string      `json:"url,omitempty"`
	Icon     string      `json:"icon,omitempty"`
	Guide    string      `json:"guide,omitempty"` // GuideId TuneIn (resolve ao tocar)
	Desc     string      `json:"desc,omitempty"`
	Subtitle string      `json:"subtitle,omitempty"`
	Pos      *[2]float32 `json:"pos,omitempty"`   // legado: fração do span do box (migra p/ pospx)
	PosPx    *[2]float32 `json:"pospx,omitempty"` // posição em px na canvas fixa de favoritos
}

// radioPick é a estação neutra usada pelo balão (catálogo ou busca).
type radioPick struct {
	Name     string
	URL      string
	Icon     string
	Guide    string
	Desc     string
	Subtitle string
}

// radioPopState é o balão de contexto de uma estação.
type radioPopState struct {
	x, y      int
	pick      radioPick
	mode      int // 0 = menu, 1 = nome da nova playlist
	btns      []uibtn
	ed        widget.Editor
	edTag     event.Tag
	wheelTag  event.Tag
	menuR     image.Rectangle // rect do menu (para clique-fora)
	scroll    float32
	scrollAcc float32
}

var (
	radioPlMu    sync.Mutex
	radioPlCache map[string][]radioPlEntry
	radioPlOnce  sync.Once
)

// radioPlBuiltin são os grupos criados por padrão.
var radioPlBuiltin = []string{"Favoritos", "Rock", "Pop", "NewAge"}

//go:embed radioPlaylists.json
var radioPlsJSON []byte // playlists padrão da instalação

func radioPlPath() string { return configPath("radioPlaylists.json") }

// loadRadioPls carrega (uma vez) as playlists de rádio; sem arquivo do
// usuário semeia com o padrão embutido (estações "sintonizadas" na aba
// Gêneros no momento do build).
func loadRadioPls() map[string][]radioPlEntry {
	radioPlOnce.Do(func() {
		m := map[string][]radioPlEntry{}
		data := radioPlsJSON
		p := radioPlPath()
		if b, err := os.ReadFile(p); err == nil && len(b) > 0 {
			data = b
		} else {
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			_ = os.WriteFile(p, radioPlsJSON, 0o644)
		}
		var f struct {
			Playlists map[string][]radioPlEntry `json:"playlists"`
		}
		if json.Unmarshal(data, &f) == nil && f.Playlists != nil {
			m = f.Playlists
		}
		for _, g := range radioPlBuiltin {
			if m[g] == nil {
				m[g] = []radioPlEntry{}
			}
		}
		radioPlCache = m
	})
	return radioPlCache
}

func saveRadioPls() {
	radioPlMu.Lock()
	defer radioPlMu.Unlock()
	m := loadRadioPls()
	out := struct {
		Playlists map[string][]radioPlEntry `json:"playlists"`
	}{Playlists: m}
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(radioPlPath()), 0o755)
	_ = os.WriteFile(radioPlPath(), b, 0o644)
}

// radioPlGroups devolve os nomes dos grupos ordenados (padrão primeiro).
func radioPlGroups() []string {
	m := loadRadioPls()
	seen := map[string]bool{}
	var out []string
	for _, g := range radioPlBuiltin {
		if _, ok := m[g]; ok {
			out = append(out, g)
			seen[g] = true
		}
	}
	var rest []string
	for g := range m {
		if !seen[g] {
			rest = append(rest, g)
		}
	}
	sort.Strings(rest)
	return append(out, rest...)
}

// radioPlKey identifica a estação dentro de uma playlist (guide > url > nome).
func radioPlKey(e radioPlEntry) string {
	if e.Guide != "" {
		return "g:" + e.Guide
	}
	if e.URL != "" {
		return "u:" + e.URL
	}
	return "n:" + strings.ToLower(e.Name)
}

func radioPlEntryOf(p radioPick) radioPlEntry {
	return radioPlEntry{Name: p.Name, URL: p.URL, Icon: p.Icon, Guide: p.Guide, Desc: p.Desc, Subtitle: p.Subtitle}
}

func radioPlHas(group string, e radioPlEntry) bool {
	k := radioPlKey(e)
	for _, x := range loadRadioPls()[group] {
		if radioPlKey(x) == k {
			return true
		}
	}
	return false
}

// radioPlToggle adiciona/remove a estação do grupo e persiste.
func radioPlToggle(group string, e radioPlEntry) {
	m := loadRadioPls()
	k := radioPlKey(e)
	list := m[group]
	out := list[:0]
	found := false
	for _, x := range list {
		if radioPlKey(x) == k && !found {
			found = true
			continue
		}
		out = append(out, x)
	}
	if !found {
		out = append(out, e)
	}
	m[group] = out
	saveRadioPls()
}

// ---- catálogo (botão RADIOS) ----

// radioCatalogHas diz se a estação já aparece na lista do botão RADIOS
// (catálogo + estações de todas as playlists), por GuideId, URL ou nome.
func radioCatalogHas(p radioPick) bool {
	for _, st := range allRadioStations() {
		if p.Guide != "" && st.Guide != "" && st.Guide == p.Guide {
			return true
		}
		if p.URL != "" && st.URL != "" && st.URL == p.URL {
			return true
		}
		if strings.EqualFold(st.Name, p.Name) {
			return true
		}
	}
	return false
}

// saveRadiosCatalog regrava o radios.json do usuário com a lista atual.
func saveRadiosCatalog() {
	out := struct {
		Stations []radioStation `json:"stations"`
	}{Stations: radiosList}
	b, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(configPath("radios.json")), 0o755)
	_ = os.WriteFile(configPath("radios.json"), b, 0o644)
}

// radioCatalogAdd adiciona a estação ao catálogo e persiste.
func radioCatalogAdd(st radioStation) {
	for _, x := range radiosList {
		if st.URL != "" && x.URL == st.URL || strings.EqualFold(x.Name, st.Name) {
			return
		}
	}
	radiosList = append(radiosList, st)
	saveRadiosCatalog()
}

// ---- tocar uma entrada de playlist ----

// playRadioEntry toca a estação; sem URL usa o GuideId (resolve em background).
func (ui *uiState) playRadioEntry(e radioPlEntry) {
	if e.URL != "" {
		_ = ui.p.PlayStream(e.Name, e.URL)
		return
	}
	if e.Guide == "" {
		return
	}
	go func() {
		u, err := resolveRadioStream(e.Guide)
		if err == nil && u != "" {
			_ = ui.p.PlayStream(e.Name, u)
		}
	}()
}

func radioPickOfStation(st radioStation) radioPick {
	return radioPick{Name: st.Name, URL: st.URL, Icon: st.Icon, Guide: st.Guide, Desc: st.Desc}
}

func radioPickOfResult(r radioResult) radioPick {
	return radioPick{Name: r.Title, URL: r.URL, Icon: r.Image, Guide: r.GuideID, Desc: r.Desc, Subtitle: r.Subtitle}
}

func radioPickOfEntry(e radioPlEntry) radioPick {
	return radioPick{Name: e.Name, URL: e.URL, Icon: e.Icon, Guide: e.Guide, Desc: e.Desc, Subtitle: e.Subtitle}
}

// radioStationKey é a chave de dedup de uma estação do catálogo.
func radioStationKey(st radioStation) string {
	if st.Guide != "" {
		return "g:" + st.Guide
	}
	if st.URL != "" {
		return "u:" + st.URL
	}
	return "n:" + strings.ToLower(st.Name)
}

// allRadioStations devolve o catálogo + estações presentes em qualquer
// playlist de rádio, sem duplicatas (usado pelo botão RADIOS).
func allRadioStations() []radioStation {
	out := append([]radioStation(nil), loadRadios()...)
	seen := map[string]bool{}
	for _, st := range out {
		seen[radioStationKey(st)] = true
	}
	for _, g := range radioPlGroups() {
		for _, e := range loadRadioPls()[g] {
			st := radioStation{Name: e.Name, URL: e.URL, Icon: e.Icon,
				Guide: e.Guide, Desc: e.Desc}
			k := radioStationKey(st)
			if seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, st)
		}
	}
	return out
}

// ---- balão de contexto ----

const (
	radioPopW   = 190
	radioPopRow = 20
)

// openRadioPop abre o balão sobre a estação na posição (x,y) da janela.
func (pl *plw) openRadioPop(x, y int, p radioPick) {
	pl.radioPop = &radioPopState{pick: p, x: x, y: y}
	pl.radioPop.ed.SingleLine = true
	pl.radioPop.ed.Submit = true
	if pl.win != nil {
		pl.win.Invalidate()
	}
}

func (pl *plw) closeRadioPop() {
	pl.radioPop = nil
	if pl.win != nil {
		pl.win.Invalidate()
	}
}

// plRadioPop desenha o balão por cima de tudo (chamar por último no layout).
func (pl *plw) plRadioPop(gtx layout.Context, winW, winH int) {
	pop := pl.radioPop
	if pop == nil || pl.key != "rd" {
		return
	}
	ui := pl.ui
	groups := radioPlGroups()

	// altura total do conteúdo e altura útil da janela
	fullH := 8 + radioPopRow*3
	if pop.mode == 0 {
		// header + Adicionar + sep + grupos + "+ adicionar"
		fullH = 80 + len(groups)*radioPopRow
	}
	topMin := plTopH + 20
	botMax := winH - plBotH - 4
	availH := botMax - topMin
	mh := fullH
	if mh > availH {
		mh = availH
	}
	if mh < radioPopRow*2 {
		mh = radioPopRow * 2
	}
	mw := radioPopW
	mx := pop.x
	my := pop.y
	if mx+mw > winW-4 {
		mx = winW - 4 - mw
	}
	if my+mh > botMax {
		my = botMax - mh
	}
	if mx < 4 {
		mx = 4
	}
	if my < topMin {
		my = topMin
	}
	menuR := image.Rect(mx, my, mx+mw, my+mh)
	pop.menuR = menuR
	maxScroll := float32(fullH - mh)
	if maxScroll < 0 {
		maxScroll = 0
	}
	if pop.scroll > maxScroll {
		pop.scroll = maxScroll
	}
	if pop.scroll < 0 {
		pop.scroll = 0
	}

	// bloqueador: clique fora fecha o balão
	{
		bc := clip.Rect(image.Rect(0, 0, winW, winH)).Push(gtx.Ops)
		event.Op(gtx.Ops, &pl.radioPopBlock)
		bc.Pop()
		for {
			ev, ok := gtx.Event(pointer.Filter{Target: &pl.radioPopBlock, Kinds: pointer.Press})
			if !ok {
				break
			}
			if pe, ok := ev.(pointer.Event); ok {
				p := pe.Position
				if p.X < float32(menuR.Min.X) || p.X >= float32(menuR.Max.X) ||
					p.Y < float32(menuR.Min.Y) || p.Y >= float32(menuR.Max.Y) {
					pl.closeRadioPop()
					return
				}
			}
		}
	}

	// caixa do balão
	fillRect(gtx.Ops, menuR, color.NRGBA{R: 0x18, G: 0x18, B: 0x22, A: 0xFF})
	bevel(gtx, menuR, color.NRGBA{R: 0x70, G: 0x70, B: 0x80, A: 0xFF},
		color.NRGBA{R: 0x08, G: 0x08, B: 0x0C, A: 0xFF})

	// roda do mouse dentro do balão
	inner := image.Rect(menuR.Min.X+1, menuR.Min.Y+1, menuR.Max.X-1, menuR.Max.Y-1)
	{
		wc := clip.Rect(inner).Push(gtx.Ops)
		event.Op(gtx.Ops, &pop.wheelTag)
		wc.Pop()
		for {
			ev, ok := gtx.Event(pointer.Filter{
				Target:  &pop.wheelTag,
				Kinds:   pointer.Scroll,
				ScrollX: pointer.ScrollRange{Min: -1 << 30, Max: 1 << 30},
				ScrollY: pointer.ScrollRange{Min: -1 << 30, Max: 1 << 30},
			})
			if !ok {
				break
			}
			if e, ok := ev.(pointer.Event); ok {
				pop.scrollAcc += e.Scroll.Y * wheelMul
			}
		}
	}
	if pop.scrollAcc != 0 {
		pop.scroll -= pop.scrollAcc
		if pop.scroll > maxScroll {
			pop.scroll = maxScroll
		}
		if pop.scroll < 0 {
			pop.scroll = 0
		}
		pop.scrollAcc = 0
	}

	for len(pop.btns) < 16 {
		pop.btns = append(pop.btns, uibtn{})
	}

	// conteúdo transladado pelo scroll, clipado dentro do balão
	rowY := menuR.Min.Y + 4 - int(pop.scroll)
	ic := clip.Rect(inner).Push(gtx.Ops)
	btnIdx := 0
	drawRow := func(r image.Rectangle, label string, enabled bool, fn func()) {
		fg := colRadioTxt
		if !enabled {
			fg = colRadioDim
		}
		ui.plTextAt(gtx, label, fg, image.Pt(r.Min.X+6, r.Min.Y+5))
		if !enabled {
			return
		}
		b := &pop.btns[btnIdx]
		btnIdx++
		if ui.button(gtx, b, r, func(gtx layout.Context, down bool) {
			if down {
				fillRect(gtx.Ops, image.Rect(0, 0, r.Dx(), r.Dy()),
					color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0x14})
			}
		}) && !b.lastBtns.Contain(pointer.ButtonSecondary) {
			fn()
		}
	}
	line := func(label string, enabled bool, fn func()) {
		r := image.Rect(menuR.Min.X+2, rowY, menuR.Max.X-2, rowY+radioPopRow-2)
		drawRow(r, label, enabled, fn)
		rowY += radioPopRow
	}

	if pop.mode == 0 {
		// cabeçalho: nome da estação (clipado)
		nc := clip.Rect(image.Rect(menuR.Min.X+6, rowY, menuR.Max.X-6, rowY+radioPopRow)).Push(gtx.Ops)
		ui.plTextAt(gtx, pop.pick.Name, colRadioTxt,
			image.Pt(menuR.Min.X+6, rowY+5))
		nc.Pop()
		rowY += radioPopRow

		full := radioPlEntryOf(pop.pick)
		inCatalog := radioCatalogHas(pop.pick)

		// linha Adicionar (verde) / já adicionada + Remover (vermelho)
		addR := image.Rect(menuR.Min.X+4, rowY, menuR.Max.X-4, rowY+radioPopRow-2)
		white := color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
		popBtn := func(r image.Rectangle, label string, bg color.NRGBA, fn func()) {
			fillRect(gtx.Ops, r, bg)
			bevel(gtx, r, color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0x30},
				color.NRGBA{R: 0x00, G: 0x00, B: 0x00, A: 0x50})
			tw := len(label) * 5 // estimativa p/ centralizar (Sp9)
			ui.plTextAt(gtx, label, white,
				image.Pt(r.Min.X+r.Dx()/2-tw/2, r.Min.Y+5))
			b := &pop.btns[btnIdx]
			btnIdx++
			if ui.button(gtx, b, r, func(gtx layout.Context, down bool) {
				if down {
					fillRect(gtx.Ops, image.Rect(0, 0, r.Dx(), r.Dy()),
						color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0x20})
				}
			}) && !b.lastBtns.Contain(pointer.ButtonSecondary) {
				fn()
			}
		}
		if inCatalog {
			ui.plTextAt(gtx, language.T("radio.pop.already"), colRadioDim,
				image.Pt(addR.Min.X+6, addR.Min.Y+5))
			rmR := image.Rect(addR.Max.X-64, addR.Min.Y, addR.Max.X, addR.Max.Y)
			popBtn(rmR, language.T("radio.pop.remove"), color.NRGBA{R: 0xB0, G: 0x22, B: 0x22, A: 0xFF},
				func() { pl.radioRemoveStation() })
		} else {
			popBtn(addR, language.T("radio.pop.add"), color.NRGBA{R: 0x1E, G: 0x7A, B: 0x46, A: 0xFF},
				func() { pl.radioAddToCatalog() })
		}
		rowY += radioPopRow

		// separador antes das categorias
		fillRect(gtx.Ops, image.Rect(menuR.Min.X+4, rowY+8, menuR.Max.X-4, rowY+10),
			color.NRGBA{R: 0x50, G: 0x50, B: 0x60, A: 0xFF})
		rowY += 12

		for _, g := range groups {
			lbl := g
			if radioPlHas(g, full) {
				lbl = g + "  ✓"
			}
			grp := g
			line(lbl, true, func() { pl.radioTogglePlaylist(grp) })
		}
		line(language.T("radio.pop.add_playlist"), true, func() {
			pop.mode = 1
			pop.scroll = 0
			pop.ed.SetText("")
			if pl.win != nil {
				pl.win.Invalidate()
			}
		})
	} else {
		// modo nome da nova playlist
		ui.plTextAt(gtx, language.T("radio.pop.playlist_name"), colRadioDim,
			image.Pt(menuR.Min.X+6, rowY+5))
		rowY += radioPopRow

		erR := image.Rect(menuR.Min.X+4, rowY+2, menuR.Max.X-4, rowY+radioPopRow-2)
		fillRect(gtx.Ops, erR, color.NRGBA{R: 0x0A, G: 0x0A, B: 0x10, A: 0xFF})
		// foco ao clicar (mesmo truque do campo de busca)
		{
			dc := clip.Rect(erR).Push(gtx.Ops)
			event.Op(gtx.Ops, &pop.edTag)
			dc.Pop()
			for {
				_, ok := gtx.Event(pointer.Filter{Target: &pop.edTag, Kinds: pointer.Release})
				if !ok {
					break
				}
				gtx.Execute(key.FocusCmd{Tag: &pop.ed})
			}
		}
		ic := clip.Rect(erR).Push(gtx.Ops)
		off := op.Offset(image.Pt(erR.Min.X+4, erR.Min.Y+3)).Push(gtx.Ops)
		gtxE := gtx
		gtxE.Constraints = layout.Constraints{Min: image.Point{}, Max: image.Pt(erR.Dx()-8, 14)}
		ui.shapeMu.Lock()
		for {
			ev, ok := pop.ed.Update(gtxE)
			if !ok {
				break
			}
			if _, isSubmit := ev.(widget.SubmitEvent); isSubmit {
				pl.radioCreatePlaylist()
			}
		}
		pop.ed.Layout(gtxE, ui.shaper, ui.fontUI, unit.Sp(10),
			ui.txtMat(gtx, color.NRGBA{R: 0xEE, G: 0xEE, B: 0xEE, A: 0xFF}),
			ui.txtMat(gtx, color.NRGBA{R: 0x40, G: 0x80, B: 0xFF, A: 0xFF}))
		ui.shapeMu.Unlock()
		off.Pop()
		ic.Pop()
		rowY += radioPopRow

		okR := image.Rect(menuR.Min.X+4, rowY, menuR.Min.X+44, rowY+radioPopRow-4)
		ccR := image.Rect(menuR.Max.X-44, rowY, menuR.Max.X-4, rowY+radioPopRow-4)
		drawRow(okR, language.T("radio.pop.ok"), true, func() { pl.radioCreatePlaylist() })
		drawRow(ccR, language.T("radio.pop.quit"), true, func() {
			pop.mode = 0
			pop.scroll = 0
			if pl.win != nil {
				pl.win.Invalidate()
			}
		})
	}
	ic.Pop()

	// scrollbar quando o conteúdo excede o balão
	if maxScroll > 0 {
		track := image.Rect(menuR.Max.X-5, menuR.Min.Y+2, menuR.Max.X-3, menuR.Max.Y-2)
		fillRect(gtx.Ops, track, color.NRGBA{R: 0x30, G: 0x30, B: 0x3A, A: 0xFF})
		thumbH := mh * mh / fullH
		if thumbH < 12 {
			thumbH = 12
		}
		if thumbH > mh-4 {
			thumbH = mh - 4
		}
		frac := float32(0)
		if maxScroll > 0 {
			frac = pop.scroll / maxScroll
		}
		thumbY := menuR.Min.Y + 2 + int(frac*float32(mh-4-thumbH))
		fillRect(gtx.Ops, image.Rect(track.Min.X, thumbY, track.Max.X, thumbY+thumbH),
			color.NRGBA{R: 0x90, G: 0x90, B: 0xA0, A: 0xFF})
	}
}

// ---- ações do balão ----

// playRadioPick toca a estação do balão (catálogo: URL direta; busca:
// resolve o GuideId ou usa URL se já conhecida).
func (pl *plw) playRadioPick(p radioPick) {
	pl.closeRadioPop()
	if p.URL != "" {
		_ = pl.ui.p.PlayStream(p.Name, p.URL)
		return
	}
	if p.Guide != "" {
		go func() {
			u, err := resolveRadioStream(p.Guide)
			if err == nil && u != "" {
				_ = pl.ui.p.PlayStream(p.Name, u)
			}
		}()
	}
}

// radioAddToCatalog adiciona a estação à lista do botão RADIOS
// (resolve a URL antes quando ela ainda não é conhecida).
func (pl *plw) radioAddToCatalog() {
	p := pl.radioPop.pick
	pl.closeRadioPop()
	if p.URL != "" {
		radioCatalogAdd(radioStation{Name: p.Name, URL: p.URL, Icon: p.Icon,
			Guide: p.Guide, Type: "search", Desc: p.Desc})
		return
	}
	if p.Guide == "" {
		return
	}
	go func() {
		u, err := resolveRadioStream(p.Guide)
		if err != nil {
			return
		}
		radioCatalogAdd(radioStation{Name: p.Name, URL: u, Icon: p.Icon,
			Guide: p.Guide, Type: "search", Desc: p.Desc})
		if pl.win != nil {
			pl.win.Invalidate()
		}
	}()
}

// radioSameStation diz se a entrada de playlist é a mesma estação do pick
// (GuideId > URL > nome, ambos os lados precisam ter o campo para casar).
func radioSameStation(p radioPick, e radioPlEntry) bool {
	if p.Guide != "" && e.Guide != "" && p.Guide == e.Guide {
		return true
	}
	if p.URL != "" && e.URL != "" && p.URL == e.URL {
		return true
	}
	return strings.EqualFold(p.Name, e.Name)
}

// radioRemoveStation tira a estação de todos os lugares onde aparece na
// lista do botão RADIOS: catálogo (radios.json) e todas as playlists.
func (pl *plw) radioRemoveStation() {
	p := pl.radioPop.pick
	pl.closeRadioPop()

	kept := radiosList[:0]
	for _, st := range radiosList {
		e := radioPlEntry{Name: st.Name, URL: st.URL, Guide: st.Guide}
		if radioSameStation(p, e) {
			continue
		}
		kept = append(kept, st)
	}
	if len(kept) != len(radiosList) {
		radiosList = kept
		saveRadiosCatalog()
	}

	m := loadRadioPls()
	changed := false
	for g, list := range m {
		kp := list[:0]
		for _, e := range list {
			if radioSameStation(p, e) {
				changed = true
				continue
			}
			kp = append(kp, e)
		}
		m[g] = kp
	}
	if changed {
		saveRadioPls()
	}
}

// radioTogglePlaylist alterna a estação no grupo e fecha o balão.
func (pl *plw) radioTogglePlaylist(group string) {
	if pl.radioPop == nil {
		return
	}
	e := radioPlEntryOf(pl.radioPop.pick)
	radioPlToggle(group, e)
	pl.closeRadioPop()
}

// radioCreatePlaylist cria o grupo digitado e já coloca a estação nele.
func (pl *plw) radioCreatePlaylist() {
	pop := pl.radioPop
	if pop == nil {
		return
	}
	name := strings.TrimSpace(pop.ed.Text())
	pop.mode = 0
	pop.scroll = 0
	if name == "" {
		return
	}
	m := loadRadioPls()
	if m[name] == nil {
		m[name] = []radioPlEntry{}
	}
	e := radioPlEntryOf(pop.pick)
	k := radioPlKey(e)
	found := false
	for _, x := range m[name] {
		if radioPlKey(x) == k {
			found = true
		}
	}
	if !found {
		m[name] = append(m[name], e)
	}
	saveRadioPls()
}

// ---- painel GENRE da janela Radio: grupos de playlists de estações ----

const (
	radioGrpRowH = 30 // linha de grupo
	radioPlRowH  = 44 // linha de estação dentro do grupo (ícone 40px)
)

// ---- tamanho customizado do box de Favoritos ----

var (
	favBoxCfgOnce sync.Once
	favBoxCfgW    int // 0 = automático (largura total)
	favBoxCfgH    int // 0 = automático (pelos ícones)
)

func loadFavBoxCfg() {
	favBoxCfgOnce.Do(func() {
		var c struct {
			W int `json:"w"`
			H int `json:"h"`
		}
		if b, err := os.ReadFile(configPath("radioFavBox.json")); err == nil {
			if json.Unmarshal(b, &c) == nil {
				favBoxCfgW, favBoxCfgH = c.W, c.H
			}
		}
	})
}

func saveFavBoxCfg() {
	out := struct {
		W int `json:"w"`
		H int `json:"h"`
	}{W: favBoxCfgW, H: favBoxCfgH}
	b, err := json.Marshal(out)
	if err != nil {
		return
	}
	p := configPath("radioFavBox.json")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, b, 0o644)
}

// plRadioGroupPanel desenha o painel de grupos (Rock/Pop/NewAge/...)
// com as estações de cada playlist; clique no grupo expande/fecha,
// clique na estação troca o balão (direito) ou toca (duplo-clique).
// No topo fica o box de Favoritos: borda branca arredondada, só ícones;
// clique esquerdo abre o balão da estação, duplo-clique toca.
// Devolve a altura usada (genreH).
func (pl *plw) plRadioGroupPanel(gtx layout.Context, winW, botY int) int {
	ui := pl.ui

	// clique simples pendente não abre mais o balão de categorias
	pl.favPendOk = false

	groups := radioPlGroups()
	pls := loadRadioPls()
	favs := pls["Favoritos"]

	// métricas do box de favoritos (mesma largura das linhas)
	const (
		favIconSz = 40
		favCellW  = 44
		favPadX   = 4
		favPadY   = 4
	)
	loadFavBoxCfg()
	boxW := winW - 41
	if favBoxCfgW > 0 {
		boxW = favBoxCfgW
	}
	if boxW > winW-41 {
		boxW = winW - 41
	}
	if boxW < 120 {
		boxW = 120
	}
	favPerRow := (boxW - 2*favPadX) / favCellW
	if favPerRow < 1 {
		favPerRow = 1
	}
	favRows := (len(favs) + favPerRow - 1) / favPerRow
	if favRows < 2 {
		favRows = 2 // altura mínima p/ permitir posicionamento livre
	}
	favBoxH := favPadY*2 + favRows*favCellW
	if favBoxCfgH > 0 {
		favBoxH = favBoxCfgH
		if favBoxH < favPadY*2+favIconSz {
			favBoxH = favPadY*2 + favIconSz
		}
	}
	// canvas fixa de favoritos: as posições dos ícones são em px nesta
	// grade — resize de janela/box NUNCA move nenhum ícone; o que
	// excede a área visível é alcançado pelas scrollbars do box.
	const (
		favCanvasW = 560
		favCanvasH = 640
	)
	// grade automática antiga (sem override): referência só para a
	// migração única de posições salvas como fração do span antigo
	boxWAuto := winW - 41
	if boxWAuto < 120 {
		boxWAuto = 120
	}
	favPerRowAuto := (boxWAuto - 2*favPadX) / favCellW
	if favPerRowAuto < 1 {
		favPerRowAuto = 1
	}
	favRowsAuto := (len(favs) + favPerRowAuto - 1) / favPerRowAuto
	if favRowsAuto < 2 {
		favRowsAuto = 2
	}
	favBoxHAuto := favPadY*2 + favRowsAuto*favCellW

	type row struct {
		entry bool
		group string
		e     radioPlEntry
	}
	var rows []row
	for _, g := range groups {
		if g == "Favoritos" {
			continue // virou o box do topo
		}
		rows = append(rows, row{group: g})
		if pl.plGenreExpand == g {
			for _, e := range pls[g] {
				rows = append(rows, row{entry: true, group: g, e: e})
			}
		}
	}
	for len(pl.plGenreBtns) < len(rows) {
		pl.plGenreBtns = append(pl.plGenreBtns, uibtn{})
	}
	for len(pl.genreFavBtns) < len(favs) {
		pl.genreFavBtns = append(pl.genreFavBtns, uibtn{})
	}

	areaTop := plTopH + 16
	avail := botY - 3 - areaTop
	// box de Favoritos + linhas de estações: um conteúdo único que
	// rola junto — o box não fica mais preso no topo
	contentH := favBoxH
	for _, rw := range rows {
		if rw.entry {
			contentH += radioPlRowH
		} else {
			contentH += radioGrpRowH
		}
	}
	viewH := contentH
	if viewH > avail {
		viewH = avail
	}
	if viewH < 0 {
		viewH = 0
	}
	gH := viewH
	pl.plCount = len(groups)
	pl.plCount2 = 0
	if exp := pls[pl.plGenreExpand]; pl.plGenreExpand != "" {
		pl.plCount2 = len(exp)
	}
	pl.plGenreMax = float32(contentH - viewH)
	if pl.plGenreMax < 0 {
		pl.plGenreMax = 0
	}
	if pl.plGenreScroll > pl.plGenreMax {
		pl.plGenreScroll = pl.plGenreMax
	}
	if pl.plGenreScroll < 0 {
		pl.plGenreScroll = 0
	}

	panel := image.Rect(12, areaTop, winW-23, areaTop+gH)
	fillRect(gtx.Ops, panel, pl.plBgColor())
	cs := clip.Rect(panel).Push(gtx.Ops)

	// ---- box de Favoritos: borda branca 1px, cantos arredondados ----
	// rola junto com as linhas (contentY = favBoxH + linhas - scroll)
	sy := int(pl.plGenreScroll)
	boxR := image.Rect(14, areaTop+1-sy, 14+boxW, areaTop+favBoxH-1-sy)
	pl.plGenreWheelSkip = boxR.Inset(1)
	pl.plGenreWheel(gtx, panel)
	{
		white := color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
		paint.FillShape(gtx.Ops, white, clip.UniformRRect(boxR, 8).Op(gtx.Ops))
		// interior na cor do painel = transparente
		paint.FillShape(gtx.Ops, pl.plBgColor(),
			clip.UniformRRect(boxR.Inset(1), 7).Op(gtx.Ops))
		// roda do mouse sobre o box rola a canvas de favoritos
		{
			wcs := clip.Rect(boxR.Inset(1)).Push(gtx.Ops)
			event.Op(gtx.Ops, &plFavWheelTag)
			wcs.Pop()
			for {
				ev, ok := gtx.Event(pointer.Filter{
					Target:  &plFavWheelTag,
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
				pl.favScrollX += e.Scroll.X * wheelMul
				pl.favScrollY += e.Scroll.Y * wheelMul
			}
		}
		// migração única: pos (fração do span antigo) → pospx (px na
		// canvas fixa), usando a grade automática como referência
		if !pl.favPosMig {
			pl.favPosMig = true
			spanXA := boxWAuto - 2*favPadX - favIconSz
			spanYA := favBoxHAuto - 2*favPadY - favIconSz
			if spanXA < 0 {
				spanXA = 0
			}
			if spanYA < 0 {
				spanYA = 0
			}
			for i := range favs {
				e := &favs[i]
				if e.PosPx == nil && e.Pos != nil {
					e.PosPx = &[2]float32{
						e.Pos[0] * float32(spanXA),
						e.Pos[1] * float32(spanYA),
					}
					e.Pos = nil
				}
			}
			saveRadioPls()
		}
		// posição em px na canvas fixa (independe de qualquer tamanho)
		posXY := func(e *radioPlEntry) (int, int) {
			return int(e.PosPx[0]), int(e.PosPx[1])
		}
		// viewport visível da canvas dentro do box (px)
		viewW := boxW - 2*favPadX
		viewH := favBoxH - 2*favPadY
		maxSX := favCanvasW - viewW
		if maxSX < 0 {
			maxSX = 0
		}
		maxSY := favCanvasH - viewH
		if maxSY < 0 {
			maxSY = 0
		}
		if pl.favScrollX > float32(maxSX) {
			pl.favScrollX = float32(maxSX)
		}
		if pl.favScrollX < 0 {
			pl.favScrollX = 0
		}
		if pl.favScrollY > float32(maxSY) {
			pl.favScrollY = float32(maxSY)
		}
		if pl.favScrollY < 0 {
			pl.favScrollY = 0
		}
		// origem da canvas na tela (dentro do padding do box)
		gridX := boxR.Min.X + favPadX + int(pl.favScrollX)*-1
		gridY := boxR.Min.Y + favPadY + int(pl.favScrollY)*-1
		// centros dos ícones já posicionados (auto-layout desvia deles)
		type fctr struct{ x, y int }
		var fixed []fctr
		for i := range favs {
			if favs[i].PosPx != nil {
				x, y := posXY(&favs[i])
				fixed = append(fixed, fctr{x + favIconSz/2, y + favIconSz/2})
			}
		}
		autoIdx := 0
		favPerRowC := (favCanvasW - 2*favPadX) / favCellW
		if favPerRowC < 1 {
			favPerRowC = 1
		}
		maxRwC := (favCanvasH - 2*favPadY) / favCellW
		if maxRwC < 1 {
			maxRwC = 1
		}
		autoPos := func() (int, int) {
			for try := 0; try < favPerRowC*maxRwC*4+8; try++ {
				col := autoIdx % favPerRowC
				rw := (autoIdx / favPerRowC) % maxRwC
				autoIdx++
				ix := col*favCellW + (favCellW-favIconSz)/2
				iy := rw*favCellW + (favCellW-favIconSz)/2
				cx, cy := ix+favIconSz/2, iy+favIconSz/2
				occupied := false
				for _, f := range fixed {
					dx, dy := cx-f.x, cy-f.y
					if dx < 0 {
						dx = -dx
					}
					if dy < 0 {
						dy = -dy
					}
					if dx < favCellW && dy < favCellW {
						occupied = true
						break
					}
				}
				if !occupied {
					return ix, iy
				}
			}
			return 0, 0
		}
		// ícones clipados ao interior do box
		iclip := clip.Rect(boxR.Inset(1)).Push(gtx.Ops)
		for i := range favs {
			e := &favs[i]
			bx, by := 0, 0
			if e.PosPx != nil {
				bx, by = posXY(e)
			} else {
				bx, by = autoPos()
			}
			b := &pl.genreFavBtns[i]
			// durante o arrasto o ícone segue o ponteiro (px na canvas)
			ix := bx + int(b.dragDX)
			iy := by + int(b.dragDY)
			if ix < 0 {
				ix = 0
			}
			if iy < 0 {
				iy = 0
			}
			if ix > favCanvasW-favIconSz {
				ix = favCanvasW - favIconSz
			}
			if iy > favCanvasH-favIconSz {
				iy = favCanvasH - favIconSz
			}
			ir := image.Rect(gridX+ix, gridY+iy, gridX+ix+favIconSz, gridY+iy+favIconSz)
			st := radioStation{Icon: e.Icon, Name: e.Name}
			if img := radioIcon(st); img != nil {
				blit(gtx, img, ir)
			} else {
				fillRect(gtx.Ops, ir, colRadioPh)
				if img := radioFallbackIcon(); img != nil {
					blit(gtx, img, ir)
				} else if e.Name != "" {
					ui.plTextAt(gtx,
						strings.ToUpper(e.Name[:1]), colRadioTxt,
						image.Pt(ir.Min.X+13, ir.Min.Y+13))
				}
			}
			if ui.p.StreamTitle() != "" && ui.p.StreamTitle() == e.Name {
				rrectBorder(gtx, ir, 6, 2, color.NRGBA{R: 0x30, G: 0xD0, B: 0x40, A: 0xFF})
			}
			cellR := image.Rect(ir.Min.X-4, ir.Min.Y-4, ir.Max.X+4, ir.Max.Y+4)
			b.dragFn = func(dx, dy float32) {
				if pl.win != nil {
					pl.win.Invalidate()
				}
			}
			clk := ui.button(gtx, b, cellR, func(gtx layout.Context, down bool) {
				if down {
					fillRect(gtx.Ops, image.Rect(0, 0, cellR.Dx(), cellR.Dy()),
						color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0x14})
				}
			})
			if b.released && b.moved {
				// soltou após arrastar: grava a posição em px na canvas
				e.PosPx = &[2]float32{float32(ix), float32(iy)}
				e.Pos = nil
				saveRadioPls()
				b.moved = false
				b.dragDX, b.dragDY = 0, 0
			}
			if !clk {
				continue
			}
			pick := radioPickOfEntry(*e)
			if b.lastBtns.Contain(pointer.ButtonSecondary) {
				pl.openRadioPop(cellR.Min.X+8, cellR.Min.Y+8, pick)
			} else {
				now := time.Now()
				if now.Sub(b.lastClick) < 500*time.Millisecond {
					b.lastClick = time.Time{}
					pl.favPendOk = false
					ui.playRadioEntry(*e)
				} else {
					b.lastClick = now
					pl.favPendP = pick
					pl.favPendX = cellR.Min.X + favIconSz/2
					pl.favPendY = cellR.Min.Y + favIconSz/2
					pl.favPendT = now
					pl.favPendOk = true
				}
			}
		}
		iclip.Pop()

		// ---- scrollbars da canvas de favoritos ----
		barCol := color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0x55}
		barHot := color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xCC}
		if maxSY > 0 {
			vTrack := image.Rect(boxR.Max.X-8, boxR.Min.Y+favPadY,
				boxR.Max.X-4, boxR.Max.Y-favPadY-14)
			th := vTrack.Dy() * viewH / favCanvasH
			if th < 14 {
				th = 14
			}
			if th > vTrack.Dy() {
				th = vTrack.Dy()
			}
			travel := vTrack.Dy() - th
			ty := vTrack.Min.Y
			if maxSY > 0 && travel > 0 {
				ty += int(pl.favScrollY / float32(maxSY) * float32(travel))
			}
			thumb := image.Rect(vTrack.Min.X, ty, vTrack.Max.X, ty+th)
			fillRect(gtx.Ops, vTrack, color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0x18})
			b := &pl.favBarV
			b.dragFn = func(dx, dy float32) {
				if pl.win != nil {
					pl.win.Invalidate()
				}
				if travel > 0 {
					pl.favScrollY += dy * float32(maxSY) / float32(travel)
				}
			}
			ui.button(gtx, b, vTrack, func(gtx layout.Context, down bool) {
				fillRect(gtx.Ops, image.Rect(0, 0, thumb.Dx(), thumb.Dy()), barHot)
			})
			fillRect(gtx.Ops, thumb, barCol)
		}
		if maxSX > 0 {
			hTrack := image.Rect(boxR.Min.X+favPadX, boxR.Max.Y-8,
				boxR.Max.X-favPadX-18, boxR.Max.Y-4)
			th := hTrack.Dx() * viewW / favCanvasW
			if th < 14 {
				th = 14
			}
			if th > hTrack.Dx() {
				th = hTrack.Dx()
			}
			travel := hTrack.Dx() - th
			tx := hTrack.Min.X
			if maxSX > 0 && travel > 0 {
				tx += int(pl.favScrollX / float32(maxSX) * float32(travel))
			}
			thumb := image.Rect(tx, hTrack.Min.Y, tx+th, hTrack.Max.Y)
			fillRect(gtx.Ops, hTrack, color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0x18})
			b := &pl.favBarH
			b.dragFn = func(dx, dy float32) {
				if pl.win != nil {
					pl.win.Invalidate()
				}
				if travel > 0 {
					pl.favScrollX += dx * float32(maxSX) / float32(travel)
				}
			}
			ui.button(gtx, b, hTrack, func(gtx layout.Context, down bool) {
				fillRect(gtx.Ops, image.Rect(0, 0, thumb.Dx(), thumb.Dy()), barHot)
			})
			fillRect(gtx.Ops, thumb, barCol)
		}

		// orelha de resize: triângulo branco no canto inferior direito
		tr := image.Rect(boxR.Max.X-16, boxR.Max.Y-16, boxR.Max.X-2, boxR.Max.Y-2)
		fillRect(gtx.Ops, image.Rect(tr.Min.X, tr.Max.Y-1, tr.Max.X, tr.Max.Y), white)
		fillRect(gtx.Ops, image.Rect(tr.Max.X-1, tr.Min.Y, tr.Max.X, tr.Max.Y), white)
		for i := 0; i <= tr.Dx(); i++ {
			y := tr.Max.Y - 1 - i
			fillRect(gtx.Ops, image.Rect(tr.Min.X+i, y, tr.Min.X+i+1, y+1), white)
		}
		{
			hr := image.Rect(boxR.Max.X-20, boxR.Max.Y-20, boxR.Max.X-1, boxR.Max.Y-1)
			b := &pl.favResize
			b.dragFn = func(dx, dy float32) {
				if pl.win != nil {
					pl.win.Invalidate()
				}
			}
			ui.button(gtx, b, hr, func(gtx layout.Context, down bool) {
				if down {
					fillRect(gtx.Ops, image.Rect(0, 0, hr.Dx(), hr.Dy()),
						color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0x14})
				}
			})
			if b.down && !pl.favResizeOn {
				pl.favResizeOn = true
				pl.favResizeW0, pl.favResizeH0 = boxW, favBoxH
			}
			if pl.favResizeOn {
				nw := pl.favResizeW0 + int(b.dragDX)
				nh := pl.favResizeH0 + int(b.dragDY)
				if nw < 120 {
					nw = 120
				}
				if nh < favPadY*2+favIconSz {
					nh = favPadY*2 + favIconSz
				}
				if nw > winW-41 {
					nw = winW - 41
				}
				favBoxCfgW, favBoxCfgH = nw, nh
			}
			if b.released {
				pl.favResizeOn = false
				if b.moved {
					saveFavBoxCfg()
				}
				b.moved = false
				b.dragDX, b.dragDY = 0, 0
			}
		}
	}

	// ---- linhas de grupos/estações (roláveis, abaixo do box) ----
	rowsTop := areaTop + favBoxH
	rcs := clip.Rect(panel).Push(gtx.Ops)
	ry := rowsTop - int(pl.plGenreScroll)
	pl.plScrollSink = &pl.plGenreScrollAcc

	visMin := panel.Min.Y - radioPlRowH
	visMax := panel.Max.Y + 1
	ri := 0
	for _, rw := range rows {
		rh := radioGrpRowH
		if rw.entry {
			rh = radioPlRowH
		}
		rowR := image.Rect(14, ry, winW-27, ry+rh)
		// estações respondem sempre (botão direito troca o balão de estação);
		// grupos ficam inertes enquanto o balão está aberto
		if ry > visMin && ry < visMax && (rw.entry || pl.radioPop == nil) {
			b := &pl.plGenreBtns[ri]
			if pl.radioPop == nil {
				b.scrollFn = func(dy float32) { pl.plGenreScrollAcc += dy }
				b.dragFn = func(dx, dy float32) { pl.plGenreScrollAcc += dy }
			} else {
				b.scrollFn = nil
				b.dragFn = nil
			}
			if ui.button(gtx, b, rowR, func(gtx layout.Context, down bool) {
				if down {
					fillRect(gtx.Ops, image.Rect(0, 0, rowR.Dx(), rowR.Dy()),
						color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0x14})
				}
			}) {
				if rw.entry {
					// direito abre o balão, duplo-clique toca, simples nada
					if b.lastBtns.Contain(pointer.ButtonSecondary) {
						pl.openRadioPop(rowR.Min.X+16, ry+4, radioPickOfEntry(rw.e))
					} else {
						now := time.Now()
						dbl := now.Sub(b.lastClick) < 500*time.Millisecond
						b.lastClick = now
						if dbl {
							b.lastClick = time.Time{}
							ui.playRadioEntry(rw.e)
						}
					}
				} else if b.lastBtns.Contain(pointer.ButtonSecondary) {
					// botão direito em grupo não faz nada
				} else if pl.plGenreExpand == rw.group {
					pl.plGenreExpand = ""
					pl.savePanel()
				} else {
					pl.plGenreExpand = rw.group
					pl.savePanel()
				}
			}
		}
		// desenho da linha (sempre, mesmo com balão aberto)
		if ry > visMin && ry < visMax {
			if rw.entry {
				st := radioStation{Icon: rw.e.Icon, Name: rw.e.Name}
				ir := image.Rect(rowR.Min.X+16, ry+2, rowR.Min.X+56, ry+42)
				if img := radioIcon(st); img != nil {
					blit(gtx, img, ir)
				} else {
					fillRect(gtx.Ops, ir, colRadioPh)
					if img := radioFallbackIcon(); img != nil {
						blit(gtx, img, ir)
					}
				}
				if ui.p.StreamTitle() != "" && ui.p.StreamTitle() == rw.e.Name {
					rrectBorder(gtx, ir, 6, 2, color.NRGBA{R: 0x30, G: 0xD0, B: 0x40, A: 0xFF})
				}
				ui.plTextAt(gtx, rw.e.Name, colRadioTxt,
					image.Pt(rowR.Min.X+62, ry+16))
			} else {
				exp := pl.plGenreExpand == rw.group
				marker := "▸"
				ac := ui.skinTextColor()
				if exp {
					marker = "▾"
					ac = colPLSelText
				}
				ui.plTextAt(gtx, marker, ac, image.Pt(rowR.Min.X+4, ry+7))
				ui.plTextAt(gtx, rw.group, ac, image.Pt(rowR.Min.X+20, ry+7))
				n := len(pls[rw.group])
				cnt := fmt.Sprintf("%d", n)
				ui.plTextAt(gtx, cnt, ui.skinTextColor(), image.Pt(rowR.Min.X+20+len(rw.group)*7+8, ry+8))
			}
		}
		ry += rh
		ri++
	}
	rcs.Pop()
	cs.Pop()

	// aplica scroll acumulado
	if pl.plGenreScrollAcc != 0 {
		pl.plGenreScroll -= pl.plGenreScrollAcc
		if pl.plGenreScroll > pl.plGenreMax {
			pl.plGenreScroll = pl.plGenreMax
		}
		if pl.plGenreScroll < 0 {
			pl.plGenreScroll = 0
		}
		pl.plGenreScrollAcc = 0
	}
	// scrollbar (acompanha todo o conteúdo rolável)
	if contentH > viewH && viewH > 0 {
		track := image.Rect(winW-20, areaTop+1, winW-16, areaTop+gH-1)
		fillRect(gtx.Ops, track, pl.plBgColor())
		thumbH := viewH * viewH / contentH
		if thumbH < 12 {
			thumbH = 12
		}
		if thumbH > viewH-2 {
			thumbH = viewH - 2
		}
		frac := float32(0)
		if pl.plGenreMax > 0 {
			frac = pl.plGenreScroll / pl.plGenreMax
		}
		thumbY := areaTop + 1 + int(frac*float32(viewH-2-thumbH))
		fillRect(gtx.Ops, image.Rect(winW-20, thumbY, winW-16, thumbY+thumbH),
			color.NRGBA{R: 0x80, G: 0x80, B: 0x80, A: 0xFF})
		pl.plGenreScrollDrag(gtx, track, thumbY, thumbH, viewH, pl.plGenreMax)
	}
	return gH
}
