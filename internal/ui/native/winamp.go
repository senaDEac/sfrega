package native

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"time"

	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/io/system"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
)

// Coordenadas extraídas da skin base-2.91 (MAIN 275x116).

// layoutMain desenha a janela principal do Winamp usando sprites da skin.
func (ui *uiState) layoutMain(gtx layout.Context) {
	R := func(x, y, w, h int) image.Rectangle { return image.Rect(x, y, x+w, y+h) }

	ui.shadeMain.arm(shadePx(ui.mainScale, 18))
	if ui.shadeMain.on && !androidUI() {
		ui.shadeBar(gtx, R(0, 0, 275, 18))
		return
	}

	ui.spr(gtx, "MAIN", R(0, 0, 275, 107), R(0, 0, 275, 107))

	// ---- titlebar ----
	ui.spr(gtx, "TITLEBAR", R(47, 0, 222, 11), R(20, 0, 222, 11)) // contend
	dragArea(gtx, R(16, 0, 228, 11))
	dragAreaX11(gtx, R(16, 0, 228, 11), &ui.shadeMain, &ui.shadeMain)
	if ui.spriteBtn(gtx, &ui.btnOpt, "TITLEBAR", R(6, 3, 9, 9), R(0, 0, 9, 9), R(0, 9, 9, 9)) {
		ui.toggleMenu()
	}
	if ui.spriteBtn(gtx, &ui.btnMin, "TITLEBAR", R(244, 3, 9, 9), R(9, 0, 9, 9), R(9, 9, 9, 9)) {
		if !androidUI() {
			minimizeWindow(ui.winMain)
		}
	}
	if ui.spriteBtn(gtx, &ui.btnSize, "TITLEBAR", R(254, 3, 9, 9), R(0, 18, 9, 9), R(9, 18, 9, 9)) {
		if !androidUI() {
			toggleWindowScale(&ui.mainScale, ui.winMain, unit.Dp(275), unit.Dp(107))
			saveMainScale(ui.mainScale)
		}
	}
	if ui.spriteBtn(gtx, &ui.btnClose, "TITLEBAR", R(264, 3, 9, 9), R(18, 0, 9, 9), R(18, 9, 9, 9)) {
		ui.winMain.Perform(system.ActionClose)
	}
	if androidUI() {
		// canto superior direito: toque simples alterna o overlay
		// (era clique longo de 2s — trocado a pedido)
		shadeBtnZone(gtx, R(243, 0, 32, 11), &ui.shadeBtns, &ui.tagShadeClose,
			zoneAct{1e9, ui.toggleOverlay},
		)
	}

	// ---- clutter bar (decorativo) ----
	ui.spr(gtx, "TITLEBAR", R(304, 0, 8, 8), R(10, 22, 8, 8))
	ui.spr(gtx, "TITLEBAR", R(304, 8, 8, 7), R(10, 30, 8, 7))
	ui.spr(gtx, "TITLEBAR", R(304, 15, 8, 7), R(10, 37, 8, 7))
	ui.spr(gtx, "TITLEBAR", R(304, 22, 8, 8), R(10, 44, 8, 8))

	ui.lcdContent(gtx)
	if !ui.ovlFrozen() {
		ui.spectrumDraw(gtx, R(22, 39, 82, 22))
	}
	ui.infoRight(gtx)
	ui.volBal(gtx, R)
	ui.eqplBtns(gtx, R)
	ui.posBar(gtx, R)
	ui.transport(gtx, R)
	ui.shuffleRepeat(gtx, R)
}

