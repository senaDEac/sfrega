package native

import (
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"gioui.org/app"
	"gioui.org/f32"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/unit"
	"gioui.org/widget"
)

// ovlFlagPath é o arquivo-sinal lido pelo OverlayService (Java): fica no
// filesDir (UserHomeDir no Android) — o CWD do processo é "/", então o
// caminho precisa ser absoluto.
func ovlFlagPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "/tmp"
	}
	return filepath.Join(home, "ovl.flag")
}

// ovlFullPath é o arquivo-sinal do modo expandido: o serviço Java lê para
// redimensionar a janela; o Go lê para decidir o desenho. Duplo-toque na
// faixa de drag (topo, território do Java) alterna o arquivo.
func ovlFullPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "/tmp"
	}
	return filepath.Join(home, "ovl.full")
}

// ovlOffPath é o marcador de "usuário desligou": sem ele, o boot liga o
// overlay por padrão (ovl.flag + ovl.full = player completo cobrindo o
// player, mesmo tamanho).
func ovlOffPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "/tmp"
	}
	return filepath.Join(home, "ovl.off")
}

// appFgPath é gravado pela GioActivity: existe enquanto o app está em
// foreground. Com o app ativo o overlay expande e trava sobre o player
// (o OverlayService faz o mesmo — os dois lados precisam concordar).
func appFgPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "/tmp"
	}
	return filepath.Join(home, "appfg.flag")
}

// ovlMenuTapPath é o arquivo-sinal do toque no botão wave da barra
// compacta: o Java consome a área (drag+círculo) e grava o arquivo —
// o Go lê aqui e abre o menu no loop principal.
func ovlMenuTapPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "/tmp"
	}
	return filepath.Join(home, "ovl.menutap")
}

func appFg() bool {
	_, err := os.Stat(appFgPath())
	return err == nil
}

func ovlFullOn() bool {
	// app em foreground: overlay sempre expandido (clone do player,
	// dockado pelo OverlayService). Em background vale o ovl.full.
	if appFg() {
		return true
	}
	_, err := os.Stat(ovlFullPath())
	return err == nil
}

// ovlTimeTapPath é o arquivo-sinal do toque curto no mostrador de tempo
// da barra compacta: o Java consome a zona (tap = flag, longo = toggle
// do ovl.full) e o Go alterna decorrido/restante ao ver o arquivo.
func ovlTimeTapPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "/tmp"
	}
	return filepath.Join(home, "ovl.timetap")
}

// mainReadyPath é o arquivo-sinal escrito pelo Go após o primeiro frame da
// janela principal: prova que winMain já consumiu o pareamento FIFO do
// rendezvous Gio. O OverlayService só cria seu GioView depois disso — sem
// isso a view do overlay podia "roubar" o pareamento do winMain (ou ser
// sobrescrita por um segundo newWindow pendente), trocando janela↔superfície
// e corrompendo os ops (panic slice bounds / concurrent map writes).
func mainReadyPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "/tmp"
	}
	return filepath.Join(home, "main.ready")
}

func writeMainReady() {
	if !androidUI() {
		return
	}
	_ = os.WriteFile(mainReadyPath(), []byte("1"), 0o644)
}

// ovlSizePath é o arquivo-sinal com o tamanho em px da janela principal
// ("L A"): o OverlayService usa a largura para dimensionar o overlay —
// como os dois lados derivam a escala de w/275, larguras iguais rendem
// o player em tamanho idêntico ao original.
func ovlSizePath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "/tmp"
	}
	return filepath.Join(home, "ovl.size")
}

var ovlSizeW, ovlSizeH int

// writeOvlSize grava o tamanho da winMain quando muda (chamada a cada
// frame — o cache evita reescrever o arquivo).
func writeOvlSize(w, h int) {
	if !androidUI() || (w == ovlSizeW && h == ovlSizeH) {
		return
	}
	ovlSizeW, ovlSizeH = w, h
	_ = os.WriteFile(ovlSizePath(), []byte(strconv.Itoa(w)+" "+strconv.Itoa(h)), 0o644)
}

// toggleOverlay alterna a flag que controla o overlay: o ticker sincroniza
// ovlWin com a existência do arquivo, e o serviço Java cria/remove a view.
// Não há Perform(ActionClose) no Android.
func (ui *uiState) toggleOverlay() {
	if !androidUI() {
		return
	}
	ui.mu.Lock()
	open := ui.ovlWin != nil
	ui.mu.Unlock()
	if open {
		ui.ovlOff()
		return
	}
	_ = os.Remove(ovlOffPath())
	_ = os.WriteFile(ovlFlagPath(), []byte("1"), 0o644)
}

// ovlOff desliga o overlay e marca para não voltar no próximo boot.
func (ui *uiState) ovlOff() {
	_ = os.WriteFile(ovlOffPath(), []byte("1"), 0o644)
	_ = os.Remove(ovlFlagPath())
	_ = os.Remove(ovlFullPath())
}

// syncOverlay alinha ovlWin com a flag ovl.flag (chamado com ui.mu preso).
// A criação do ovlWin só acontece depois do 1º frame do winMain
// (mainReady): o rendezvous Gio é FIFO — criar a janela do overlay antes
// disso podia sobrescrever o pareamento pendente do winMain.
func (ui *uiState) syncOverlay() {
	was := ui.ovlOpen.Load()
	_, err := os.Stat(ovlFlagPath())
	want := err == nil && ui.mainReady.Load()
	if want && ui.ovlWin == nil {
		w := new(app.Window)
		w.Option(
			app.Title("sfrega"),
			app.Decorated(false),
			app.Size(unit.Dp(320), unit.Dp(96)),
		)
		ui.ovlWin = w
		go ui.ovlLoop(w)
	} else if !want && ui.ovlWin != nil {
		ui.ovlWin = nil
		_ = os.Remove(ovlFullPath())
	}
	ui.ovlOpen.Store(ui.ovlWin != nil)
	// toggle detectado (Go ou Java): marca p/ a borda vermelha de feedback
	if ui.ovlOpen.Load() != was {
		ui.ovlFlashAt.Store(time.Now().UnixNano())
	}
}

// ovlFrozen indica que a janela principal deve congelar elementos
// animados (spectrum, marquee) — o overlay já os exibe e desenhar os
// dois custa CPU/GPU dobrado.
func (ui *uiState) ovlFrozen() bool {
	return androidUI() && ui.ovlOpen.Load()
}

// ovlLoop é o loop de eventos da janela overlay.
func (ui *uiState) ovlLoop(w *app.Window) {
	var ops op.Ops
	for {
		switch e := w.Event().(type) {
		case app.DestroyEvent:
			return
		case app.FrameEvent:
			gtx := app.NewContext(&ops, e)
			ui.layoutOvl(gtx, e)
			e.Frame(gtx.Ops)
		}
	}
}

// layoutOvl desenha o mini-player: faixa de arrasto no topo (36px físicos
// reservados — o Java move a janela quando o toque começa nela) e a barra
// de transporte 275x18 escalada para a largura toda.
func (ui *uiState) layoutOvl(gtx layout.Context, e app.FrameEvent) {
	W, H := e.Size.X, e.Size.Y
	// igual ao mk() da janela principal: sem isso o Metric herda a
	// densidade do Android e todo unit.Sp sai ~4x maior que o previsto
	gtx.Metric = unit.Metric{PxPerDp: 1, PxPerSp: 1}
	s := float32(W) / 275
	if s < 0.5 {
		s = 0.5
	}
	lw := int(float32(W) / s)
	lh := int(float32(H) / s)

	// overlay é uma janela TRANSLUCENT real: dá para ver o app atrás —
	// fundo totalmente transparente, só os sprites desenham conteúdo
	paint.FillShape(gtx.Ops, color.NRGBA{R: 0x14, G: 0x14, B: 0x18, A: 0x00},
		clip.Rect(image.Rect(0, 0, lw, lh)).Op())

	op.Affine(f32.Affine2D{}.Scale(f32.Pt(0, 0), f32.Pt(s, s))).Add(gtx.Ops)

	// modo full: a janela do overlay é EXATAMENTE o retângulo do player
	// (mesma posição/tamanho) — dá a impressão de que o player "virou"
	// overlay. O drag fica na titlebar (o Java reserva essa faixa).
	// modo compacto: barra 275x18 no topo + strip invisível de drag
	// (36px físicos) reservada pelo Java na parte de baixo.
	// borda de estado do overlay: verde fixa enquanto ligado; vermelha
	// por ~450ms após cada toggle (feedback do toque que ligou/desligou)
	var borderR image.Rectangle
	if ovlFullOn() {
		ui.ovlFullUI(gtx)
		borderR = image.Rect(0, 0, 275, 107)
	} else {
		// compacto: a barra desenha no topo (alinhada com o player); os
		// 36px físicos restantes ficam embaixo — é a área de drag/toggle
		// reservada pelo Java. Invisível, ninguém acha: desenhamos a
		// alça (3 tracinhos) centrada na strip, como no layout antigo.
		ui.ovlBar(gtx, image.Rect(0, 0, 275, 18))
		borderR = image.Rect(0, 0, 275, 18)
		dot := color.NRGBA{R: 0xCC, G: 0xCC, B: 0xD4, A: 0xDD}
		dy := 18 + (lh-18-3)/2
		dx0 := lw/2 - 13
		for i := 0; i < 3; i++ {
			cx := dx0 + i*9
			fillRect(gtx.Ops, image.Rect(cx, dy, cx+6, dy+3), dot)
		}
	}
	ui.ovlStateBorder(gtx, borderR)
}