// shadeBar desenha o "window shade" com todos os controles essenciais:
// transporte, título da faixa, tempo, volume, EQ/PL — estilo Winamp 5.
func (ui *uiState) shadeBar(gtx layout.Context, r image.Rectangle) {
	R := func(x, y, w, h int) image.Rectangle { return image.Rect(x, y, x+w, y+h) }

	// fundo: faixa superior do MAIN.png (0,0)-(275,12) esticada na barra
	ui.spr(gtx, "MAIN", R(0, 0, 275, 12), r)

	// ---- decorações: ícone de onda (menu) + logotipo "winamp" ----
	ui.sprFit(gtx, "TITLEBAR", R(144, 5, 40, 6), R(18, 5, 42, 7))

	dragArea(gtx, R(0, 0, 275, 18))
	dragAreaX11(gtx, R(0, 0, 275, 18), &ui.shadeMain, &ui.shadeMain)

	// lupa: poll no início p/ o estado valer já neste frame (a barra é
	// estática — sem o poll antecipado o Leave só valeria no próximo)
	ui.shadeHoverPoll(gtx)

	// botão do menu — depois do drag p/ receber os cliques
	if ui.spriteBtn(gtx, &ui.btnWave, "TITLEBAR", R(2, 2, 14, 14),
		R(27, 0, 16, 16), R(27, 0, 16, 16)) {
		ui.toggleMenu()
	}

	// ---- transporte: prev, play, pause, stop (fora da área da lupa) ----
	type tb struct {
		b   *uibtn
		x   int
		col int
		w   int
		fn  func()
	}
	btns := []tb{
		{&ui.btnPrev, 64, 0, 23, func() { ui.p.Prev(); ui.p.Play() }},
		{&ui.btnPlay, 77, 23, 23, func() { ui.p.Play() }},
		{&ui.btnPause, 90, 46, 23, func() { ui.p.Pause() }},
		{&ui.btnStop, 103, 69, 23, func() { ui.p.Pause(); _ = ui.p.SeekFraction(0) }},
	}
	for _, b := range btns {
		if ui.spriteBtn(gtx, b.b, "CBUTTONS", R(b.x, 3, 12, 12),
			R(b.col, 0, b.w, 18), R(b.col, 18, b.w, 18)) {
			b.fn()
		}
	}

	// a barra é sempre desenhada; a lupa (só o PL) cobre o botão
	// pequeno equivalente — desenhado por último, sem duplicar clique.
	// ---- next + eject ----
	if ui.spriteBtn(gtx, &ui.btnNext, "CBUTTONS", R(116, 3, 12, 12),
		R(92, 0, 22, 18), R(92, 18, 22, 18)) {
		ui.p.Next()
		ui.p.Play()
	}
	if ui.spriteBtn(gtx, &ui.btnEject, "CBUTTONS", R(135, 3, 12, 12),
		R(114, 0, 22, 16), R(114, 16, 22, 16)) && !ui.shadeLupaOn {
		ui.eject()
	}

	// ---- VU spectrum: do fim do eject (+2px) até o volume ----
	if !ui.ovlFrozen() {
		fillRect(gtx.Ops, R(149, 1, 36, 16), ui.mainPixel(45, 45))
		ui.spectrumDraw(gtx, R(149, 1, 36, 16))
	}

	// ---- fundo da caixa de tempo: pixel (115,45) do MAIN.bmp da skin ----
	fillRect(gtx.Ops, R(186, 2, 43, 15), ui.mainPixel(115, 45))

	// clique na caixa alterna tempo restante ↔ decorrido
	// (button sempre chamado p/ o over não travar; ação suprimida c/ lupa)
	if ui.button(gtx, &ui.btnTime, R(186, 2, 43, 15),
		func(gtx layout.Context, down bool) {}) && !ui.shadeLupaOn {
		ui.timeRemain = !ui.timeRemain
	}

	// ---- tempo sobre o sprite (glifos NUMBERS.png) ----
	if dur := ui.p.Duration(); dur > 0 {
		var s string
		if ui.timeRemain {
			rem := int((dur - ui.p.Position()).Seconds())
			if rem < 0 {
				rem = 0
			}
			s = fmt.Sprintf("-%d:%02d", rem/60, rem%60)
		} else {
			el := int(ui.p.Position().Seconds())
			if el < 0 {
				el = 0
			}
			s = fmt.Sprintf("%d:%02d", el/60, el%60)
		}
		w := 0
		for _, r := range s {
			if r >= '0' && r <= '9' {
				w += 8
			} else {
				w += 5
			}
		}
		x := 189 + (38-w)/2 - 5 + 4
		y := 3
		tc := ui.skinTextColor()
		for _, r := range s {
			gw := 5
			switch {
			case r >= '0' && r <= '9':
				gw = 8
				ui.sprFit(gtx, "NUMBERS", R(int(r-'0')*9, 0, 9, 13),
					image.Rect(x, y, x+gw, y+13))
			case r == '-':
				ui.plTextAt(gtx, "-", tc, image.Pt(x, y))
			case r == ':':
				ui.plTextAt(gtx, ":", tc, image.Pt(x, y))
			}
			x += gw
		}
	}

	// ---- PL (sempre visível — a lupa é só preview por cima) ----
	ui.eqplBtn(gtx, &ui.btnPL, "SHUFREP", R(232, 4, 12, 10), ui.plMain.plOpen,
		R(23, 62, 23, 11), R(69, 61, 23, 11), R(23, 73, 23, 11), R(69, 72, 23, 11),
		func() {
			if !ui.shadeLupaOn {
				ui.plMain.toggle()
			}
		})

	// ---- 2x/1x — desligado no Android ----
	if ui.spriteBtn(gtx, &ui.btnSize, "TITLEBAR", R(247, 3, 12, 12),
		R(0, 18, 9, 9), R(9, 18, 9, 9)) && !androidUI() && !ui.shadeLupaOn {
		h := unit.Dp(107)
		if ui.shadeMain.on {
			h = unit.Dp(18)
		}
		toggleWindowScale(&ui.mainScale, ui.winMain, unit.Dp(275), h)
		saveMainScale(ui.mainScale)
		wmShadeFull("sfrega", shadePx(ui.mainScale, 107))
		if ui.shadeMain.on {
			// janela shade foi redimensionada via X11 fora do Gio:
			// força o novo tamanho p/ não sobrar área branca
			wmResize("sfrega", 275*ui.mainScale, shadePx(ui.mainScale, 18))
		}
	}

	// ---- fechar ----
	if ui.spriteBtn(gtx, &ui.btnClose, "TITLEBAR", R(261, 3, 12, 12),
		R(18, 0, 9, 9), R(18, 9, 9, 9)) && !ui.shadeLupaOn {
		ui.winMain.Perform(system.ActionClose)
	}
	if ui.shadeLupaOn {
		ui.shadeLupa(gtx)
	}
	if androidUI() {
		shadeBtnZone(gtx, R(245, 0, 30, 18), &ui.shadeBtns, &ui.tagShadeClose,
			zoneAct{1e9, ui.toggleOverlay},
		)
	}

	// lupa: área do tracker por último na hit-tree + PassOp — recebe a
	// posição do mouse sem ocluir nem ser ocluído pelos botões.
	ui.shadeHoverArea(gtx)
}