// ovlStateBorder desenha a borda de estado do overlay: verde fixa
// enquanto ligado E o app em foreground (some ao ir p/ outro app);
// vermelha por ~450ms após o último toggle (feedback).
// Com o overlay desligado só aparece durante o flash vermelho.
func (ui *uiState) ovlStateBorder(gtx layout.Context, r image.Rectangle) {
	red := time.Since(time.Unix(0, ui.ovlFlashAt.Load())) < 450*time.Millisecond
	if !(ui.ovlOpen.Load() && appFg()) && !red {
		return
	}
	c := color.NRGBA{R: 0x30, G: 0xD0, B: 0x40, A: 0xFF}
	if red {
		c = color.NRGBA{R: 0xE0, G: 0x30, B: 0x30, A: 0xFF}
	}
	rectBorder(gtx, r, c)
}

// ovlPost enfileira uma ação para executar no loop da janela principal —
// o loop do overlay corre concorrente e não pode mutar estado de UI.
func (ui *uiState) ovlPost(fn func()) {
	if ui.ovlCmd == nil {
		return
	}
	select {
	case ui.ovlCmd <- fn:
	default:
	}
}

// ovlPostP enfileira comando de transporte p/ o goroutine dedicado —
// executa direto no player (thread-safe), sem depender de frames.
func (ui *uiState) ovlPostP(fn func()) {
	if ui.ovlPCmd == nil {
		return
	}
	select {
	case ui.ovlPCmd <- fn:
	default:
	}
}