// Geometria da lupa da barra compacta (coordenadas lógicas 275x18).
// A fileira começa em x131 — depois do fim do stop (x126) — p/ a
// célula RD não sobrepor o botão de transporte.
var (
	// shadeLupaPop: fundo+borda da fileira; shadeLupaRow: área dos 4
	// botões (qualquer perda de over aqui fecha a lupa); shadeLupaZone:
	// gatilho — o botão PL pequeno da barra.
	shadeLupaPop  = image.Rect(130, 0, 275, 18)
	shadeLupaRow  = image.Rect(130, 0, 275, 18)
	shadeLupaZone = image.Rect(229, 0, 247, 18)
	shadeLupaCell = [4]image.Rectangle{
		image.Rect(131, 0, 167, 18),
		image.Rect(167, 0, 203, 18),
		image.Rect(203, 0, 239, 18),
		image.Rect(239, 0, 275, 18),
	}
)

// shadeHoverPoll drena os eventos do tracker de mouse e decide se a
// lupa está visível: abre ao entrar na zona EQ/PL e permanece enquanto
// o ponteiro estiver sobre a fileira de botões.
func (ui *uiState) shadeHoverPoll(gtx layout.Context) {
	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target: &ui.shadeHov,
			Kinds:  pointer.Move | pointer.Enter | pointer.Leave | pointer.Press | pointer.Release | pointer.Drag | pointer.Cancel,
		})
		if !ok {
			break
		}
		e, ok := ev.(pointer.Event)
		if !ok {
			continue
		}
		if e.Kind == pointer.Leave {
			ui.shadePtrOk = false
		} else {
			ui.shadePtrOk = true
			ui.shadePtr = e.Position
		}
	}
	in := func(r image.Rectangle) bool {
		return ui.shadePtrOk &&
			ui.shadePtr.X >= float32(r.Min.X) && ui.shadePtr.X < float32(r.Max.X) &&
			ui.shadePtr.Y >= float32(r.Min.Y) && ui.shadePtr.Y < float32(r.Max.Y)
	}
	// os botões da barra ficam sempre montados (over não trava) —
	// posição do tracker + over dos botões cobertos pela fileira
	row := in(shadeLupaRow) || ui.btnEject.over || ui.btnTime.over ||
		ui.btnPL.over || ui.btnSize.over || ui.btnClose.over
	zone := in(shadeLupaZone) || ui.btnPL.over
	// hold só é segurado pela fileira quando a lupa está aberta —
	// fechada, a região da fileira é barra normal e não pode travar
	// a reabertura ao entrar na zona.
	inside := zone || (ui.shadeLupaOn && row)
	if !inside {
		ui.shadeLupaHold = false
	}
	// abre só com foco novo na zona (hold armado); permanece enquanto o
	// ponteiro estiver sobre a fileira de botões — qualquer perda fecha.
	ui.shadeLupaOn = (zone && !ui.shadeLupaHold) || (ui.shadeLupaOn && row)
	ui.shadeLupaHold = inside
}

// shadeHoverArea registra a área do tracker. Separada do poll porque a
// posição na hit-tree importa: por último + PassOp ela recebe eventos
// sem ocluir nem ser ocluída pelos botões da lupa.
func (ui *uiState) shadeHoverArea(gtx layout.Context) {
	pass := pointer.PassOp{}.Push(gtx.Ops)
	cs := clip.Rect(image.Rect(0, 0, 275, 18)).Push(gtx.Ops)
	event.Op(gtx.Ops, &ui.shadeHov)
	cs.Pop()
	pass.Pop()
}

// shadeLupa desenha a fileira ampliada RD/VD/EQ/PL sobre a barra
// compacta. Cada botão reproduz o sprite que já usa no player
// (GENEX+letras p/ RD/VD, SHUFREP 4 estados p/ EQ/PL) com escala
// uniforme — sem distorção.
func (ui *uiState) shadeLupa(gtx layout.Context) {
	fillRect(gtx.Ops, shadeLupaPop, color.NRGBA{R: 0x10, G: 0x12, B: 0x1E, A: 0xFF})
	dark := color.NRGBA{R: 0x10, G: 0x10, B: 0x18, A: 0xFF}

	// dst: área relativa da célula com 1px de respiro — o sprite
	// encosta na borda verde sem cobri-la, em escala proporcional.
	dst := image.Rect(1, 1, 35, 17)

	genex := func(i int, letter string, fn func()) {
		cell := shadeLupaCell[i]
		face := func(gtx layout.Context, down bool) {
			src := image.Rect(0, 0, 48, 16)
			if down {
				src = image.Rect(0, 16, 48, 31)
			}
			ui.sprFit(gtx, "GENEX", src, dst)
		}
		if ui.button(gtx, &ui.shadeLupaBtns[i], cell, face) {
			fn()
			ui.shadeLupaOn = false // fecha ao clicar — reabre só c/ novo foco
		}
		if letter != "" {
			ui.plTextMini(gtx, letter, dark, image.Pt(cell.Min.X+14, cell.Min.Y+6))
		}
	}
	genex(0, "RD", func() { ui.plRadio.toggle() })
	genex(1, "VD", func() { ui.plVideo.toggle() })

	eqpl := func(i int, open bool, n, p, s, sp image.Rectangle, fn func()) {
		cell := shadeLupaCell[i]
		face := func(gtx layout.Context, down bool) {
			src := n
			if open {
				src = s
			}
			if down {
				if open {
					src = sp
				} else {
					src = p
				}
			}
			ui.sprFitAspect(gtx, "SHUFREP", src, dst)
		}
		if ui.button(gtx, &ui.shadeLupaBtns[i], cell, face) {
			fn()
			ui.shadeLupaOn = false
		}
	}
	eqpl(2, ui.eqOpen,
		image.Rect(0, 62, 23, 73), image.Rect(46, 61, 69, 72),
		image.Rect(0, 73, 23, 84), image.Rect(46, 72, 69, 83),
		func() { ui.toggleEQ() })
	eqpl(3, ui.plMain.plOpen,
		image.Rect(23, 62, 46, 73), image.Rect(69, 61, 92, 72),
		image.Rect(23, 73, 46, 84), image.Rect(69, 72, 92, 83),
		func() { ui.plMain.toggle() })

	// borda verde da lupa (mesmo tom do overlay Android)
	rectBorder(gtx, shadeLupaPop, color.NRGBA{R: 0x30, G: 0xD0, B: 0x40, A: 0xFF})
}