// ovlBar é a shadeBar idêntica para o overlay compacto: mesma decoração,
// menu, transporte, VU, volume, EQ/PL e fechar — com widgets próprios
// (ovlBtns/ovlVol/ovlFullBtns/ovlSpec*) e ações serializadas via ovlPost.
func (ui *uiState) ovlBar(gtx layout.Context, r image.Rectangle) {
	R := func(x, y, w, h int) image.Rectangle { return image.Rect(x, y, x+w, y+h) }

	ui.spr(gtx, "MAIN", R(0, 0, 275, 12), r)

	// ---- decoração: logotipo "winamp" — 2px após o wave, antes dos botões ----
	logoR := R(25, 5, 42, 7) // x25-67: wave termina em x23 (+2px), botões em x72 (+5px)
	ui.sprFit(gtx, "TITLEBAR", R(144, 5, 40, 6), logoR)

	// botão do menu — mesmo tamanho dos botões de transporte (21x17)
	waveR := R(2, 1, 21, 17)
	if ui.spriteBtn(gtx, &ui.ovlFullBtns[0], "TITLEBAR", waveR,
		R(27, 0, 16, 16), R(27, 0, 16, 16)) {
		ui.ovlPost(ui.toggleMenu)
	}

	// ---- transporte equidistante no espaço livre (menu → spectrum):
	// prev, play, pause, stop, next — 17x17, gap uniforme ----
	const blkX0, blkX1 = 72, 203 // 5px após o fim do logo, antes do spectrum
	btnW := 21                   // 17 + 2px de cada lado
	gap := (blkX1 - blkX0 - 5*btnW) / 4
	type tb struct {
		b   *uibtn
		x   int
		col int
		w   int
		fn  func()
	}
	postP := func(fn func()) { ui.ovlPostP(fn) }
	// cluster encostado: prev+play+pause+stop+next um ao lado do outro
	cx := blkX0 + gap - 5
	btns := []tb{
		{&ui.ovlBtns[0], cx, 0, 23, func() { postP(func() { ui.p.Prev(); ui.p.Play() }) }},
		{&ui.ovlBtns[1], cx + btnW, 23, 23, func() { postP(func() { ui.p.Play() }) }},
		{&ui.ovlBtns[2], cx + 2*btnW, 46, 23, func() { postP(func() { ui.p.Pause() }) }},
		{&ui.ovlBtns[3], cx + 3*btnW, 69, 23, func() { postP(func() { ui.p.Pause(); _ = ui.p.SeekFraction(0) }) }},
		{&ui.ovlBtns[4], cx + 4*btnW, 92, 22, func() { postP(func() { ui.p.Next(); ui.p.Play() }) }},
	}
	for _, b := range btns {
		if ui.spriteBtn(gtx, b.b, "CBUTTONS", R(b.x, 1, btnW, 17),
			R(b.col, 0, b.w, 18), R(b.col, 18, b.w, 18)) {
			b.fn()
		}
	}

	// ---- espectro VU + contador de tempo: iguais ao shadeBar do
	// desktop (mesmo tamanho/características), adaptados p/ widgets ovl
	ui.spectrumDrawP(gtx, R(183, 1, 36, 16), &ui.ovlSpecPeaks, &ui.ovlSpecCap)

	// caixa de tempo 43x15: o toque é consumido pelo Java (inTimeZone) —
	// tap curto grava ovl.timetap (poller alterna ovlTimeRemain) e o
	// long-press alterna compacto↔expandido via toggleFull
	fillRect(gtx.Ops, R(220, 2, 43, 15), color.NRGBA{R: 0, G: 0, B: 0, A: 0xFF})
	if dur := ui.p.Duration(); dur > 0 {
		var s string
		if ui.ovlTimeRemain.Load() {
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
		x := 220 + 2 + (38-w)/2
		y := 3
		green := color.NRGBA{R: 0, G: 0xFF, B: 0, A: 0xFF}
		for _, r := range s {
			gw := 5
			switch {
			case r >= '0' && r <= '9':
				gw = 8
				ui.sprFit(gtx, "NUMBERS", R(int(r-'0')*9, 0, 9, 13),
					image.Rect(x, y, x+gw, y+13))
			case r == '-':
				fillRect(gtx.Ops, image.Rect(x+1, y+6, x+4, y+7), green)
			case r == ':':
				fillRect(gtx.Ops, image.Rect(x+2, y+3, x+3, y+5), green)
				fillRect(gtx.Ops, image.Rect(x+2, y+8, x+3, y+10), green)
			}
			x += gw
		}
	}
}

// ---- modo expandido: clone visual do player completo ----
//
// Desenha o equivalente ao layoutMain (não-shade) usando APENAS widgets
// próprios (ovlFullBtns/ovlBal/ovlPos/ovlVol) e estado somente-leitura.
// Toda mutação vai por ovlPost → loop principal. O drag da janela fica na
// faixa de 30px do Java, então o titlebar aqui é só decorativo + botões.

// ovlEqplBtn é o eqplBtn com ação serializada pelo loop principal.
func (ui *uiState) ovlEqplBtn(gtx layout.Context, b *uibtn, name string, dst image.Rectangle, open bool, n, p, s, sp image.Rectangle, fn func()) {
	ui.eqplBtn(gtx, b, name, dst, open, n, p, s, sp, func() { ui.ovlPost(fn) })
}

// ovlLcd desen ha os dígitos do LCD + título marquee (estado próprio —
// o marqueeX/W da janela principal não pode ser compartilhado).
func (ui *uiState) ovlLcd(gtx layout.Context) {
	R := func(x, y, w, h int) image.Rectangle { return image.Rect(x, y, x+w, y+h) }

	s := int(ui.p.Position().Seconds())
	if s < 0 {
		s = 0
	}
	mm, ss := (s/60)%100, s%60
	digits := []int{mm / 10, mm % 10, ss / 10, ss % 10}
	xs := []int{39, 51, 69, 81}
	for i, d := range digits {
		ui.spr(gtx, "NUMBERS", R(d*9, 0, 9, 13), R(xs[i], 26, 9, 13))
	}
	green := color.NRGBA{R: 0, G: 0xFF, B: 0, A: 0xFF}
	fillRect(gtx.Ops, R(63, 29, 1, 2), green)
	fillRect(gtx.Ops, R(63, 32, 1, 2), green)
	fillRect(gtx.Ops, R(64, 29, 1, 2), green)
	fillRect(gtx.Ops, R(64, 32, 1, 2), green)

	// título com marquee próprio em (111,24,154,12)
	streamTitle := ui.p.StreamTitle()
	title := streamTitle
	if title != "" {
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
	if title != ui.ovlMarqueeTitle {
		ui.ovlMarqueeTitle = title
		ui.ovlMarqueeW = ui.measureText(gtx, title)
		ui.ovlMarqueeX = 0
	}
	viewW := 154
	if ui.ovlMarqueeW > viewW || streamTitle != "" {
		ui.ovlMarqueeX--
		if ui.ovlMarqueeX <= -ui.ovlMarqueeW {
			ui.ovlMarqueeX = viewW
		}
	} else {
		ui.ovlMarqueeX = 0
	}
	cs := clip.Rect(R(111, 24, viewW, 12)).Push(gtx.Ops)
	off := op.Offset(image.Pt(111+ui.ovlMarqueeX, 26)).Push(gtx.Ops)
	gtxW := gtx
	gtxW.Constraints = layout.Constraints{Max: image.Pt(8192, 8192)}
	ui.shapeMu.Lock()
	widget.Label{MaxLines: 1}.Layout(gtxW, ui.shaper, ui.fontMono, unit.Sp(8), title, ui.txtMat(gtx, green))
	ui.shapeMu.Unlock()
	off.Pop()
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

// ovlFullUI desenha o player completo (clone do layoutMain não-shade) na
// área lógica 275x107 a partir da origem do gtx corrente.
func (ui *uiState) ovlFullUI(gtx layout.Context) {
	R := func(x, y, w, h int) image.Rectangle { return image.Rect(x, y, x+w, y+h) }
	post := func(fn func()) { ui.ovlPost(fn) }

	ui.spr(gtx, "MAIN", R(0, 0, 275, 107), R(0, 0, 275, 107))

	// ---- titlebar: sprites + botões (sem dragArea — o Java move a janela) ----
	ui.spr(gtx, "TITLEBAR", R(47, 0, 222, 11), R(20, 0, 222, 11))
	ui.spr(gtx, "TITLEBAR", R(304, 0, 8, 8), R(10, 22, 8, 8))
	ui.spr(gtx, "TITLEBAR", R(304, 8, 8, 7), R(10, 30, 8, 7))
	ui.spr(gtx, "TITLEBAR", R(304, 15, 8, 7), R(10, 37, 8, 7))
	ui.spr(gtx, "TITLEBAR", R(304, 22, 8, 8), R(10, 44, 8, 8))

	if ui.spriteBtn(gtx, &ui.ovlFullBtns[0], "TITLEBAR", R(6, 3, 9, 9),
		R(0, 0, 9, 9), R(0, 9, 9, 9)) {
		post(ui.toggleMenu)
	}
	// cluster de botões de janela: no Android 2x/1x e minimizar são
	// desligados — os três apenas fecham o overlay (mesma ação do ✕)
	closeOvl := func() { ui.ovlOff() }
	if ui.spriteBtn(gtx, &ui.ovlFullBtns[1], "TITLEBAR", R(244, 3, 9, 9),
		R(9, 0, 9, 9), R(9, 9, 9, 9)) {
		closeOvl()
	}
	if ui.spriteBtn(gtx, &ui.ovlFullBtns[2], "TITLEBAR", R(254, 3, 9, 9),
		R(0, 18, 9, 9), R(9, 18, 9, 9)) {
		closeOvl()
	}
	if ui.spriteBtn(gtx, &ui.ovlFullBtns[3], "TITLEBAR", R(264, 3, 9, 9),
		R(18, 0, 9, 9), R(18, 9, 9, 9)) {
		closeOvl()
	}

	ui.ovlLcd(gtx)
	// espectro do clone: arrays próprios do overlay (ovlSpec*) — a race
	// que omitia este desenho foi resolvida por spectrumDrawP
	ui.spectrumDrawP(gtx, R(22, 39, 82, 22), &ui.ovlSpecPeaks, &ui.ovlSpecCap)
	ui.infoRight(gtx)

	// ---- volume + balance (ovlVol/ovlBal) ----
	ui.spr(gtx, "VOLUME", R(0, 0, 68, 13), R(107, 52, 68, 13))
	ui.spr(gtx, "VOLUME", R(15, 422, 14, 11), R(107+int(ui.ovlVol.val*54), 53, 14, 11))
	ui.scrub(gtx, &ui.ovlVol, R(107, 52, 68, 13))

	ui.spr(gtx, "BALANCE", R(9, 0, 38, 13), R(177, 52, 38, 13))
	ui.spr(gtx, "BALANCE", R(15, 422, 14, 11), R(177+int(ui.ovlBal.val*24), 53, 14, 11))
	ui.scrub(gtx, &ui.ovlBal, R(177, 52, 38, 13))

	// ---- posBar (seek) com ovlPos ----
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
	if !ui.ovlPos.active {
		ui.ovlPos.val = float32(frac)
	}
	tx := 16 + int(float32(ui.ovlPos.val)*219)
	ui.spr(gtx, "POSBAR", R(248, 0, 29, 10), R(tx, 64, 29, 10))
	ui.scrub(gtx, &ui.ovlPos, R(16, 64, 248, 12))

	// ---- transporte: comandos puros de player vão por ovlPostP (não
	// dependem de frames da janela principal — funcionam em background)
	type tb struct {
		b   *uibtn
		x   int
		col int
		w   int
		fn  func()
	}
	postP := func(fn func()) { ui.ovlPostP(fn) }
	btns := []tb{
		{&ui.ovlBtns[0], 16, 0, 23, func() { postP(func() { ui.p.Prev(); ui.p.Play() }) }},
		{&ui.ovlBtns[1], 39, 23, 23, func() { postP(func() { ui.p.Play() }) }},
		{&ui.ovlBtns[2], 62, 46, 23, func() { postP(func() { ui.p.Pause() }) }},
		{&ui.ovlBtns[3], 85, 69, 23, func() { postP(func() { ui.p.Pause(); _ = ui.p.SeekFraction(0) }) }},
		{&ui.ovlBtns[4], 108, 92, 22, func() { postP(func() { ui.p.Next(); ui.p.Play() }) }},
	}
	for _, b := range btns {
		if ui.spriteBtn(gtx, b.b, "CBUTTONS", R(b.x, 79, b.w, 18),
			R(b.col, 0, b.w, 18), R(b.col, 18, b.w, 18)) {
			b.fn()
		}
	}
	if ui.spriteBtn(gtx, &ui.ovlBtns[5], "CBUTTONS", R(136, 80, 22, 16),
		R(114, 0, 22, 16), R(114, 16, 22, 16)) {
		postP(ui.eject)
	}

	// ---- shuffle/repeat ----
	ui.ovlEqplBtn(gtx, &ui.ovlFullBtns[8], "SHUFREP", R(211, 79, 28, 15), ui.repeat,
		R(0, 0, 28, 15), R(0, 15, 28, 15), R(0, 30, 28, 15), R(0, 45, 28, 15),
		func() {
			ui.repeat = !ui.repeat
			ui.p.SetRepeat(ui.repeat)
			saveFlag("repeat.txt", ui.repeat)
		})
	ui.ovlEqplBtn(gtx, &ui.ovlFullBtns[9], "SHUFREP", R(164, 79, 47, 15), ui.shuffle,
		R(28, 0, 47, 15), R(28, 15, 47, 15), R(28, 30, 47, 15), R(28, 45, 47, 15),
		func() {
			ui.shuffle = !ui.shuffle
			ui.p.SetShuffle(ui.shuffle)
			saveFlag("shuffle.txt", ui.shuffle)
		})

	// ---- lupa de toque (RD/VD/EQ/PL) — por último p/ a lupa ficar
	// por cima de todo o conteúdo ----
	ui.ovlLupaBtns(gtx)
}

// lupa é o estado do efeito lupa: Press na fileira de botões abre um
// zoom da região e o Release ativa o botão sob o dedo.
type lupa struct {
	tag    event.Tag
	active bool
	pos    f32.Point
}

// ovlLupaBtnRect devolve o retângulo (espaço 275) do botão i:
// 0=RD 1=VD 2=EQ 3=PL.
func ovlLupaBtnRect(i int) image.Rectangle {
	switch i {
	case 0:
		return image.Rect(219, 38, 242, 49)
	case 1:
		return image.Rect(242, 38, 265, 49)
	case 2:
		return image.Rect(219, 51, 242, 62)
	default:
		return image.Rect(242, 51, 265, 62)
	}
}

// ovlLupaHot retorna o índice do botão sob p (-1 = nenhum).
func ovlLupaHot(p f32.Point) int {
	for i := 0; i < 4; i++ {
		r := ovlLupaBtnRect(i)
		if p.X >= float32(r.Min.X) && p.X < float32(r.Max.X) &&
			p.Y >= float32(r.Min.Y) && p.Y < float32(r.Max.Y) {
			return i
		}
	}
	return -1
}

const ovlLupaK = 3

// ovlLupaArea é a união dos 4 botões + glifos no espaço 275.
func ovlLupaArea() image.Rectangle { return image.Rect(219, 38, 265, 62) }

// ovlLupaMag é o retângulo FIXO da janela de zoom (centrada na fileira).
func ovlLupaMag() image.Rectangle {
	area := ovlLupaArea()
	mw, mh := area.Dx()*ovlLupaK, area.Dy()*ovlLupaK
	mx := (area.Min.X+area.Max.X)/2 - mw/2
	my := (area.Min.Y+area.Max.Y)/2 - mh/2
	b := image.Rect(0, 0, 275, 107)
	if mx < b.Min.X+1 {
		mx = b.Min.X + 1
	}
	if mx+mw > b.Max.X-1 {
		mx = b.Max.X - 1 - mw
	}
	if my < b.Min.Y+1 {
		my = b.Min.Y + 1
	}
	if my+mh > b.Max.Y-1 {
		my = b.Max.Y - 1 - mh
	}
	return image.Rect(mx, my, mx+mw, my+mh)
}

// ovlLupaHotZoom mapeia a posição do dedo (na janela de zoom) de volta
// para a região original e retorna o botão resultante. Dedos fora da
// lupa são presos nas bordas.
func ovlLupaHotZoom(p f32.Point) int {
	area := ovlLupaArea()
	mag := ovlLupaMag()
	vx := float32(area.Min.X) + (p.X-float32(mag.Min.X))/ovlLupaK
	vy := float32(area.Min.Y) + (p.Y-float32(mag.Min.Y))/ovlLupaK
	if vx < float32(area.Min.X) {
		vx = float32(area.Min.X)
	}
	if vx > float32(area.Max.X-1) {
		vx = float32(area.Max.X - 1)
	}
	if vy < float32(area.Min.Y) {
		vy = float32(area.Min.Y)
	}
	if vy > float32(area.Max.Y-1) {
		vy = float32(area.Max.Y - 1)
	}
	return ovlLupaHot(f32.Point{X: vx, Y: vy})
}

// ovlLupaBtns desenha RD/VD/EQ/PL com um input próprio: o Press abre a
// lupa (zoom da região seguindo o dedo), o Drag move o destaque e o
// Release dispara a ação do botão sob o dedo.
func (ui *uiState) ovlLupaBtns(gtx layout.Context) {
	area := ovlLupaArea()
	l := &ui.ovlLupa
	hot := -1
	if l.active {
		hot = ovlLupaHotZoom(l.pos)
	}

	ui.ovlLupaFaces(gtx, func(r image.Rectangle) image.Rectangle { return r }, hot)

	// input da lupa cobre a área — registrado depois dos sprites, ganha o Press
	cs := clip.Rect(area).Push(gtx.Ops)
	event.Op(gtx.Ops, &l.tag)
	cs.Pop()
	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target: &l.tag,
			Kinds:  pointer.Press | pointer.Drag | pointer.Move | pointer.Release | pointer.Cancel,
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
			l.active = true
			l.pos = e.Position
		case pointer.Drag, pointer.Move:
			if l.active {
				l.pos = e.Position
			}
		case pointer.Release:
			if l.active {
				l.active = false
				ui.ovlLupaFire(e.Position)
			}
		case pointer.Cancel:
			l.active = false
		}
	}
	if l.active {
		hot = ovlLupaHotZoom(l.pos)
	} else {
		hot = -1
	}

	// destaque verde no botão que será ativado no release
	if hot >= 0 {
		rectBorder(gtx, ovlLupaBtnRect(hot), color.NRGBA{R: 0x30, G: 0xD0, B: 0x40, A: 0xFF})
	}

	if !l.active {
		return
	}

	// lupa: posição FIXA — centrada na fileira de botões (não segue o dedo)
	const k = ovlLupaK
	mag := ovlLupaMag()
	mx, my := mag.Min.X, mag.Min.Y
	fillRect(gtx.Ops, mag, color.NRGBA{R: 0x10, G: 0x10, B: 0x18, A: 0xF2})
	mapR := func(r image.Rectangle) image.Rectangle {
		return image.Rect(
			mx+(r.Min.X-area.Min.X)*k,
			my+(r.Min.Y-area.Min.Y)*k,
			mx+(r.Max.X-area.Min.X)*k,
			my+(r.Max.Y-area.Min.Y)*k)
	}
	mc := clip.Rect(mag).Push(gtx.Ops)
	ui.ovlLupaFaces(gtx, mapR, hot)
	mc.Pop()
	// borda clara + destaque do botão quente dentro da lupa
	bc := color.NRGBA{R: 0xCC, G: 0xCC, B: 0xD4, A: 0xFF}
	for _, br := range []image.Rectangle{
		image.Rect(mag.Min.X, mag.Min.Y, mag.Max.X, mag.Min.Y+1),
		image.Rect(mag.Min.X, mag.Max.Y-1, mag.Max.X, mag.Max.Y),
		image.Rect(mag.Min.X, mag.Min.Y, mag.Min.X+1, mag.Max.Y),
		image.Rect(mag.Max.X-1, mag.Min.Y, mag.Max.X, mag.Max.Y),
	} {
		fillRect(gtx.Ops, br, bc)
	}
	if hot >= 0 {
		rectBorder(gtx, mapR(ovlLupaBtnRect(hot)), color.NRGBA{R: 0x30, G: 0xD0, B: 0x40, A: 0xFF})
	}
}

// ovlLupaFaces desenha os 4 botões + glifos; mapR mapeia o retângulo do
// espaço 275 para o destino (identidade = posição real, escala = lupa).
// hot (-1..3) marca o botão sob o dedo (estado pressionado).
func (ui *uiState) ovlLupaFaces(gtx layout.Context, mapR func(image.Rectangle) image.Rectangle, hot int) {
	R := func(x, y, w, h int) image.Rectangle { return image.Rect(x, y, x+w, y+h) }
	genexN, genexP := R(0, 0, 48, 16), R(0, 16, 48, 15)

	src := genexN
	if hot == 0 {
		src = genexP
	}
	ui.sprFit(gtx, "GENEX", src, mapR(R(219, 38, 23, 11)))
	src = genexN
	if hot == 1 {
		src = genexP
	}
	ui.sprFit(gtx, "GENEX", src, mapR(R(242, 38, 23, 11)))

	src = R(0, 62, 23, 11)
	if ui.eqOpen {
		src = R(0, 73, 23, 11)
	}
	if hot == 2 {
		if ui.eqOpen {
			src = R(46, 72, 23, 11)
		} else {
			src = R(46, 61, 23, 11)
		}
	}
	ui.sprFit(gtx, "SHUFREP", src, mapR(R(219, 51, 23, 11)))

	src = R(23, 62, 23, 11)
	if ui.plMain.plOpen {
		src = R(23, 73, 23, 11)
	}
	if hot == 3 {
		if ui.plMain.plOpen {
			src = R(69, 72, 23, 11)
		} else {
			src = R(69, 61, 23, 11)
		}
	}
	ui.sprFit(gtx, "SHUFREP", src, mapR(R(242, 51, 23, 11)))

	ltrR := image.Rect(125, 89, 130, 95)
	ltrD := image.Rect(25, 89, 29, 95)
	ltrV := image.Rect(153, 89, 158, 95)
	dark := color.NRGBA{R: 0x10, G: 0x10, B: 0x18, A: 0xFF}
	ui.sprGlyph(gtx, "GEN", ltrR, mapR(R(225, 40, 5, 6)), dark)
	ui.sprGlyph(gtx, "GEN", ltrD, mapR(R(231, 40, 4, 6)), dark)
	ui.sprGlyph(gtx, "GEN", ltrV, mapR(R(248, 40, 5, 6)), dark)
	ui.sprGlyph(gtx, "GEN", ltrD, mapR(R(254, 40, 4, 6)), dark)
}

// ovlLupaFire dispara a ação do botão sob pos no release da lupa —
// a posição é mapeada pela janela de zoom (mesmo critério do destaque).
func (ui *uiState) ovlLupaFire(pos f32.Point) {
	var fn func()
	switch ovlLupaHotZoom(pos) {
	case 0:
		fn = ui.plRadio.toggle
	case 1:
		fn = ui.plVideo.toggle
	case 2:
		fn = ui.toggleEQ
	case 3:
		fn = ui.plMain.toggle
	default:
		return
	}
	ui.ovlPost(fn)
	// traz o app p/ primeiro plano: o poller do OverlayService vê o
	// ovlfg.flag e dá startActivity na GioActivity (sem picker —
	// pickreq.flag abriria o seletor de arquivos)
	if p := ovlFgPath(); p != "" {
		_ = os.WriteFile(p, []byte("1"), 0o644)
	}
}

// ovlFgPath é o arquivo-sinal de "trazer app p/ frente" gravado pela
// lupa de toque; lido pelo poller do OverlayService.
func ovlFgPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "/tmp"
	}
	return filepath.Join(home, "ovlfg.flag")
}