// lcdContent desenha dígitos do tempo, título rolante e indicador play.
func (ui *uiState) lcdContent(gtx layout.Context) {
	R := func(x, y, w, h int) image.Rectangle { return image.Rect(x, y, x+w, y+h) }

	// clique nos dígitos alterna tempo restante ↔ decorrido
	if ui.button(gtx, &ui.btnLCD, R(26, 24, 66, 16),
		func(gtx layout.Context, down bool) {}) {
		ui.timeRemain = !ui.timeRemain
	}

	s := int(ui.p.Position().Seconds())
	if ui.timeRemain {
		if dur := ui.p.Duration(); dur > 0 {
			s = int((dur - ui.p.Position()).Seconds())
		}
	}
	if s < 0 {
		s = 0
	}
	mm, ss := (s/60)%100, s%60
	digits := []int{mm / 10, mm % 10, ss / 10, ss % 10}
	xs := []int{48, 60, 78, 90}
	if ui.timeRemain && ui.p.Duration() > 0 {
		ui.plTextAt(gtx, "-", ui.skinTextColor(), image.Pt(41, 26))
	}
	for i, d := range digits {
		ui.spr(gtx, "NUMBERS", R(d*9, 0, 9, 13), R(xs[i], 26, 9, 13))
	}
	ui.plTextAt(gtx, ":", ui.skinTextColor(), image.Pt(72, 26))

	// título com marquee em (111,24,154,12)
	streamTitle := ui.p.StreamTitle()
	title := streamTitle // rádio ao vivo (PlayStream)
	if title != "" {
		// acrescenta a música corrente vinda do metadado ICY do stream
		if icy := ui.p.StreamICY(); icy != "" {
			title += " - " + icy
		}
	}
	if title == "" {
		title, _ = ui.p.TrackTitle(ui.p.Index())
	}
	if title == "" {
		title = "sfrega"
	}
	// mede a largura real uma vez por título (evita intervalo morto no loop)
	if title != ui.marqueeTitle {
		ui.marqueeTitle = title
		ui.marqueeW = ui.measureText(gtx, title)
		ui.marqueeX = 0
	}
	viewW := 154
	// stream sempre rola (nome de rádio); faixas só quando excedem a área
	if ui.marqueeW > viewW || streamTitle != "" {
		if !ui.ovlFrozen() {
			ui.marqueeX--
		}
		// saiu totalmente pela esquerda → reaparece na direita e entra
		// deslizando (loop contínuo, sem salto)
		if ui.marqueeX <= -ui.marqueeW {
			ui.marqueeX = viewW
		}
	} else {
		ui.marqueeX = 0
	}
	cs := clip.Rect(R(111, 24, viewW, 12)).Push(gtx.Ops)
	// título com glifos 5x6 do TEXT.png (marquee próprio)
	ui.textGlyphsAt(gtx, title, 111+ui.marqueeX, 27)
	cs.Pop()

	// indicador play/pause/stop em (26,28)
	state := 2
	if ui.p.Playing() {
		state = 0
	} else if ui.p.Position() > 0 {
		state = 1
	}
	ui.spr(gtx, "PLAYPAUS", R(state*9, 0, 9, 9), R(26, 28, 9, 9))
	if ui.p.Playing() {
		ui.spr(gtx, "PLAYPAUS", R(39, 0, 3, 9), R(24, 28, 3, 9))
	}
}

// measureText mede a largura do título no marquee: glifos 5x6 do
// TEXT.png com avanço fixo de 5px por caractere.
func (ui *uiState) measureText(gtx layout.Context, txt string) int {
	return ui.plTextWidth(gtx, txt)
}

// txtMat retorna a matriz de material com cor para texto.
func (ui *uiState) txtMat(gtx layout.Context, c color.NRGBA) op.CallOp {
	m := op.Record(gtx.Ops)
	paint.ColorOp{Color: c}.Add(gtx.Ops)
	return m.Stop()
}

// mainPixel devolve o pixel (x,y) do bitmap MAIN da skin corrente.
func (ui *uiState) mainPixel(x, y int) color.NRGBA {
	if s := ui.skin.Load(); s != nil {
		if img := s.Get("MAIN"); img != nil {
			b := img.Bounds()
			if b.Dx() > x && b.Dy() > y {
				p := img.RGBAAt(b.Min.X+x, b.Min.Y+y)
				return color.NRGBA{R: p.R, G: p.G, B: p.B, A: 0xFF}
			}
		}
	}
	return color.NRGBA{R: 0, G: 0, B: 0, A: 0xFF}
}

// infoRight desenha indicador stereo/mono (aceso conforme os canais da faixa;
// nada quando não há faixa carregada) + kbps/kHz à direita.
func (ui *uiState) infoRight(gtx layout.Context) {
	R := func(x, y, w, h int) image.Rectangle { return image.Rect(x, y, x+w, y+h) }
	sr := ui.p.SampleRate()
	if sr == 0 {
		return // sem faixa carregada
	}
	if !ui.p.Playing() && ui.p.Position() == 0 {
		return // parado: sem indicador nem kbps/kHz (pausado segue ligado)
	}
	ch := ui.p.Channels()
	if ch == 2 && ui.p.Mono() {
		ch = 1 // essencialmente mono (L/R correlacionados)
	}
	switch ch {
	case 0:
	default:
		src := R(0, 0, 29, 12) // estéreo aceso
		if ch == 1 {
			src = R(29, 0, 29, 12) // mono aceso
		}
		ui.spr(gtx, "MONOSTER", src, R(187, 41, 29, 12))
	}

	// caixas dos valores: fundo = pixel (50,50) do MAIN.bmp da skin
	// (o MAIN.png das skins traz a área preta embutida no bitmap)
	boxBg := ui.mainPixel(50, 50)
	fillRect(gtx.Ops, R(109, 41, 18, 10), boxBg)
	fillRect(gtx.Ops, R(154, 41, 14, 10), boxBg)

	// valores puros na caixa entre o espectro e o indicador
	// (acima do volume): bitrate kbps + sample rate kHz
	fg := ui.skinTextColor()
	khz := fmt.Sprintf("%.0f", float64(sr)/1000)
	if kbps := ui.p.BitrateKbps(); kbps > 0 {
		s := fmt.Sprintf("%d", kbps)
		ui.plTextAt(gtx, s, fg, image.Pt(110, 41))
		// kHz 10px à direita da posição original (após "kbps  ")
		x := 110 + len(s)*5 + 30
		ui.plTextAt(gtx, khz, fg, image.Pt(x, 41))
	} else {
		ui.plTextAt(gtx, khz, fg, image.Pt(140, 41))
	}
}

// volBal desenha sliders de volume e balance com thumbs da skin.
func (ui *uiState) volBal(gtx layout.Context, R func(int, int, int, int) image.Rectangle) {
	ui.spr(gtx, "VOLUME", R(0, 0, 68, 13), R(107, 52, 68, 13))
	if !ui.volDrag.active {
		ui.volDrag.val = ui.specSensVal()
	}
	ui.spr(gtx, "VOLUME", R(15, 422, 14, 11), R(107+int(ui.volDrag.val*54), 53, 14, 11))
	ui.scrub(gtx, &ui.volDrag, R(107, 52, 68, 13))

	// número flutuante grande da sensibilidade (-5..+5) sobre o slider,
	// com contorno branco (texto vetorial ~5x o glifo 5x6); visível durante
	// o drag e faz fade out ~600ms após o release
	alpha := float32(0)
	if ui.volDrag.active {
		alpha = 1
	} else if d := time.Since(ui.sensFadeT); d < 600*time.Millisecond {
		alpha = 1 - float32(d)/float32(600*time.Millisecond)
	}
	if alpha > 0 {
		n := int(math.Round(float64(ui.volDrag.val-0.5) * 10))
		lbl := fmt.Sprintf("%d", n)
		bob := int(math.Sin(float64(time.Now().UnixMilli())/400.0) * 1.5)
		const sensSp = unit.Sp(40)
		dim := ui.textDim(gtx, ui.fontBold, sensSp, lbl)
		base := image.Pt(141-dim.X/2, 6+bob)
		white := color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
		op := paint.PushOpacity(gtx.Ops, alpha)
		for _, o := range [8]image.Point{{-2, 0}, {2, 0}, {0, -2}, {0, 2},
			{-2, -2}, {2, -2}, {-2, 2}, {2, 2}} {
			ui.textAt(gtx, ui.fontBold, sensSp, lbl, white, base.Add(o))
		}
		ui.textAt(gtx, ui.fontBold, sensSp, lbl, ui.skinTextColor(), base)
		op.Pop()
	}

	ui.spr(gtx, "BALANCE", R(9, 0, 38, 13), R(177, 52, 38, 13))
	if !ui.balDrag.active {
		si := 0
		best := 1e9
		for i, s := range speedVals {
			if d := math.Abs(ui.p.Speed() - s); d < best {
				best = d
				si = i
			}
		}
		ui.balDrag.val = (float32(si) + 0.5) / 8
	}
	ui.spr(gtx, "BALANCE", R(15, 422, 14, 11), R(177+int(ui.balDrag.val*24), 53, 14, 11))
	ui.scrub(gtx, &ui.balDrag, R(177, 52, 38, 13))

	// número flutuante da velocidade sobre o slider de balance,
	// mesmo esquema do número de sensibilidade
	alpha2 := float32(0)
	if ui.balDrag.active {
		alpha2 = 1
	} else if d := time.Since(ui.balFadeT); d < 600*time.Millisecond {
		alpha2 = 1 - float32(d)/float32(600*time.Millisecond)
	}
	if alpha2 > 0 {
		si := int(math.Round(float64(ui.balDrag.val)*8 - 0.5))
		if si < 0 {
			si = 0
		}
		if si > 7 {
			si = 7
		}
		lbl := speedLabels[si]
		bob := int(math.Sin(float64(time.Now().UnixMilli())/400.0) * 1.5)
		const sensSp = unit.Sp(40)
		dim := ui.textDim(gtx, ui.fontBold, sensSp, lbl)
		base := image.Pt(196-dim.X/2, 6+bob)
		white := color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
		op := paint.PushOpacity(gtx.Ops, alpha2)
		for _, o := range [8]image.Point{{-2, 0}, {2, 0}, {0, -2}, {0, 2},
			{-2, -2}, {2, -2}, {-2, 2}, {2, 2}} {
			ui.textAt(gtx, ui.fontBold, sensSp, lbl, white, base.Add(o))
		}
		ui.textAt(gtx, ui.fontBold, sensSp, lbl, ui.skinTextColor(), base)
		op.Pop()
	}
}

// eqplBtns desenha botões EQ e PL (SHUFREP.png, 4 estados).
func (ui *uiState) eqplBtns(gtx layout.Context, R func(int, int, int, int) image.Rectangle) {
	ui.eqplBtn(gtx, &ui.btnEQ, "SHUFREP", R(219, 51, 23, 11), ui.eqOpen,
		R(0, 62, 23, 11), R(46, 61, 23, 11), R(0, 73, 23, 11), R(46, 72, 23, 11),
		func() { ui.toggleEQ() })
	ui.eqplBtn(gtx, &ui.btnPL, "SHUFREP", R(242, 51, 23, 11), ui.plMain.plOpen,
		R(23, 62, 23, 11), R(69, 61, 23, 11), R(23, 73, 23, 11), R(69, 72, 23, 11),
		func() { ui.plMain.toggle() })

	// botões GENEX (solto/pressionado) acima do EQ e do PL, sem função;
	// letras da skin GEN: "RD" sobre o EQ, "VD" sobre o PL
	// GENEX: abre/fecha as janelas Radio (RD) e Video (VD).
	// fundo branco por baixo do sprite: fallback se o GENEX falhar.
	white := color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
	fillRect(gtx.Ops, R(219, 38, 23, 11), white)
	fillRect(gtx.Ops, R(242, 38, 23, 11), white)
	if ui.spriteBtn(gtx, &ui.btnGenex, "GENEX", R(219, 38, 23, 11),
		R(0, 0, 48, 16), R(0, 16, 48, 15)) {
		ui.plRadio.toggle()
	}
	if ui.spriteBtn(gtx, &ui.btnGenex2, "GENEX", R(242, 38, 23, 11),
		R(0, 0, 48, 16), R(0, 16, 48, 15)) {
		ui.plVideo.toggle()
	}
	dark := color.NRGBA{R: 0x10, G: 0x10, B: 0x18, A: 0xFF}
	ui.plTextMini(gtx, "RD", dark, image.Pt(230, 41))
	ui.plTextMini(gtx, "VD", dark, image.Pt(252, 41))
}

// plTextMini desenha s com glifos TEXT.png a ~75% do tamanho (4x5),
// pos = canto superior esquerdo do primeiro glifo.
func (ui *uiState) plTextMini(gtx layout.Context, s string, c color.NRGBA, pos image.Point) {
	x := pos.X
	for _, r := range textSanitize(s) {
		if g := ui.textGlyphTint(r, c); g != nil {
			blit(gtx, g, image.Rect(x, pos.Y, x+4, pos.Y+5))
			x += 4
			continue
		}
		x += ui.plFallbackChar(gtx, r, c, image.Pt(x, pos.Y))
	}
}

// eqplBtn desenha botão de 4 estados: normal/pressed/selected/sel+pressed.
func (ui *uiState) eqplBtn(gtx layout.Context, b *uibtn, name string, dst image.Rectangle, open bool, n, p, s, sp image.Rectangle, fn func()) bool {
	clicked := ui.button(gtx, b, dst, func(gtx layout.Context, down bool) {
		src := n
		if open {
			src = s
		}
		if down {
			if open {
				src = sp
			} else {
				src = p
			}
		}
		ui.spr(gtx, name, src, image.Rectangle{Max: dst.Size()})
	})
	if clicked {
		fn()
	}
	return clicked
}

// posBar desenha a barra de posição/seek (POSBAR.png).
func (ui *uiState) posBar(gtx layout.Context, R func(int, int, int, int) image.Rectangle) {
	ui.spr(gtx, "POSBAR", R(0, 0, 248, 10), R(16, 64, 248, 10))
	pos, dur := ui.p.Position(), ui.p.Duration()
	frac := 0.0
	if dur > 0 {
		frac = pos.Seconds() / dur.Seconds()
	}
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	if !ui.posDrag.active {
		ui.posDrag.val = float32(frac)
	}
	tx := 16 + int(float32(ui.posDrag.val)*219)
	ui.spr(gtx, "POSBAR", R(248, 0, 29, 10), R(tx, 64, 29, 10))
	ui.scrub(gtx, &ui.posDrag, R(16, 64, 248, 12))
}

// transport desenha prev/play/pause/stop/next/eject (CBUTTONS.png).
func (ui *uiState) transport(gtx layout.Context, R func(int, int, int, int) image.Rectangle) {
	type tb struct {
		b   *uibtn
		x   int
		col int
		w   int
		fn  func()
	}
	btns := []tb{
		{&ui.btnPrev, 16, 0, 23, func() { ui.p.Prev(); ui.p.Play() }},
		{&ui.btnPlay, 39, 23, 23, func() { ui.p.Play() }},
		{&ui.btnPause, 62, 46, 23, func() { ui.p.Pause() }},
		{&ui.btnStop, 85, 69, 23, func() { ui.p.Pause(); _ = ui.p.SeekFraction(0) }},
		{&ui.btnNext, 108, 92, 22, func() { ui.p.Next(); ui.p.Play() }},
	}
	for _, b := range btns {
		if ui.spriteBtn(gtx, b.b, "CBUTTONS", R(b.x, 79, b.w, 18),
			R(b.col, 0, b.w, 18), R(b.col, 18, b.w, 18)) {
			b.fn()
		}
	}
	if ui.spriteBtn(gtx, &ui.btnEject, "CBUTTONS", R(136, 80, 22, 16),
		R(114, 0, 22, 16), R(114, 16, 22, 16)) {
		ui.eject()
	}
}

// shuffleRepeat desenha botões repeat/shuffle (SHUFREP.png).
func (ui *uiState) shuffleRepeat(gtx layout.Context, R func(int, int, int, int) image.Rectangle) {
	// repeat em x=0 (28px), shuffle em x=28 (47px); y: 0 norm,15 pressed,30 sel,45 sel+pressed
	if ui.eqplBtn(gtx, &ui.btnShuf, "SHUFREP", R(211, 79, 28, 15), ui.repeat,
		R(0, 0, 28, 15), R(0, 15, 28, 15), R(0, 30, 28, 15), R(0, 45, 28, 15),
		func() { ui.repeat = !ui.repeat; ui.p.SetRepeat(ui.repeat); saveFlag("repeat.txt", ui.repeat) }) {
	}
	if ui.eqplBtn(gtx, &ui.btnRep, "SHUFREP", R(164, 79, 47, 15), ui.shuffle,
		R(28, 0, 47, 15), R(28, 15, 47, 15), R(28, 30, 47, 15), R(28, 45, 47, 15),
		func() { ui.shuffle = !ui.shuffle; ui.p.SetShuffle(ui.shuffle); saveFlag("shuffle.txt", ui.shuffle) }) {
	}
}
