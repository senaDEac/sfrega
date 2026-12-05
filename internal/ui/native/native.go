// Package native implementa a interface gráfica do sfrega com Gio,
// clonando visualmente o Winamp 2.x (janela principal, equalizador,
// playlist) de forma independente de navegador.
package native

import (
	"embed"
	"fmt"
	"image"
	"image/color"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gioui.org/app"
	"gioui.org/f32"
	"gioui.org/font"
	"gioui.org/font/opentype"
	"gioui.org/io/event"
	"gioui.org/io/pointer"
	"gioui.org/io/system"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/op/paint"
	"gioui.org/text"
	"gioui.org/unit"
	"gioui.org/widget"

	xdraw "golang.org/x/image/draw"

	"sfrega/internal/player"
	"sfrega/internal/skins"
	"sfrega/internal/spectrum"
)

// Paleta Winamp 2.x (skin clássica cinza).

// ontopWinNames são as janelas que seguem o flag always-on-top.
var ontopWinNames = []string{"sfrega", "Equalizador", "Playlist", "Radio", "Video", "Menu", "Confirmar"}

var (
	colWindowTop   = color.NRGBA{R: 0xC0, G: 0xC0, B: 0xC0, A: 0xFF}
	colWindowBot   = color.NRGBA{R: 0x80, G: 0x80, B: 0x80, A: 0xFF}
	colBevelLight  = color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}
	colBevelDark   = color.NRGBA{R: 0x40, G: 0x40, B: 0x40, A: 0xFF}
	colBevelDk2    = color.NRGBA{R: 0x80, G: 0x80, B: 0x80, A: 0xFF}
	colLCDTop      = color.NRGBA{R: 0x0A, G: 0x3D, B: 0x0A, A: 0xFF}
	colLCDBot      = color.NRGBA{R: 0x02, G: 0x1A, B: 0x02, A: 0xFF}
	colLCDText     = color.NRGBA{R: 0x7F, G: 0xFF, B: 0x7F, A: 0xFF}
	colLCDTextDim  = color.NRGBA{R: 0x2F, G: 0x8F, B: 0x2F, A: 0xFF}
	colBtnTop      = color.NRGBA{R: 0xE8, G: 0xE8, B: 0xE8, A: 0xFF}
	colBtnBot      = color.NRGBA{R: 0xA8, G: 0xA8, B: 0xA8, A: 0xFF}
	colBtnEdge     = color.NRGBA{R: 0x60, G: 0x60, B: 0x60, A: 0xFF}
	colSpecBg      = color.NRGBA{R: 0x05, G: 0x05, B: 0x05, A: 0xFF}
	colSpecBar     = color.NRGBA{R: 0x33, G: 0xFF, B: 0x66, A: 0xFF}
	colSpecBarDim  = color.NRGBA{R: 0x1A, G: 0x7A, B: 0x2A, A: 0xFF}
	colTitlebarTop = color.NRGBA{R: 0x30, G: 0x30, B: 0x30, A: 0xFF}
	colTitlebarBot = color.NRGBA{R: 0x10, G: 0x10, B: 0x10, A: 0xFF}
	colTitleText   = color.NRGBA{R: 0xC8, G: 0xC8, B: 0xC8, A: 0xFF}
	colListBg      = color.NRGBA{R: 0x10, G: 0x10, B: 0x10, A: 0xFF}
	colListSel     = color.NRGBA{R: 0x2A, G: 0x5A, B: 0x2A, A: 0xFF}
	colListText    = color.NRGBA{R: 0xBB, G: 0xBB, B: 0xBB, A: 0xFF}
	colListSelText = color.NRGBA{R: 0x7F, G: 0xFF, B: 0x7F, A: 0xFF}
	colEqBg        = color.NRGBA{R: 0x1A, G: 0x1A, B: 0x1A, A: 0xFF}
)

//go:embed fonts/*.ttf
var fontFS embed.FS

// androidUI é true no Android (gomobile): janela única, painéis internos.
func androidUI() bool { return runtime.GOOS == "android" }

// Painéis internos do Android (janela única): uma janela secundária por vez.
const (
	panelNone = iota
	panelEQ
	panelMenu
)

// closeAllPanels desliga todos os paineis (Android). Caller segura ui.mu.
func (ui *uiState) closeAllPanels() {
	ui.panelKind = panelNone
	ui.panelPL = nil
	ui.eqOpen = false
	ui.menuOpen = false
	for _, pl := range []*plw{ui.plMain, ui.plRadio, ui.plVideo} {
		if pl != nil {
			pl.plOpen = false
		}
	}
}

// invalidateMain agenda novo frame da janela principal (nil-safe).
func (ui *uiState) invalidateMain() {
	if ui.winMain != nil {
		ui.winMain.Invalidate()
	}
	if ui.ovlWin != nil {
		ui.ovlWin.Invalidate()
	}
}

// postMain enfileira uma ação para o loop da janela principal — usado por
// timers (long-press do shade) que disparam fora da thread de eventos.
func (ui *uiState) postMain(fn func()) {
	if ui.mainCmd == nil {
		return
	}
	select {
	case ui.mainCmd <- fn:
	default:
	}
}

// uiState concentra widgets e fontes.
type uiState struct {
	mu           sync.Mutex // protege winEQ e as janelas pl*
	p            *player.Player
	skin         atomic.Pointer[skins.Skin]
	shaper       *text.Shaper
	fontUI       font.Font
	fontBold     font.Font
	fontMono     font.Font
	fontMenu     font.Font
	fontMenuBold font.Font

	// janelas
	winMain    *app.Window
	winEQ      *app.Window
	winMenu    *app.Window
	winConfirm *app.Window
	ovlWin     *app.Window // mini-player overlay (Android)
	ovlOpen    atomic.Bool // overlay ativo — congela spectrum/marquee do player
	mainReady  atomic.Bool // winMain pareado com sua GioView (1º frame ok)
	eqOpen     bool
	menuOpen   bool

	// janelas de playlist: uma lista ativa por vez (activePL), cada uma com
	// sua própria lista de faixas persistida no seu json.
	plMain, plRadio, plVideo *plw
	activePL                 *plw

	confirmOpen  bool
	confirmKind  int    // 1 = shuffle, 2 = plays, 3 = tags, 4 = pasta
	confirmDir   string // pasta alvo do confirmKind 4
	confirmScale int

	// Android: painel secundário ativo dentro da janela única
	panelKind int
	panelPL   *plw

	mainScale, eqScale int

	// widgets main
	btnPrev, btnPlay, btnPause, btnStop, btnNext uibtn
	btnEject, btnMin, btnSize, btnClose          uibtn
	btnOpt                                       uibtn
	btnEQ, btnPL                                 uibtn
	btnTime, btnLCD                              uibtn
	timeRemain                                   bool // tempo: true = regressivo, false = decorrido
	btnShuf, btnRep                              uibtn
	btnGenex, btnGenex2                          uibtn
	tagShadeClose                                event.Tag // zona close c/ esquema do drag (Android)
	volDrag, balDrag, posDrag                    fader

	// overlay (Android): widgets próprios — o loop do overlay corre
	// concorrente ao da janela principal e não pode dividir uibtn/fader.
	// Ações vão por ovlCmd e executam no loop principal (serialização).
	ovlCmd chan func()
	// ovlPCmd leva comandos de transporte (play/pause/prev/next/seek)
	// direto ao player — métodos já são thread-safe (p.mu/atomics) e o
	// canal não depende de frames da janela principal, que não chegam
	// com o app em background.
	ovlPCmd chan func()
	mainCmd chan func() // idem p/ timers do loop principal (ex.: long-press shade)
	ovlBtns [7]uibtn    // prev, play, pause, stop, next, eject, close
	ovlVol  fader
	// modo expandido do overlay (player completo): widgets próprios —
	// o clone visual do layoutMain não pode dividir uibtn/fader da
	// janela principal (dois loops de eventos = race).
	ovlFullBtns     [10]uibtn // opt,min,size,close,genex,genex2,eq,pl,shuf,rep
	ovlBal          fader
	ovlPos          fader
	ovlMarqueeTitle string
	ovlMarqueeW     int
	ovlMarqueeX     int
	ovlSpecPeaks    [spectrum.Bands]float32
	ovlSpecCap      [spectrum.Bands]float32
	ovlLupa         lupa
	ovlTimeRemain   atomic.Bool  // toque alterna decorrido ↔ restante
	ovlFlashAt      atomic.Int64 // unix-nanos do último toggle do overlay (borda vermelha)

	// widgets EQ
	eqSliders                       [10]fader
	preampSlide                     fader
	eqGains                         [10]float64 // dB
	btnEQClose, btnEQMin, btnEQSize uibtn
	btnEQOn, btnEQAuto, btnEQPres   uibtn
	eqOn                            bool
	eqAuto                          bool
	eqPresOpen                      bool
	eqPresetBtns                    [6]uibtn

	shapeMu sync.Mutex // text.Shaper não é thread-safe (3 janelas)

	shadeMain, shadeEQ shadeClk
	shadeBtns          shadeClk // zona dos botões de janela (Android: alterna overlay)

	// menu suspenso do winshade (ícone de onda → janela Menu)
	btnWave      uibtn
	btnMenuMin   uibtn
	btnMenuSize  uibtn
	btnMenuClose uibtn
	menuBtns     [48]uibtn
	menuStore    bool
	storeCur     string
	storeList    []storeEntry
	storeErr     string
	storeLoading bool
	gridBtns     []uibtn
	menuFile     bool
	menuCfg      bool
	menuFolders  bool

	// lupa da barra compacta (desktop): passar o mouse sobre os botões
	// EQ/PL abre a fileira ampliada RD/VD/EQ/PL; shadeHov rastreia a
	// posição do ponteiro na barra para decidir a visibilidade.
	shadeHov      event.Tag
	shadePtr      f32.Point
	shadePtrOk    bool
	shadeLupaOn   bool
	shadeLupaHold bool // ponteiro esteve sobre a fileira/zona neste gesto
	shadeLupaBtns [4]uibtn
	menuLang      bool
	menuSkins     bool
	menuCnt       bool
	menuSpec      bool
	menuAbout     bool
	alwaysOnTop   bool
	menuScale     int
	menuScroll    float32
	menuBarDown   bool
	menuBarGrab   float32
	menuWheelTag  event.Tag
	menuBarTag    event.Tag
	menuResTag    event.Tag
	menuDragTag   event.Tag
	menuDragY     float32
	menuDragDown  bool
	menuVelY      float32   // velocidade do dedo suavizada (px/s, + = scroll p/ baixo)
	menuVelT      time.Time // timestamp da última amostra de velocidade
	menuFlingV    float32   // velocidade de inércia após soltar (px/s)
	menuFlingT    time.Time // último frame do fling
	updPhase      int       // 0=idle, 1=update lists ativo, 2=tudo atualizado
	updT0         time.Time
	confirmBtns   [2]uibtn
	ontopDone     map[string]bool

	shuffle, repeat bool
	marqueeX        int
	marqueeTitle    string
	marqueeW        int // largura real do título (medida via shaper)
	lastTick        time.Time

	// variante do analisador de espectro (~/.local/share/sfrega/spectrum)
	spec      *spectrum.Spec
	specName  string
	specSens  sync.Map // chave "spec|path" -> float32 (0..1; 0.5 = padrão)
	sensFadeT time.Time // fim do último drag do slider de sensibilidade
	balFadeT  time.Time // fim do último drag do slider de velocidade
	specPeaks [spectrum.Bands]float32
	specCap   [spectrum.Bands]float32 // capa branca: persegue o pico com atraso
}

// wheelMul inverte o sentido da roda (natural: rolar p/ cima sobe) e
// amplifica o delta (o X11 entrega ~10px por notch).
const wheelMul = -5

// uibtn é um botão simples via pointer events (sem macro do Clickable).
type uibtn struct {
	tag       event.Tag
	down      bool
	over      bool
	scrollFn  func(dy float32)     // opcional: roda do mouse sobre o botão
	dragFn    func(dx, dy float32) // opcional: chamado a cada Drag (dx,dy = delta)
	dragEnd   func()               // opcional: Release/Cancel após Drag (fling)
	dragDX    float32              // delta acumulado desde o Press
	dragDY    float32
	dragPos   f32.Point       // última posição do Drag
	moved     bool            // houve Drag (suprime o clique)
	released  bool            // Release neste frame (mesmo após drag)
	lastClick time.Time       // último clique (detecção de duplo-clique)
	lastBtns  pointer.Buttons // botões do último Press (secundário = direito)
	pressAt   time.Time       // instante do Press (long-press → direito no Android)
}

// beginScaledFrame configura o sistema de coordenadas lógico da janela e
// aplica a escala visual 1x/2x escolhida pelo botão de tamanho.
func beginScaledFrame(gtx layout.Context, scale int, logical image.Point) layout.Context {
	if scale < 1 {
		scale = 1
	}
	gtx.Constraints.Min = image.Point{}
	gtx.Constraints.Max = logical
	if scale != 1 {
		op.Affine(f32.Affine2D{}.Scale(f32.Pt(0, 0), f32.Pt(float32(scale), float32(scale)))).Add(gtx.Ops)
	}
	return gtx
}

// configPath retorna ~/.local/share/sfrega/configs/<name>.
func configPath(name string) string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "/tmp"
	}
	return filepath.Join(home, ".local", "share", "sfrega", "configs", name)
}

// loadScale lê a escala persistida de uma janela (1 ou 2).
func loadScale(file string) int {
	b, err := os.ReadFile(configPath(file))
	if err != nil {
		return 1
	}
	s, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || s < 1 {
		return 1
	}
	return s
}

// saveScale grava a escala de uma janela para a próxima sessão.
func saveScale(file string, s int) {
	p := configPath(file)
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, []byte(strconv.Itoa(s)+"\n"), 0o644)
}

func loadMainScale() int  { return loadScale("scale.txt") }
func saveMainScale(s int) { saveScale("scale.txt", s) }

// loadShade lê se a janela principal deve abrir em modo shade.
func loadShade() bool {
	b, err := os.ReadFile(configPath("shade.txt"))
	return err == nil && strings.TrimSpace(string(b)) == "1"
}

// saveShade grava o estado shade da janela principal.
func saveShade(on bool) {
	p := configPath("shade.txt")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	v := "0\n"
	if on {
		v = "1\n"
	}
	_ = os.WriteFile(p, []byte(v), 0o644)
}

// loadPLShade lê se a janela Playlist deve abrir em modo shade.
func loadPLShade() bool {
	b, err := os.ReadFile(configPath("plshade.txt"))
	return err == nil && strings.TrimSpace(string(b)) == "1"
}

// savePLShade grava o estado shade da janela Playlist.
func savePLShade(on bool) {
	p := configPath("plshade.txt")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	v := "0\n"
	if on {
		v = "1\n"
	}
	_ = os.WriteFile(p, []byte(v), 0o644)
}

// openURL abre um link no navegador padrão do sistema.
func openURL(u string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	case "darwin":
		cmd = exec.Command("open", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	_ = cmd.Start()
}

// storeURL devolve o link da loja do app. O endereço muda periodicamente,
// então fica em configs/store.txt (editável sem rebuild); o fallback é o
// domínio atual.
func storeURL() string {
	if b, err := os.ReadFile(configPath("store.txt")); err == nil {
		if s := strings.TrimSpace(string(b)); s != "" {
			return s
		}
	}
	return "https://studioiconplace.com/sfrega"
}

// loadEQShade lê se a janela EQ deve abrir em modo shade.
func loadEQShade() bool {
	b, err := os.ReadFile(configPath("eqshade.txt"))
	return err == nil && strings.TrimSpace(string(b)) == "1"
}

// saveEQShade grava o estado shade da janela EQ.
func saveEQShade(on bool) {
	p := configPath("eqshade.txt")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	v := "0\n"
	if on {
		v = "1\n"
	}
	_ = os.WriteFile(p, []byte(v), 0o644)
}

// loadGenreOpen lê se a fileira de gêneros da Playlist abre expandida.
func loadGenreOpen() bool {
	b, err := os.ReadFile(configPath("genreopen.txt"))
	return err == nil && strings.TrimSpace(string(b)) == "1"
}

// saveGenreOpen grava o estado da fileira de gêneros.
func saveGenreOpen(on bool) {
	p := configPath("genreopen.txt")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	v := "0\n"
	if on {
		v = "1\n"
	}
	_ = os.WriteFile(p, []byte(v), 0o644)
}

// loadGenreSel lê o gênero selecionado persistido ("" = todos).
func loadGenreSel() string {
	b, err := os.ReadFile(configPath("genre.txt"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// saveGenreSel grava o gênero selecionado na Playlist.
func saveGenreSel(g string) {
	p := configPath("genre.txt")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, []byte(g), 0o644)
}

// loadGenreOn lê se o filtro de gênero está ativo.
func loadGenreOn() bool {
	b, err := os.ReadFile(configPath("genreon.txt"))
	return err == nil && strings.TrimSpace(string(b)) == "1"
}

// saveGenreOn grava se o filtro de gênero está ativo.
func saveGenreOn(on bool) {
	p := configPath("genreon.txt")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	v := "0\n"
	if on {
		v = "1\n"
	}
	_ = os.WriteFile(p, []byte(v), 0o644)
}

// loadArtistOpen lê se a fileira de artistas da Playlist abre expandida.
func loadArtistOpen() bool {
	b, err := os.ReadFile(configPath("artistopen.txt"))
	return err == nil && strings.TrimSpace(string(b)) == "1"
}

// saveArtistOpen grava o estado da fileira de artistas.
func saveArtistOpen(on bool) {
	p := configPath("artistopen.txt")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	v := "0\n"
	if on {
		v = "1\n"
	}
	_ = os.WriteFile(p, []byte(v), 0o644)
}

// loadFolderOpen lê se a fileira de pastas da Playlist abre expandida.
func loadFolderOpen() bool {
	b, err := os.ReadFile(configPath("folderopen.txt"))
	return err == nil && strings.TrimSpace(string(b)) == "1"
}

// saveFolderOpen grava o estado da fileira de pastas.
func saveFolderOpen(on bool) {
	p := configPath("folderopen.txt")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	v := "0\n"
	if on {
		v = "1\n"
	}
	_ = os.WriteFile(p, []byte(v), 0o644)
}

// loadAlbumOpen lê se o painel de álbuns da Playlist abre expandido.
func loadAlbumOpen() bool {
	b, err := os.ReadFile(configPath("albumopen.txt"))
	return err == nil && strings.TrimSpace(string(b)) == "1"
}

// saveAlbumOpen grava o estado do painel de álbuns.
func saveAlbumOpen(on bool) {
	p := configPath("albumopen.txt")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	v := "0\n"
	if on {
		v = "1\n"
	}
	_ = os.WriteFile(p, []byte(v), 0o644)
}

// loadExpand lê a seleção expandida persistida de um painel ("" = nenhuma).
func loadExpand(file string) string {
	b, err := os.ReadFile(configPath(file))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// saveExpand grava a seleção expandida de um painel.
func saveExpand(file, v string) {
	p := configPath(file)
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, []byte(v+"\n"), 0o644)
}

// loadGenSel lê o botão GENEX selecionado persistido (-1 = nenhum).
func loadGenSel() int {
	b, err := os.ReadFile(configPath("gensex.txt"))
	if err != nil {
		return -1
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		return -1
	}
	return n
}

// saveGenSel grava o botão GENEX selecionado (-1 = nenhum).
func saveGenSel(i int) {
	p := configPath("gensex.txt")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, []byte(strconv.Itoa(i)), 0o644)
}

// loadFlag lê uma flag booleana persistida ("1" = true).
func loadFlag(file string) bool {
	b, err := os.ReadFile(configPath(file))
	return err == nil && strings.TrimSpace(string(b)) == "1"
}

// saveFlag grava uma flag booleana para a próxima sessão.
func saveFlag(file string, on bool) {
	p := configPath(file)
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	v := "0\n"
	if on {
		v = "1\n"
	}
	_ = os.WriteFile(p, []byte(v), 0o644)
}

// loadOntop lê se a janela principal deve abrir sempre no topo.
func loadOntop() bool {
	b, err := os.ReadFile(configPath("ontop.txt"))
	return err == nil && strings.TrimSpace(string(b)) == "1"
}

// saveOntop grava o estado always-on-top da janela principal.
func saveOntop(on bool) {
	p := configPath("ontop.txt")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	v := "0\n"
	if on {
		v = "1\n"
	}
	_ = os.WriteFile(p, []byte(v), 0o644)
}

// loadPLSize lê o tamanho lógico persistido da janela Playlist (0,0 = padrão).
func loadPLSize() (int, int) {
	b, err := os.ReadFile(configPath("plsize.txt"))
	if err != nil {
		return 0, 0
	}
	var w, h int
	if n, _ := fmt.Sscanf(string(b), "%d %d", &w, &h); n != 2 || w <= 0 || h <= 0 {
		return 0, 0
	}
	return w, h
}

// savePLSize grava o tamanho lógico da janela Playlist (principal).
func (pl *plw) savePLSize() {
	if pl.key != "pl" {
		pl.saveJSON()
		return
	}
	w, h := int(pl.plWidth), int(pl.plHeight)
	if w <= 0 || h <= 0 {
		return
	}
	p := configPath("plsize.txt")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, []byte(fmt.Sprintf("%d %d\n", w, h)), 0o644)
}

// savePLWidth grava só a largura da Playlist, preservando a altura salva
// (usado no resize pela barra de shade, onde a altura lógica é a da barra).
func (pl *plw) savePLWidth() {
	if pl.key != "pl" {
		pl.saveJSON()
		return
	}
	w := int(pl.plWidth)
	if w <= 0 {
		return
	}
	_, h := loadPLSize()
	if h <= 0 {
		h = 240
	}
	p := configPath("plsize.txt")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, []byte(fmt.Sprintf("%d %d\n", w, h)), 0o644)
}

// loadOpenWindows lê quais janelas secundárias estavam abertas.
func loadOpenWindows() (eq, pl, menu, rd, vd bool) {
	b, err := os.ReadFile(configPath("windows.txt"))
	if err != nil {
		return
	}
	for _, f := range strings.Fields(string(b)) {
		switch f {
		case "eq":
			eq = true
		case "pl":
			pl = true
		case "menu":
			menu = true
		case "rd":
			rd = true
		case "vd":
			vd = true
		}
	}
	return
}

// saveOpenWindows grava quais janelas secundárias estão abertas.
func saveOpenWindows(eq, pl, menu, rd, vd bool) {
	var names []string
	if eq {
		names = append(names, "eq")
	}
	if pl {
		names = append(names, "pl")
	}
	if rd {
		names = append(names, "rd")
	}
	if vd {
		names = append(names, "vd")
	}
	if menu {
		names = append(names, "menu")
	}
	p := configPath("windows.txt")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, []byte(strings.Join(names, " ")+"\n"), 0o644)
}

// loadSpecSel lê a variante de espectro escolhida ("" = padrão).
func loadSpecSel() string {
	b, err := os.ReadFile(configPath("spectrum.txt"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// saveSpecSel grava a variante de espectro para a próxima sessão.
func saveSpecSel(code string) {
	p := configPath("spectrum.txt")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, []byte(code+"\n"), 0o644)
}

// speedVals: velocidades das 5 posições do dial (esq→dir), da mais
// rápida para a mais lenta. speedLabels são os rótulos exibidos.
var speedVals = [8]float64{2, 1.5, 1, 0.8, 2.0 / 3.0, 1.0 / 1.75, 0.5, 1.0 / 3.0}
var speedLabels = [8]string{"-1.00", "-0.50", "1.00", "1.25", "1.50", "1.75", "2.00", "3.00"}

// loadSpeed lê configs/speed.txt (velocidade global, padrão 1.0).
func loadSpeed() float64 {
	b, err := os.ReadFile(configPath("speed.txt"))
	if err != nil {
		return 1
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(string(b)), 64)
	if err != nil || v <= 0 {
		return 1
	}
	return v
}

// saveSpeed grava a velocidade global para a próxima sessão.
func saveSpeed(f float64) {
	p := configPath("speed.txt")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, []byte(strconv.FormatFloat(f, 'g', -1, 64)+"\n"), 0o644)
}

// applySpec troca a variante do analisador ("" ou "padrao" = visual original).
func (ui *uiState) applySpec(code string) {
	ui.specName = code
	if code == "" || code == "padrao" {
		ui.spec = nil
	} else if s := spectrum.LoadSpec(code); s != nil {
		ui.spec = s
	} else {
		ui.spec = nil
		ui.specName = "padrao"
	}
	ui.specPeaks = [spectrum.Bands]float32{}
	ui.specCap = [spectrum.Bands]float32{}
	ui.mu.Lock()
	if ui.winMain != nil {
		ui.winMain.Invalidate()
	}
	ui.mu.Unlock()
}

// specSensKey monta a chave "spec|path" do ajuste de sensibilidade:
// por tipo de espectro e por faixa (path vazio = ajuste do tipo).
func (ui *uiState) specSensKey() string {
	spec := ui.specName
	if spec == "" {
		spec = "padrao"
	}
	path := ""
	if ui.p != nil {
		if sk := ui.p.StreamKey(); sk != "" {
			path = "radio|" + sk // sensibilidade persistida por rádio
		} else {
			path = ui.p.TrackAt(ui.p.Index())
		}
	}
	return spec + "|" + path
}

// specSensVal devolve o valor do slider para o contexto atual
// (0.5 = padrão quando não há ajuste salvo).
func (ui *uiState) specSensVal() float32 {
	if v, ok := ui.specSens.Load(ui.specSensKey()); ok {
		return v.(float32)
	}
	return 0.5
}

// specSensGain devolve o multiplicador de ganho do espectro:
// 0.5 -> 2.35 (padrão), 0 -> 0.59, 1 -> 9.4 (escala exponencial).
func (ui *uiState) specSensGain() float64 {
	return 2.35 * math.Pow(2, 4*(float64(ui.specSensVal())-0.5))
}

// specSensSet grava o ajuste do contexto atual; voltar ao centro
// (0.5) remove a entrada, voltando ao padrão.
func (ui *uiState) specSensSet(v float32) {
	k := ui.specSensKey()
	if v > 0.49 && v < 0.51 {
		ui.specSens.Delete(k)
		return
	}
	ui.specSens.Store(k, v)
}

// loadSpecSens lê configs/specsens.txt (linhas "spec\tpath\tval").
func (ui *uiState) loadSpecSens() {
	b, err := os.ReadFile(configPath("specsens.txt"))
	if err != nil {
		return
	}
	for _, ln := range strings.Split(string(b), "\n") {
		f := strings.Split(ln, "\t")
		if len(f) != 3 {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(f[2]), 32)
		if err != nil || v <= 0 || v >= 1 {
			continue
		}
		ui.specSens.Store(f[0]+"|"+f[1], float32(v))
	}
}

// saveSpecSens grava todos os ajustes de sensibilidade.
func (ui *uiState) saveSpecSens() {
	var sb strings.Builder
	ui.specSens.Range(func(k, v any) bool {
		key := k.(string)
		i := strings.IndexByte(key, '|')
		if i < 0 {
			return true
		}
		sb.WriteString(key[:i])
		sb.WriteByte('\t')
		sb.WriteString(key[i+1:])
		sb.WriteByte('\t')
		sb.WriteString(strconv.FormatFloat(float64(v.(float32)), 'g', -1, 32))
		sb.WriteByte('\n')
		return true
	})
	p := configPath("specsens.txt")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, []byte(sb.String()), 0o644)
}

// loadSkinSel lê a skin escolhida ("" = nenhuma/padrão automático).
func loadSkinSel() string {
	b, err := os.ReadFile(configPath("skin.txt"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// saveSkinSel grava a skin escolhida para a próxima sessão.
func saveSkinSel(code string) {
	p := configPath("skin.txt")
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, []byte(code+"\n"), 0o644)
}

// applySkin troca a skin ativa: "padrao" usa a pasta 00 embutida; demais
// códigos são nomes de .wsz embutidos. Persiste a escolha.
func (ui *uiState) applySkin(code string) {
	var s *skins.Skin
	var err error
	if code == "" || code == "padrao" {
		s, err = skins.OpenEmbedded(".")
	} else {
		s, err = skins.OpenWsz(code)
	}
	if err != nil {
		return
	}
	ui.skin.Store(s)
	// todos os caches derivados de pixels da skin precisam ser limpos,
	// senão glifos/recortes da skin antiga continuam na tela
	for _, c := range []*sync.Map{
		&fitCache, &glyphCache, &flipGlyphCache,
		&textGlyphCache, &textMaskCache, &glyphTintCache, &skinTextColorCache,
	} {
		c.Range(func(k, _ any) bool {
			c.Delete(k)
			return true
		})
	}
	ui.mu.Lock()
	var plWins []*app.Window
	for _, pl := range []*plw{ui.plMain, ui.plRadio, ui.plVideo} {
		if pl != nil && pl.win != nil {
			plWins = append(plWins, pl.win)
		}
	}
	for _, w := range append([]*app.Window{ui.winMain, ui.winEQ, ui.winMenu, ui.winConfirm}, plWins...) {
		if w != nil {
			w.Invalidate()
		}
	}
	ui.mu.Unlock()
}

// updateAllLists re-varre os diretórios importados por cada janela de
// playlist (Playlist/Radio/Video) em background, anexando só faixas novas.
func (ui *uiState) updateAllLists() {
	for _, pl := range []*plw{ui.plMain, ui.plRadio, ui.plVideo} {
		if pl != nil {
			pl.updateFromDirs()
		}
	}
}

// toggleWindowScale alterna a janela entre 1x e 2x. A chamada vai para uma
// goroutine porque Window.Option precisa retornar à thread de eventos.
func toggleWindowScale(scale *int, w *app.Window, width, height unit.Dp) {
	if *scale < 1 {
		*scale = 1
	}
	if *scale == 1 {
		*scale = 2
	} else {
		*scale = 1
	}
	if w == nil || width <= 0 || height <= 0 {
		return
	}
	win := w
	size := app.Size(width*unit.Dp(*scale), height*unit.Dp(*scale))
	go win.Option(size)
}

// minimizeWindow minimiza a janela pelo WM (funciona em X11/Wayland, onde
// Perform(ActionMinimize) não é implementado). Vai para uma goroutine porque
// Window.Option precisa retornar à thread de eventos.
func minimizeWindow(w *app.Window) {
	if w == nil {
		return
	}
	win := w
	go func() {
		win.Option(app.Windowed.Option())
		win.Option(app.Minimized.Option())
	}()
}

// dragArea registra uma área de título que pode ser arrastada pelo sistema.
func dragArea(gtx layout.Context, r image.Rectangle) {
	if r.Empty() {
		return
	}
	clipStack := clip.Rect(r).Push(gtx.Ops)
	system.ActionInputOp(system.ActionMove).Add(gtx.Ops)
	clipStack.Pop()
}

var (
	dragActive  bool
	dragTagConf event.Tag = new(int)
	dragTagMenu event.Tag = new(int)
)

// dragAreaX11 move a janela via XMoveWindow durante o drag. Complementa
// dragArea: no X11 o Gio não implementa ActionMove (ver x11drag_linux.go).
// sc, quando não-nil, habilita winshade: duplo-clique na área alterna a barra.
// tag deve ser único por janela — no Android todas as janelas dividem a
// mesma surface e um tag compartilhado faria as áreas "roubarem" eventos.
func dragAreaX11(gtx layout.Context, r image.Rectangle, sc *shadeClk, tag event.Tag) {
	if r.Empty() {
		return
	}
	clipStack := clip.Rect(r).Push(gtx.Ops)
	event.Op(gtx.Ops, tag)
	clipStack.Pop()
	// Android: círculo verde no ponto pressionado — mostra visualmente
	// quando o dedo atinge a área de drag (alvo do long-press do shade).
	if androidUI() && sc != nil && sc.pressed {
		cx, cy := sc.pressPos.X, sc.pressPos.Y
		const rad = float32(26)
		box := image.Rect(int(cx-rad), int(cy-rad), int(cx+rad), int(cy+rad))
		paint.FillShape(gtx.Ops, color.NRGBA{R: 0x30, G: 0xD0, B: 0x40, A: 0xAA},
			clip.Ellipse(box).Op(gtx.Ops))
	}
	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target: tag,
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
			if sc != nil {
				sc.pressY = e.Position.Y
				sc.pressPos = e.Position
				sc.shadeFired = false
			}
			// no Android (touch) Buttons vem 0 — tratar como primário
			primary := e.Buttons == pointer.ButtonPrimary || (androidUI() && e.Buttons == 0)
			if primary {
				if sc != nil {
					sc.pressed = true
				}
				if sc != nil && sc.dblClick(e.Position) {
					sc.flip()
					sc.holdCancel()
				} else {
					// Android: segurar a área de drag ~3s sem mover = shade
					if androidUI() && sc != nil {
						sc.holdArm()
					}
					dragActive = true
					wmDragBegin()
				}
			}
		case pointer.Drag:
			// movimento cancela o long-press do shade
			if sc != nil {
				if dx := e.Position.X - sc.pressPos.X; dx > 12 || dx < -12 ||
					e.Position.Y-sc.pressPos.Y > 12 || e.Position.Y-sc.pressPos.Y < -12 {
					sc.holdCancel()
				}
			}
			// Android: arrastar a barra de título p/ cima/baixo alterna o shade
			if androidUI() && sc != nil && !sc.shadeFired {
				if dy := e.Position.Y - sc.pressY; dy > 8 || dy < -8 {
					sc.shadeFired = true
					sc.flip()
				}
			}
			if dragActive {
				wmDragMove()
			}
		case pointer.Release:
			if sc != nil {
				sc.holdCancel()
				sc.pressed = false
			}
			if dragActive {
				dragActive = false
				wmDragEnd()
				wmSaveGeometry()
			}
		case pointer.Cancel:
			if sc != nil {
				sc.holdCancel()
				sc.pressed = false
			}
			/* Cancel: mantém ativo — o C encerra ao soltar o botão. */
		}
	}
}

// zoneAct mapeia uma faixa de X do press para a ação do botão.
// O primeiro com maxX > pressPos.X vence; use 1e9 p/ o último (fechar).
type zoneAct struct {
	maxX float32
	fn   func()
}

// shadeBtnZone é a variante Android do dragAreaX11 para a zona dos botões
// de janela (min/size/close e arredores): círculo verde no press,
// long-press de 3s alterna o shade (e suprime o clique); toque rápido
// executa a ação do botão cuja faixa contém o X do press.
// Deve ser registrada DEPOIS dos spriteBtns para capturar os eventos.
func shadeBtnZone(gtx layout.Context, r image.Rectangle, sc *shadeClk, tag event.Tag, acts ...zoneAct) {
	if r.Empty() {
		return
	}
	clipStack := clip.Rect(r).Push(gtx.Ops)
	event.Op(gtx.Ops, tag)
	clipStack.Pop()
	if sc.pressed {
		cx, cy := sc.pressPos.X, sc.pressPos.Y
		const rad = float32(26)
		box := image.Rect(int(cx-rad), int(cy-rad), int(cx+rad), int(cy+rad))
		paint.FillShape(gtx.Ops, color.NRGBA{R: 0x30, G: 0xD0, B: 0x40, A: 0xAA},
			clip.Ellipse(box).Op(gtx.Ops))
	}
	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target: tag,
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
			sc.pressPos = e.Position
			sc.pressed = true
			sc.zMoved = false
			sc.zPrimary = e.Buttons == pointer.ButtonPrimary || e.Buttons == 0
			if sc.zPrimary {
				sc.holdArm()
			}
		case pointer.Drag:
			if dx := e.Position.X - sc.pressPos.X; dx > 12 || dx < -12 ||
				e.Position.Y-sc.pressPos.Y > 12 || e.Position.Y-sc.pressPos.Y < -12 {
				sc.holdCancel()
				sc.zMoved = true
			}
		case pointer.Release:
			sc.holdCancel()
			sc.pressed = false
			if sc.zPrimary && !sc.zMoved && !sc.holdFired {
				for _, a := range acts {
					if sc.pressPos.X < a.maxX {
						a.fn()
						break
					}
				}
			}
		case pointer.Cancel:
			sc.holdCancel()
			sc.pressed = false
		}
	}
}

// shadeClk detecta duplo-clique e long-press numa área de título (dentro
// de dragAreaX11) e alterna o "winshade" (janela reduzida à barra).
// Um por janela.
type shadeClk struct {
	last       time.Time
	x, y       float32
	on         bool
	px         int // altura da barra de shade em pixels
	onChange   func(on bool)
	pressY     float32   // Y do último Press (drag→shade no Android)
	pressPos   f32.Point // posição do último Press (cancelar long-press)
	shadeFired bool
	pressed    bool         // pointer pressionado na área (highlight verde no Android)
	post       func(func()) // executa no loop de eventos (timer do long-press)
	holdTimer  *time.Timer
	holdGen    atomic.Uint64 // geração do press atual (invalida timers antigos)
	holdFired  bool          // long-press disparou neste press (zona close suprime o clique)
	zMoved     bool          // drag >12px na zona close
	zPrimary   bool          // press primário na zona close
	flipFn     func()        // se setado, o long-press chama isto em vez de flip()
	holdMs     int           // duração do long-press em ms (0 = 3000 padrão)
	noHold     bool          // desativa o long-press (toque simples já age)
}

// flip alterna o shade (chamado no loop de eventos).
func (sc *shadeClk) flip() {
	sc.on = !sc.on
	if sc.onChange != nil {
		sc.onChange(sc.on)
	}
	wmShadeToggle(sc.px)
}

// holdArm arma o timer de long-press (3s parado = alterna shade).
func (sc *shadeClk) holdArm() {
	sc.holdFired = false
	if sc.noHold {
		return
	}
	gen := sc.holdGen.Add(1)
	if sc.holdTimer != nil {
		sc.holdTimer.Stop()
	}
	ms := sc.holdMs
	if ms <= 0 {
		ms = 3000
	}
	sc.holdTimer = time.AfterFunc(time.Duration(ms)*time.Millisecond, func() {
		if sc.holdGen.Load() != gen {
			return
		}
		if sc.post != nil {
			sc.post(func() {
				sc.holdFired = true
				if sc.flipFn != nil {
					sc.flipFn()
				} else {
					sc.flip()
				}
			})
		}
	})
}

// holdCancel desarma o long-press (movimento, release ou novo gesto).
func (sc *shadeClk) holdCancel() {
	sc.holdGen.Add(1)
	if sc.holdTimer != nil {
		sc.holdTimer.Stop()
	}
}

// arm define a altura de shade em pixels (chamado a cada frame).
func (sc *shadeClk) arm(px int) { sc.px = px }

// dblClick registra o press e retorna true se for o segundo clique rápido
// perto do anterior (duplo-clique).
func (sc *shadeClk) dblClick(p f32.Point) bool {
	now := time.Now()
	dbl := now.Sub(sc.last) < 600*time.Millisecond &&
		math.Abs(float64(p.X-sc.x)) < 12 &&
		math.Abs(float64(p.Y-sc.y)) < 12
	sc.last, sc.x, sc.y = now, p.X, p.Y
	return dbl
}

// shadePx converte altura lógica da barra de shade para pixels na escala atual.
func shadePx(scale, logical int) int {
	if scale < 1 {
		scale = 1
	}
	return logical * scale
}

// button registra hit-area, processa press/release e desenha via face.
// Retorna true no frame do clique (release dentro).
func (ui *uiState) button(gtx layout.Context, b *uibtn, r image.Rectangle, face func(gtx layout.Context, down bool)) bool {
	clipStack := clip.Rect(r).Push(gtx.Ops)
	event.Op(gtx.Ops, &b.tag)
	clipStack.Pop()
	clicked := false
	b.released = false
	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target:  &b.tag,
			Kinds:   pointer.Press | pointer.Release | pointer.Drag | pointer.Move | pointer.Cancel | pointer.Enter | pointer.Leave | pointer.Scroll,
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
			b.down = true
			b.lastBtns = e.Buttons
			b.pressAt = time.Now()
			b.moved = false
			b.dragDX, b.dragDY = 0, 0
			b.dragPos = e.Position
		case pointer.Drag:
			dx, dy := e.Position.X-b.dragPos.X, e.Position.Y-b.dragPos.Y
			b.dragPos = e.Position
			b.dragDX += dx
			b.dragDY += dy
			// jitter de toque não pode matar o clique: moved só
			// quando o deslocamento acumulado passa de ~12px
			if !b.moved && (b.dragDX > 12 || b.dragDX < -12 ||
				b.dragDY > 12 || b.dragDY < -12) {
				b.moved = true
			}
			if b.dragFn != nil {
				b.dragFn(dx, dy)
			}
		case pointer.Release:
			b.released = true
			if b.dragEnd != nil && b.moved {
				b.dragEnd()
			}
			// Android não tem botão direito: pressione-e-segure = botão secundário
			if androidUI() && b.down && time.Since(b.pressAt) > 600*time.Millisecond {
				b.lastBtns = pointer.ButtonSecondary
			}
			if b.down && !b.moved {
				clicked = true
			}
			b.down = false
		case pointer.Enter:
			b.over = true
		case pointer.Leave:
			b.over = false
			b.down = false
		case pointer.Cancel:
			b.down = false
		case pointer.Scroll:
			if b.scrollFn != nil {
				b.scrollFn(e.Scroll.Y * wheelMul)
			}
		}
	}
	off := op.Offset(r.Min).Push(gtx.Ops)
	face(gtx, b.down)
	off.Pop()
	return clicked
}

// fader é um slider vertical/horizontal arrastável.
type fader struct {
	tag           event.Tag
	val           float32 // 0..1
	active        bool
	releaseCommit bool // commita só no release (ex.: seek)
	commit        func(float32)
	releaseFn     func(float32) // chamado só no pointer.Release
	magnet        float32       // meia-largura da zona de atração ao centro 0.5
}

func loadFonts() ([]text.FontFace, error) {
	var faces []text.FontFace
	parse := func(data []byte) {
		if fc, err := opentype.ParseCollection(data); err == nil {
			faces = append(faces, fc...)
		}
	}
	// fontes embutidas: necessárias no Android (sem /usr/share/fonts)
	entries, _ := fs.ReadDir(fontFS, "fonts")
	for _, en := range entries {
		data, err := fontFS.ReadFile("fonts/" + en.Name())
		if err == nil {
			parse(data)
		}
	}
	paths := []string{
		"/usr/share/fonts/TTF/DejaVuSans.ttf",
		"/usr/share/fonts/TTF/DejaVuSans-Bold.ttf",
		"/usr/share/fonts/TTF/DejaVuSansMono.ttf",
		"/usr/share/fonts/liberation/LiberationSans-Regular.ttf",
		"/usr/share/fonts/liberation/LiberationSans-Bold.ttf",
		"/usr/share/fonts/liberation/LiberationMono-Regular.ttf",
		// fallbacks p/ caracteres especiais: CJK/largura total e símbolos
		"/usr/share/fonts/noto-cjk/NotoSansCJK-Regular.ttc",
		"/usr/share/fonts/noto/NotoSansSymbols-Regular.ttf",
		"/usr/share/fonts/noto/NotoSans-Regular.ttf",
	}
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		parse(data)
	}
	return faces, nil
}

// Run inicia a aplicação nativa.
func Run(p *player.Player, musicDirs []string) error {
	skin, err := skins.Default()
	if err != nil {
		return err
	}
	faces, _ := loadFonts()
	shaper := text.NewShaper(text.WithCollection(faces))
	ui := &uiState{
		p:            p,
		shaper:       shaper,
		fontUI:       font.Font{Typeface: "DejaVu Sans"},
		fontBold:     font.Font{Typeface: "DejaVu Sans", Weight: font.Bold},
		fontMono:     font.Font{Typeface: "DejaVu Sans Mono"},
		fontMenu:     font.Font{Typeface: "Liberation Sans"},
		fontMenuBold: font.Font{Typeface: "Liberation Sans", Weight: font.Bold},
		shuffle:      loadFlag("shuffle.txt"),
		repeat:       loadFlag("repeat.txt"),
		timeRemain:   true,
	}
	p.SetShuffle(ui.shuffle)
	p.SetRepeat(ui.repeat)
	ui.volDrag.val = 0.5
	ui.volDrag.magnet = 0.05
	ui.loadSpecSens()
	ui.skin.Store(skin)
	if sel := loadSkinSel(); sel != "" {
		ui.applySkin(sel)
	}
	ui.applySpec(loadSpecSel())
	ui.menuScale = 1
	ui.ontopDone = map[string]bool{}
	ui.volDrag.commit = func(v float32) { ui.specSensSet(v) }
	ui.volDrag.releaseFn = func(float32) {
		ui.saveSpecSens()
		ui.sensFadeT = time.Now()
	}
	ui.ovlCmd = make(chan func(), 32)
	ui.ovlPCmd = make(chan func(), 32)
	ui.mainCmd = make(chan func(), 32)
	if androidUI() {
		// drena comandos de transporte do overlay direto no player —
		// não passa pelo loop principal (sem frames em background)
		go func() {
			for fn := range ui.ovlPCmd {
				fn()
			}
		}()
		// ovl.menutap: o Java grava ao tocar no botão wave da barra
		// compacta (a área é dele — drag+círculo). Poller dedicado:
		// nem o overlay nem a janela principal podem estar animando
		// (paused/background) e frames podem não chegar p/ ler o arquivo.
		go func() {
			for {
				time.Sleep(120 * time.Millisecond)
				if _, err := os.Stat(ovlMenuTapPath()); err == nil {
					_ = os.Remove(ovlMenuTapPath())
					ui.ovlPost(ui.toggleMenu)
				}
				// ovl.timetap: toque curto no mostrador de tempo da
				// barra compacta — o Java consome a zona inteira, então
				// o toggle decorrido/restante vem por arquivo-sinal
				if _, err := os.Stat(ovlTimeTapPath()); err == nil {
					_ = os.Remove(ovlTimeTapPath())
					ui.ovlTimeRemain.Store(!ui.ovlTimeRemain.Load())
				}
			}
		}()
	}
	ui.shadeMain.post = ui.postMain
	ui.shadeEQ.post = ui.postMain
	ui.shadeBtns.post = ui.postMain
	ui.shadeBtns.noHold = true // canto superior direito: toque simples alterna
	// Android: overlay ligado por padrão — abre junto com o app, em modo
	// full (clone do player, mesmo tamanho). ovl.off marca desligamento
	// manual e impede a reabertura no próximo boot.
	if androidUI() {
		if _, err := os.Stat(ovlFlagPath()); err != nil {
			if _, err2 := os.Stat(ovlOffPath()); err2 != nil {
				_ = os.WriteFile(ovlFlagPath(), []byte("1"), 0o644)
				_ = os.WriteFile(ovlFullPath(), []byte("1"), 0o644)
			}
		}
	}
	_ = os.Remove(mainReadyPath()) // stale de run anterior não vale
	ui.ovlVol.val = 1.0
	ui.ovlVol.commit = func(v float32) {
		ui.ovlPostP(func() { p.SetVolume(v) })
	}
	ui.ovlBal.val = 0.5
	ui.ovlBal.commit = func(v float32) {
		ui.ovlPostP(func() { p.SetBalance(v*2 - 1) })
	}
	ui.ovlPos.releaseCommit = true
	ui.ovlPos.commit = func(v float32) {
		ui.ovlPostP(func() { _ = p.SeekFraction(float64(v)) })
	}
	ui.eqOn = true
	// Android: escala única 1x — 2x/1x desligado
	ui.mainScale = loadMainScale()
	if androidUI() {
		ui.mainScale = 1
	}
	ui.eqScale = loadScale("eqscale.txt")
	ui.shadeEQ.onChange = func(on bool) { saveEQShade(on) }
	// três janelas de playlist independentes (Playlist, Radio, Video)
	ui.plMain = ui.newPLW("Playlist", "pl")
	ui.plRadio = ui.newPLW("Radio", "rd")
	ui.plVideo = ui.newPLW("Video", "vd")
	ui.activePL = ui.plMain
	// quando o warm de tags termina, marca as janelas p/ reconstruir os
	// índices (gêneros/artistas/álbuns) com as tags já cacheadas
	p.OnWarmed = func() {
		for _, pl := range []*plw{ui.plMain, ui.plRadio, ui.plVideo} {
			pl.dirty = true
		}
	}
	// diretórios do scan inicial entram nos dirs da Playlist p/ Update lists
	for _, d := range musicDirs {
		ui.plMain.addDir(d)
	}
	ui.balDrag.val = 0.3125 // velocidade 1.0 (detente 3 de 8)
	ui.balDrag.commit = func(t float32) {
		idx := int(t * 8)
		if idx < 0 {
			idx = 0
		}
		if idx > 7 {
			idx = 7
		}
		ui.balDrag.val = (float32(idx) + 0.5) / 8
		ui.p.SetSpeed(speedVals[idx])
		saveSpeed(speedVals[idx])
	}
	ui.balDrag.releaseFn = func(float32) { ui.balFadeT = time.Now() }
	ui.balDrag.releaseCommit = true // velocidade só aplica ao soltar o botão
	ui.p.SetSpeed(loadSpeed())
	ui.posDrag.commit = func(v float32) { p.SeekFraction(float64(v)) }
	ui.posDrag.releaseCommit = true

	ui.preampSlide.val = 0.5
	ui.preampSlide.commit = func(v float32) {
		// -12..+12 dB
		db := (v - 0.5) * 24
		p.SetPreamp(float64(db))
	}
	for i := range ui.eqSliders {
		ui.eqSliders[i].val = 0.5
		ui.eqSliders[i].commit = func(v float32) { ui.applyEQ() }
	}
	// restaura estado persistido do EQ (ON/AUTO/presets + ganhos) e aplica
	ui.loadEQState()
	ui.applyEQ()

	ui.winMain = new(app.Window)
	ui.winMain.Option(
		app.Title("sfrega"),
		app.Decorated(false),
		app.Size(unit.Dp(275*ui.mainScale), unit.Dp(107*ui.mainScale)),
	)

	// restaura estado shade persistido — no Android o player é sempre
	// único e aberto (sem modo shade)
	ui.shadeMain.on = loadShade() && !androidUI()
	ui.shadeMain.onChange = func(on bool) { saveShade(on) }
	shadePending := ui.shadeMain.on
	ui.alwaysOnTop = loadOntop()
	ontopPending := ui.alwaysOnTop

	// X11/muffin: aplica _MOTIF_WM_HINTS assim que a janela aparece
	// em _NET_CLIENT_LIST — polling curto evita a piscada de titlebar.
	go func() {
		t := time.NewTicker(30 * time.Millisecond)
		ontopTicks := 0
		ontopPoll := 0
		for range t.C {
			wmNoDecorations()
			wmRestoreGeometry()
			if shadePending && wmShadeSet("sfrega",
				shadePx(ui.mainScale, 18), shadePx(ui.mainScale, 107)) {
				shadePending = false
			}
			if ontopPending && ontopTicks < 40 {
				wmOntop("sfrega", true)
				ontopTicks++
				if ontopTicks >= 40 {
					ontopPending = false
				}
			}
			ui.mu.Lock()
			ontopPoll++
			if ui.alwaysOnTop && ontopPoll%10 == 0 {
				for _, n := range ontopWinNames {
					if !ui.ontopDone[n] && wmOntop(n, true) {
						ui.ontopDone[n] = true
					}
				}
			}
			ui.mu.Unlock()
		}
	}()

	// reabre as janelas secundárias que estavam abertas na sessão anterior
	go func() {
		time.Sleep(700 * time.Millisecond)
		// primeira instalação no Android: abre EQ e Playlist empilhados
		// logo abaixo do player; o windows.txt só existe depois disso
		if androidUI() {
			if _, err := os.Stat(configPath("windows.txt")); os.IsNotExist(err) {
				ui.toggleEQ()
				ui.plMain.toggle()
				return
			}
		}
		eq, pl, menu, rd, vd := loadOpenWindows()
		if eq {
			ui.toggleEQ()
		}
		if pl {
			ui.plMain.toggle()
		}
		if menu {
			ui.toggleMenu()
		}
		if rd {
			ui.plRadio.toggle()
		}
		if vd {
			ui.plVideo.toggle()
		}
	}()

	// A janela principal precisa de ~30fps (espectro, tempo, marquee).
	// As secundárias são majoritariamente estáticas: ~8fps basta para a
	// barra de posição e mudanças de estado, e corta o custo de render
	// (principalmente da Playlist, que é grande).
	go func() {
		fast := time.NewTicker(33 * time.Millisecond)
		slow := time.NewTicker(120 * time.Millisecond)
		defer fast.Stop()
		defer slow.Stop()
		for {
			select {
			case <-fast.C:
				ui.winMain.Invalidate()
				ui.mu.Lock()
				if ui.ovlWin != nil {
					ui.ovlWin.Invalidate()
				}
				// preview IPTV: repaint só quando chega frame novo —
				// evita damage contínuo no Xorg/compositor
				if ui.plVideo != nil && ui.plVideo.win != nil {
					if seq := iptvPreviewSeq(); seq != 0 && seq != ui.plVideo.iptvDrawnSeq {
						ui.plVideo.iptvDrawnSeq = seq
						ui.plVideo.win.Invalidate()
					}
				}
				if ui.updPhase != 0 && ui.winMenu != nil {
					ui.winMenu.Invalidate()
				}
				ui.mu.Unlock()
			case <-slow.C:
				ui.mu.Lock()
				// overlay: flag ovl.flag é a fonte de verdade (Go <-> serviço Java)
				if androidUI() {
					ui.syncOverlay()
					if ui.ovlWin != nil {
						ui.ovlWin.Invalidate()
					}
				}
				if ui.winEQ != nil {
					ui.winEQ.Invalidate()
				}
				for _, pl := range []*plw{ui.plMain, ui.plRadio, ui.plVideo} {
					if pl != nil && pl.win != nil {
						pl.win.Invalidate()
					}
				}
				// mantém o decoder de vídeo do preview IPTV alinhado ao
				// canal tocando; no desktop o mpv assume o A/V (janela
				// dedicada) e o preview interno fica desligado
				if ui.plVideo != nil {
					var u, cn string
					if ch := ui.plVideo.iptvNowPlaying(); ch != nil {
						u, cn = ch.URL, ch.Name
					}
					if mpvUsable() {
						// stream IPTV retomado via PlayStream (boot):
						// converte p/ saída mpv uma única vez
						if u != "" && ui.p.Playing() {
							ui.p.SetStreamInfo(cn, u)
							mpvEnsure(u)
						}
						mpvSync(u)
						iptvPreviewSync("")
					} else if mpvAndroidAvail() {
						// mpv-android instalado: mesmo esquema do desktop
						// (sem stop remoto — o app mpv é quem manda)
						if u != "" && ui.p.Playing() {
							ui.p.SetStreamInfo(cn, u)
							mpvAndroidPlay(u)
						} else {
							mpvAndroidReset()
						}
						iptvPreviewSync("")
					} else if ui.plVideo.win != nil && ui.plVideo.iptvBoxOn() {
						iptvPreviewSync(u)
					} else {
						iptvPreviewSync("")
					}
				} else {
					iptvPreviewSync("")
					mpvSync("")
				}
				if ui.winMenu != nil {
					ui.winMenu.Invalidate()
				}
				if ui.winConfirm != nil {
					ui.winConfirm.Invalidate()
				}
				ui.mu.Unlock()
			}
		}
	}()

	var ops op.Ops
	for {
		switch e := ui.winMain.Event().(type) {
		case app.DestroyEvent:
			wmSaveGeometry()
			return e.Err
		case app.FrameEvent:
			// comandos vindos do overlay (Android): executa no loop principal
			for {
				select {
				case fn := <-ui.ovlCmd:
					fn()
				default:
					goto drained
				}
			}
		drained:
			for {
				select {
				case fn := <-ui.mainCmd:
					fn()
				default:
					goto drainedMain
				}
			}
		drainedMain:
			if !ui.mainReady.Swap(true) {
				// winMain já está pareado com a GioView da Activity: a
				// partir daqui o overlay pode parear com segurança
				// (o rendezvous Gio é FIFO, sem identidade).
				writeMainReady()
			}
			writeOvlSize(e.Size.X, e.Size.Y)
			gtx := app.NewContext(&ops, e)
			if androidUI() {
				ui.layoutAndroid(gtx, e)
			} else {
				gtx = beginScaledFrame(gtx, ui.mainScale, image.Pt(275, 107))
				ui.layoutMain(gtx)
			}
			e.Frame(gtx.Ops)
		}
	}
}

// ---------- helpers de desenho ----------

func fillRect(ops *op.Ops, r image.Rectangle, c color.NRGBA) {
	paint.FillShape(ops, c, clip.Rect(r).Op())
}

// rectBorder desenha uma borda de 1px ao redor de r.
func rectBorder(gtx layout.Context, r image.Rectangle, c color.NRGBA) {
	for _, b := range []image.Rectangle{
		image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Min.Y+1),
		image.Rect(r.Min.X, r.Max.Y-1, r.Max.X, r.Max.Y),
		image.Rect(r.Min.X, r.Min.Y, r.Min.X+1, r.Max.Y),
		image.Rect(r.Max.X-1, r.Min.Y, r.Max.X, r.Max.Y),
	} {
		fillRect(gtx.Ops, b, c)
	}
}

// rrectBorder desenha uma borda arredondada de espessura w ao redor de r.
func rrectBorder(gtx layout.Context, r image.Rectangle, rad, w int, c color.NRGBA) {
	spec := clip.UniformRRect(r, rad).Path(gtx.Ops)
	paint.FillShape(gtx.Ops, c, clip.Stroke{Path: spec, Width: float32(w)}.Op())
}

// vgradient preenche um retângulo com gradiente vertical.
func vgradient(gtx layout.Context, r image.Rectangle, top, bot color.NRGBA) {
	paint.LinearGradientOp{
		Stop1:  f32.Pt(float32(r.Min.X), float32(r.Min.Y)),
		Color1: top,
		Stop2:  f32.Pt(float32(r.Min.X), float32(r.Max.Y)),
		Color2: bot,
	}.Add(gtx.Ops)
	paint.PaintOp{}.Add(gtx.Ops)
}

// bevel desenha borda 3D estilo Winamp (claro sup/esq, escuro inf/dir).
func bevel(gtx layout.Context, r image.Rectangle, light, dark color.NRGBA) {
	fillRect(gtx.Ops, image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Min.Y+1), light)
	fillRect(gtx.Ops, image.Rect(r.Min.X, r.Min.Y, r.Min.X+1, r.Max.Y), light)
	fillRect(gtx.Ops, image.Rect(r.Min.X, r.Max.Y-1, r.Max.X, r.Max.Y), dark)
	fillRect(gtx.Ops, image.Rect(r.Max.X-1, r.Min.Y, r.Max.X, r.Max.Y), dark)
}

// box desenha retângulo com gradiente + bevel.
func box(gtx layout.Context, r image.Rectangle, top, bot, light, dark color.NRGBA) {
	vgradient(gtx, r, top, bot)
	bevel(gtx, r, light, dark)
}

// lbl desenha texto simples.
func (ui *uiState) lbl(gtx layout.Context, fnt font.Font, size unit.Sp, txt string, c color.NRGBA) layout.Dimensions {
	ui.shapeMu.Lock()
	defer ui.shapeMu.Unlock()
	m := op.Record(gtx.Ops)
	paint.ColorOp{Color: c}.Add(gtx.Ops)
	mat := m.Stop()
	return widget.Label{Alignment: text.Start}.Layout(gtx, ui.shaper, fnt, size, txt, mat)
}

// textDim mede as dimensões de txt na fonte/tamanho dados, sem desenhar
// nada (ops gravados num macro descartado).
func (ui *uiState) textDim(gtx layout.Context, fnt font.Font, size unit.Sp, txt string) image.Point {
	m := op.Record(gtx.Ops)
	paint.ColorOp{Color: color.NRGBA{A: 0xFF}}.Add(gtx.Ops)
	mat := m.Stop()
	rec := op.Record(gtx.Ops)
	ui.shapeMu.Lock()
	d := widget.Label{MaxLines: 1}.Layout(gtx, ui.shaper, fnt, size, txt, mat)
	ui.shapeMu.Unlock()
	_ = rec.Stop()
	return d.Size
}

// textAt desenha uma linha de texto em pos (thread-safe).
func (ui *uiState) textAt(gtx layout.Context, fnt font.Font, size unit.Sp, txt string, c color.NRGBA, pos image.Point) {
	// remove variation selectors de emoji (U+FE0F etc.): forçam fallback para
	// fonte emoji/cor, que o shaper resolve como glifo nulo invisível
	txt = strings.Map(func(r rune) rune {
		if r >= 0xFE00 && r <= 0xFE0F {
			return -1
		}
		return r
	}, txt)
	ui.shapeMu.Lock()
	defer ui.shapeMu.Unlock()
	m := op.Record(gtx.Ops)
	paint.ColorOp{Color: c}.Add(gtx.Ops)
	mat := m.Stop()
	off := op.Offset(pos).Push(gtx.Ops)
	widget.Label{MaxLines: 1}.Layout(gtx, ui.shaper, fnt, size, txt, mat)
	off.Pop()
}

// btnText desenha s centralizado em dst com fonte vetorial —
// substitui genText, que só cobre o charset bitmap da skin.
func (ui *uiState) btnText(gtx layout.Context, s string, dst image.Rectangle, c color.NRGBA) {
	ui.btnTextF(gtx, ui.fontMenu, s, dst, c)
}

// btnTextB é btnText em negrito.
func (ui *uiState) btnTextB(gtx layout.Context, s string, dst image.Rectangle, c color.NRGBA) {
	ui.btnTextF(gtx, ui.fontMenuBold, s, dst, c)
}

func (ui *uiState) btnTextF(gtx layout.Context, fnt font.Font, s string, dst image.Rectangle, c color.NRGBA) {
	x := dst.Min.X + 4
	y := dst.Min.Y + (dst.Dy()-10)/2
	// glifos CJK são mais altos que latinos; compensa o centro óptico
	for _, r := range s {
		if r > 0x2E80 {
			y -= 2
			break
		}
	}
	inner := image.Rect(dst.Min.X+1, dst.Min.Y, dst.Max.X-1, dst.Max.Y)
	cs := clip.Rect(inner).Push(gtx.Ops)
	ui.textAt(gtx, fnt, unit.Sp(8), s, c, image.Pt(x, y))
	cs.Pop()
}

// winampButton desenha um botão quadrado estilo Winamp com glifo.
func (ui *uiState) winampButton(gtx layout.Context, c *widget.Clickable, glyph string, w, h int) layout.Dimensions {
	sz := image.Pt(w, h)
	return c.Layout(gtx, func(gtx layout.Context) layout.Dimensions {
		gtx.Constraints.Min = sz
		gtx.Constraints.Max = sz
		r := image.Rectangle{Max: sz}
		pressed := c.Pressed()
		top, bot := colBtnTop, colBtnBot
		if pressed {
			top, bot = colBtnBot, colBtnTop
		}
		box(gtx, r, top, bot, colBevelLight, colBevelDark)
		// glifo centrado
		m := op.Record(gtx.Ops)
		paint.ColorOp{Color: color.NRGBA{R: 0x20, G: 0x20, B: 0x20, A: 0xFF}}.Add(gtx.Ops)
		mat := m.Stop()
		offX := (w - 8) / 2
		offY := (h - 12) / 2
		offset := op.Offset(image.Pt(offX, offY)).Push(gtx.Ops)
		ui.shapeMu.Lock()
		widget.Label{}.Layout(gtx, ui.shaper, ui.fontUI, unit.Sp(10), glyph, mat)
		ui.shapeMu.Unlock()
		offset.Pop()
		return layout.Dimensions{Size: sz}
	})
}

// faderLayout desenha e processa um fader (slider).
// dir: true = vertical, false = horizontal. rect é a área total do controle.
func (ui *uiState) faderLayout(gtx layout.Context, f *fader, rect image.Rectangle, vertical bool, label string) {
	// registra input
	event.Op(gtx.Ops, &f.tag)
	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target: &f.tag,
			Kinds:  pointer.Press | pointer.Drag | pointer.Move | pointer.Release,
		})
		if !ok {
			break
		}
		if e, ok := ev.(pointer.Event); ok {
			var t float32
			if vertical {
				t = 1 - (float32(e.Position.Y)-float32(rect.Min.Y))/float32(rect.Dy())
			} else {
				t = (float32(e.Position.X) - float32(rect.Min.X)) / float32(rect.Dx())
			}
			if t < 0 {
				t = 0
			}
			if t > 1 {
				t = 1
			}
			f.val = t
			if f.commit != nil {
				f.commit(t)
			}
		}
	}
	// trilho
	track := rect
	if vertical {
		track = image.Rect(rect.Min.X+rect.Dx()/2-1, rect.Min.Y, rect.Min.X+rect.Dx()/2+1, rect.Max.Y)
	} else {
		track = image.Rect(rect.Min.X, rect.Min.Y+rect.Dy()/2-1, rect.Max.X, rect.Min.Y+rect.Dy()/2+1)
	}
	fillRect(gtx.Ops, track, colBevelDark)
	// preenchimento
	fill := track
	if vertical {
		y := track.Max.Y - int(float32(track.Dy())*f.val)
		fill = image.Rect(track.Min.X, y, track.Max.X, track.Max.Y)
	} else {
		w := int(float32(track.Dx()) * f.val)
		fill = image.Rect(track.Min.X, track.Min.Y, track.Min.X+w, track.Max.Y)
	}
	fillRect(gtx.Ops, fill, colSpecBarDim)
	// thumb
	thumb := image.Rect(0, 0, 7, 7)
	if vertical {
		cy := track.Max.Y - int(float32(track.Dy())*f.val)
		thumb = image.Rect(rect.Min.X-3, cy-3, rect.Min.X+4, cy+4)
	} else {
		cx := track.Min.X + int(float32(track.Dx())*f.val)
		thumb = image.Rect(cx-3, rect.Min.Y-3, cx+4, rect.Min.Y+4)
	}
	box(gtx, thumb, colBtnTop, colBtnBot, colBevelLight, colBevelDark)
	_ = label
}

// ---------- desenho via sprites da skin ----------

// spr desenha o recorte src do bitmap name em dst (escala se necessário).
func (ui *uiState) spr(gtx layout.Context, name string, src, dst image.Rectangle) {
	img := ui.skin.Load().Spr(name, src)
	if img == nil {
		return
	}
	blit(gtx, img, dst)
}

// glyphCache guarda glifos já recoloridos (a varredura de pixels por frame
// era um custo desnecessário a 30fps).
var glyphCache sync.Map // glyphKey -> *image.RGBA

type glyphKey struct {
	name string
	src  image.Rectangle
	c    color.NRGBA
}

// sprGlyph desenha um glifo do bitmap name recolorido: pixels claros
// viram a cor c, o restante fica transparente.
func (ui *uiState) sprGlyph(gtx layout.Context, name string, src, dst image.Rectangle, c color.NRGBA) {
	img := ui.skin.Load().Spr(name, src)
	if img == nil {
		return
	}
	key := glyphKey{name, src, c}
	var out *image.RGBA
	if v, ok := glyphCache.Load(key); ok {
		out = v.(*image.RGBA)
	} else {
		b := img.Bounds()
		out = image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
		for y := 0; y < b.Dy(); y++ {
			for x := 0; x < b.Dx(); x++ {
				p := img.RGBAAt(b.Min.X+x, b.Min.Y+y)
				if p.R > 180 && p.G > 180 && p.B > 180 {
					out.Set(x, y, c)
				}
			}
		}
		glyphCache.Store(key, out)
	}
	blit(gtx, out, dst)
}

var flipGlyphCache sync.Map // flipGlyphKey -> *image.RGBA

type flipGlyphKey struct {
	name string
	src  image.Rectangle
	c    color.NRGBA
}

// sprFlipGlyph desenha o glifo claro do recorte src do bitmap name
// espelhado na horizontal e recolorido em c (fundo transparente).
func (ui *uiState) sprFlipGlyph(gtx layout.Context, name string, src, dst image.Rectangle, c color.NRGBA) {
	img := ui.skin.Load().Spr(name, src)
	if img == nil {
		return
	}
	key := flipGlyphKey{name, src, c}
	var out *image.RGBA
	if v, ok := flipGlyphCache.Load(key); ok {
		out = v.(*image.RGBA)
	} else {
		b := img.Bounds()
		out = image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
		for y := 0; y < b.Dy(); y++ {
			for x := 0; x < b.Dx(); x++ {
				p := img.RGBAAt(b.Min.X+x, b.Min.Y+y)
				if p.R > 180 && p.G > 180 && p.B > 180 {
					out.Set(b.Dx()-1-x, y, c)
				}
			}
		}
		flipGlyphCache.Store(key, out)
	}
	blit(gtx, out, dst)
}

// genGlyphSrc devolve o retângulo do glifo A-Z na faixa inferior do GEN.png.
func genGlyphSrc(r rune) image.Rectangle {
	if r >= 'a' && r <= 'z' {
		r -= 'a' - 'A'
	}
	i := int(r - 'A')
	if i < 0 || i > 25 {
		return image.Rectangle{}
	}
	x0 := [...]int{1, 9, 17, 24, 32, 39, 46, 54, 61, 66, 73, 80, 87, 95, 102, 110, 117, 125, 132, 139, 146, 153, 160, 169, 176, 183}[i]
	x1 := [...]int{7, 14, 22, 30, 37, 43, 51, 59, 63, 69, 78, 84, 94, 100, 107, 115, 123, 130, 137, 144, 150, 158, 167, 174, 181, 188}[i]
	return image.Rect(x0, 89, x1, 95)
}

// genText desenha s com os glifos A-Z do GEN.png recoloridos em c,
// em tamanho fixo; se exceder dst, as letras excedentes são cortadas.
func (ui *uiState) genText(gtx layout.Context, s string, dst image.Rectangle, c color.NRGBA) {
	const gh = 6
	var glyphs []*image.RGBA
	w := 0
	for _, r := range s {
		src := genGlyphSrc(r)
		if src.Empty() {
			continue
		}
		g := ui.skin.Load().Spr("GEN", src)
		if g == nil {
			continue
		}
		b := g.Bounds()
		out := image.NewRGBA(image.Rect(0, 0, b.Dx(), gh))
		for y := 0; y < b.Dy() && y < gh; y++ {
			for x := 0; x < b.Dx(); x++ {
				p := g.RGBAAt(b.Min.X+x, b.Min.Y+y)
				if p.R > 180 && p.G > 180 && p.B > 180 {
					out.Set(x, y, c)
				}
			}
		}
		glyphs = append(glyphs, out)
		w += b.Dx() + 1
	}
	if len(glyphs) == 0 {
		return
	}
	w--
	inner := image.Rect(dst.Min.X+1, dst.Min.Y+1, dst.Max.X-1, dst.Max.Y-1)
	cs := clip.Rect(inner).Push(gtx.Ops)
	defer cs.Pop()
	x := dst.Min.X + (dst.Dx()-w)/2
	if x < inner.Min.X {
		x = inner.Min.X
	}
	y := dst.Min.Y + (dst.Dy()-gh)/2
	for _, g := range glyphs {
		gw := g.Bounds().Dx()
		blit(gtx, g, image.Rect(x, y, x+gw, y+gh))
		x += gw + 1
	}
}

// blit desenha src preenchendo dst.
func blit(gtx layout.Context, src image.Image, dst image.Rectangle) {
	if src == nil || dst.Empty() {
		return
	}
	cs := clip.Rect(dst).Push(gtx.Ops)
	off := op.Offset(dst.Min).Push(gtx.Ops)
	if sb := src.Bounds(); sb.Dx() != dst.Dx() || sb.Dy() != dst.Dy() {
		op.Affine(f32.Affine2D{}.Scale(f32.Pt(0, 0),
			f32.Pt(float32(dst.Dx())/float32(sb.Dx()), float32(dst.Dy())/float32(sb.Dy())))).Add(gtx.Ops)
	}
	paint.NewImageOp(src).Add(gtx.Ops)
	paint.PaintOp{}.Add(gtx.Ops)
	off.Pop()
	cs.Pop()
}

type fitKey struct {
	name   string
	src    image.Rectangle
	dx, dy int
}

var fitCache sync.Map // fitKey -> *image.RGBA escalada

// sprFit desenha o recorte src do bitmap name em dst, escalando a imagem
// em Go quando necessário (o affine do Gio não escala de forma confiável
// em todos os contextos de desenho).
func (ui *uiState) sprFit(gtx layout.Context, name string, src, dst image.Rectangle) {
	img := ui.skin.Load().Spr(name, src)
	if img == nil || dst.Empty() {
		return
	}
	dx, dy := dst.Dx(), dst.Dy()
	if img.Bounds().Dx() == dx && img.Bounds().Dy() == dy {
		blit(gtx, img, dst)
		return
	}
	key := fitKey{name, src, dx, dy}
	if v, ok := fitCache.Load(key); ok {
		blit(gtx, v.(*image.RGBA), dst)
		return
	}
	out := image.NewRGBA(image.Rect(0, 0, dx, dy))
	xdraw.CatmullRom.Scale(out, out.Bounds(), img, img.Bounds(), xdraw.Over, nil)
	fitCache.Store(key, out)
	blit(gtx, out, dst)
}

// sprFitAspect desenha src de name em dst com escala uniforme — a
// proporção do sprite é preservada e o resultado fica centralizado.
// Usado p/ ampliar sprites pequenos sem distorcer (lupa da shade bar).
func (ui *uiState) sprFitAspect(gtx layout.Context, name string, src, dst image.Rectangle) {
	img := ui.skin.Load().Spr(name, src)
	if img == nil || dst.Empty() {
		return
	}
	b := img.Bounds()
	s := float32(dst.Dx()) / float32(b.Dx())
	if sy := float32(dst.Dy()) / float32(b.Dy()); sy < s {
		s = sy
	}
	w := int(float32(b.Dx())*s + 0.5)
	h := int(float32(b.Dy())*s + 0.5)
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	var out *image.RGBA
	if w == b.Dx() && h == b.Dy() {
		out = img
	} else {
		key := fitKey{name, src, w, h}
		if v, ok := fitCache.Load(key); ok {
			out = v.(*image.RGBA)
		} else {
			out = image.NewRGBA(image.Rect(0, 0, w, h))
			xdraw.CatmullRom.Scale(out, out.Bounds(), img, img.Bounds(), xdraw.Over, nil)
			fitCache.Store(key, out)
		}
	}
	ox := dst.Min.X + (dst.Dx()-w)/2
	oy := dst.Min.Y + (dst.Dy()-h)/2
	blit(gtx, out, image.Rect(ox, oy, ox+w, oy+h))
}

// scrub registra drag horizontal em r e atualiza f.val (0..1) + commit.
func (ui *uiState) scrub(gtx layout.Context, f *fader, r image.Rectangle) {
	cs := clip.Rect(r).Push(gtx.Ops)
	event.Op(gtx.Ops, &f.tag)
	cs.Pop()
	for {
		ev, ok := gtx.Event(pointer.Filter{
			Target: &f.tag,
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
			f.active = true
			fallthrough
		case pointer.Drag:
			t := (float32(e.Position.X) - float32(r.Min.X)) / float32(r.Dx())
			if t < 0 {
				t = 0
			}
			if t > 1 {
				t = 1
			}
			if f.magnet > 0 {
				if d := t - 0.5; d > -f.magnet && d < f.magnet {
					t = 0.5
				}
			}
			f.val = t
			if f.commit != nil && !f.releaseCommit {
				f.commit(t)
			}
		case pointer.Release:
			f.active = false
			if f.releaseCommit && f.commit != nil {
				f.commit(f.val)
			}
			if f.releaseFn != nil {
				f.releaseFn(f.val)
			}
		}
	}
}

// spriteBtn é um uibtn que desenha estados normal/pressed de um sprite.
// states: [normal, pressed] retângulos de origem no bitmap name.
func (ui *uiState) spriteBtn(gtx layout.Context, b *uibtn, name string, dst image.Rectangle, normal, pressed image.Rectangle) bool {
	return ui.button(gtx, b, dst, func(gtx layout.Context, down bool) {
		src := normal
		if down {
			src = pressed
		}
		ui.sprFit(gtx, name, src, image.Rectangle{Max: dst.Size()})
	})
}

// spectrumDraw desenha o analisador de espectro. Sem variante usa o visual
// original (barras pretas + paleta VISCOLOR por altura); com variante
// (~/.local/share/sfrega/spectrum/<nome>/) aplica config.json + PNGs.
func (ui *uiState) spectrumDraw(gtx layout.Context, r image.Rectangle) {
	ui.spectrumDrawP(gtx, r, &ui.specPeaks, &ui.specCap)
}

// spectrumDrawP é spectrumDraw com arrays de pico/capa próprios — o
// overlay (outro event loop) não pode mutar os da janela principal.
func (ui *uiState) spectrumDrawP(gtx layout.Context, r image.Rectangle, peaks, cap *[spectrum.Bands]float32) {
	spec := ui.spec
	if spec != nil && spec.BgImg != nil {
		blit(gtx, spec.BgImg, r)
	}
	// sem fundo: a área fica transparente (mostra o que estiver atrás)
	if spec != nil && spec.Style == "scope" {
		ui.scopeDraw(gtx, r, spec)
		return
	}
	bands := ui.p.Spectrum()

	// agrega as 48 bandas do analisador em n barras (max por grupo)
	n := len(bands)
	if spec != nil && spec.Bands > 0 && spec.Bands < n {
		n = spec.Bands
	}
	var vals [spectrum.Bands]float32
	if n == len(bands) {
		copy(vals[:], bands[:])
	} else {
		for i := 0; i < n; i++ {
			lo, hi := i*len(bands)/n, (i+1)*len(bands)/n
			for k := lo; k < hi; k++ {
				if bands[k] > vals[i] {
					vals[i] = bands[k]
				}
			}
		}
	}

	gain := 1.0
	fall := float32(0.9)
	dir, style := "up", "bars"
	if spec != nil {
		gain = spec.Gain
		fall = float32(spec.Fall)
		dir, style = spec.Direction, spec.Style
	}
	gain *= ui.specSensGain()

	h := float32(r.Dy())
	mid := float32(r.Min.Y) + h/2
	peakOn := spec != nil && spec.Peak

	type pt struct{ x, y float32 }
	linePts := make([]pt, 0, n)
	effFall := 1 - (1-fall)*0.5 // decaimento do pico: metade da taxa

	for i := 0; i < n; i++ {
		v := vals[i] * float32(gain)
		// paleta fire: barras 1-6 -30%, 7-8 -20%
		if spec != nil && spec.Palette == "fire" {
			switch {
			case i <= 5:
				v *= 0.7
			case i == 6 || i == 7:
				v *= 0.8
			}
		}
		if v < 0 {
			v = 0
		}
		if v > 1 {
			v = 1
		}
		// pico com decaimento; a capa branca persegue com atraso
		if peakOn {
			if v > (*peaks)[i] {
				(*peaks)[i] = v
			} else {
				(*peaks)[i] *= effFall
			}
			// capa: sobe rápido, desce devagar (atraso visual)
			d := (*peaks)[i] - (*cap)[i]
			if d > 0 {
				(*cap)[i] += d * 0.3
			} else {
				(*cap)[i] += d * 0.04
			}
		} else {
			(*peaks)[i] = 0
			(*cap)[i] = 0
		}
		bh := v * h * 1.2
		if bh > h {
			bh = h
		}
		col := ui.specColor(spec, i, n, v)
		// distribui as barras pela largura toda (posições fracionárias)
		x0 := r.Min.X + i*r.Dx()/n
		x1 := r.Min.X + (i+1)*r.Dx()/n
		if x1 <= x0 {
			x1 = x0 + 1
		}
		// barra extrafina: largura fixa centrada no slot ("width" no config)
		if spec != nil && spec.BarW > 0 {
			cx := (x0 + x1) / 2
			x0 = cx - spec.BarW/2
			x1 = x0 + spec.BarW
		}
		// linha de intervalo transparente entre colunas de LEDs
		if spec != nil && spec.Segments > 0 && i < n-1 && x1 > x0+1 {
			x1--
		}
		if style == "line" {
			linePts = append(linePts, pt{float32(x0+x1) / 2, specLevelY(dir, mid, h, v)})
			continue
		}
		var bar image.Rectangle
		switch dir {
		case "down":
			bar = image.Rect(x0, r.Min.Y, x1, r.Min.Y+int(bh))
		case "center":
			y0 := int(mid - bh/2)
			bar = image.Rect(x0, y0, x1, y0+int(bh))
		default:
			bar = image.Rect(x0, r.Max.Y-int(bh), x1, r.Max.Y)
		}
		if spec != nil && spec.Segments > 0 {
			ui.specSegments(gtx, x0, x1, spec, r, dir, mid, h, v, col)
		} else if bar.Dy() > 0 {
			if spec != nil && spec.Palette == "fire" {
				ui.fillFireBar(gtx, bar, r, dir, mid, h)
			} else {
				fillRect(gtx.Ops, bar, col)
			}
		}
		// capa de pico branca, exatamente 1px, na posição atrasada
		if peakOn && (*cap)[i] > v+0.01 {
			py := int(specLevelY(dir, mid, h, (*cap)[i]))
			if py < r.Min.Y {
				py = r.Min.Y
			}
			if py > r.Max.Y-1 {
				py = r.Max.Y - 1
			}
			fillRect(gtx.Ops, image.Rect(x0, py, x1, py+1),
				color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF})
		}
	}

	// divisórias entre colunas de LEDs removidas: transparentes p/ não
	// cobrir o tema da skin

	if style == "line" && len(linePts) > 1 {
		path := clip.Path{}
		path.Begin(gtx.Ops)
		path.MoveTo(f32.Pt(linePts[0].x, linePts[0].y))
		for _, p := range linePts[1:] {
			path.LineTo(f32.Pt(p.x, p.y))
		}
		lc := ui.specColor(spec, n/2, n, 0.5)
		if spec != nil && spec.HasFG {
			lc = spec.FG
		} else if spec != nil && len(spec.Grad) > 0 {
			lc = spec.Grad[0]
		}
		paint.FillShape(gtx.Ops, lc, clip.Stroke{Path: path.End(), Width: 1}.Op())
	}
}

// scopeDraw desenha a forma de onda do áudio reproduzido (estilo osciloscópio).
// Renderiza min/max por coluna de pixels — cada faixa vertical mostra o
// envelope da onda, como num osciloscópio real (sem empilhar amostras).
func (ui *uiState) scopeDraw(gtx layout.Context, r image.Rectangle, spec *spectrum.Spec) {
	wave := ui.p.Wave()
	if len(wave) < 2 {
		return
	}
	mid := float32(r.Min.Y) + float32(r.Dy())/2
	amp := float32(r.Dy()) * 0.45 * float32(ui.specSensGain())
	lc := color.NRGBA{R: 0x30, G: 0xFF, B: 0x50, A: 0xFF}
	if spec.HasFG {
		lc = spec.FG
	} else if len(spec.Grad) > 0 {
		lc = spec.Grad[0]
	}
	n := len(wave)
	for cx := 0; cx < r.Dx(); cx++ {
		lo := cx * n / r.Dx()
		hi := (cx + 1) * n / r.Dx()
		if hi <= lo {
			hi = lo + 1
		}
		mn, mx := float32(1), float32(-1)
		for i := lo; i < hi && i < n; i++ {
			s := wave[i]
			if s > 1 {
				s = 1
			}
			if s < -1 {
				s = -1
			}
			if s < mn {
				mn = s
			}
			if s > mx {
				mx = s
			}
		}
		y0 := int(mid - mx*amp)
		y1 := int(mid - mn*amp)
		if y0 < r.Min.Y {
			y0 = r.Min.Y
		}
		if y1 > r.Max.Y {
			y1 = r.Max.Y
		}
		if y1 <= y0 {
			y1 = y0 + 1
			if y1 > r.Max.Y {
				y1 = r.Max.Y
				y0 = y1 - 1
			}
		}
		fillRect(gtx.Ops, image.Rect(r.Min.X+cx, y0, r.Min.X+cx+1, y1), lc)
	}
}

// specSegments desenha LEDs em posições fixas no painel: cada um acende
// quando o nível o atinge (estilo VU). Apagados ficam transparentes.
// Com palette "vu"/"fire", a cor vem da posição fixa do LED no painel.
func (ui *uiState) specSegments(gtx layout.Context, x0, x1 int,
	spec *spectrum.Spec, r image.Rectangle, dir string, mid, h, v float32, col color.NRGBA) {
	n := spec.Segments
	// LEDs de altura igual: ledH px + vão de 1px; reduz n se não couber
	for n > 1 && (r.Dy()-(n-1))/n < 1 {
		n--
	}
	if n <= 0 {
		return
	}
	ledH := (r.Dy() - (n - 1)) / n
	if ledH < 1 {
		ledH = 1
	}
	totH := n*ledH + (n - 1)
	pad := (r.Dy() - totH) / 2 // sobra distribuída nas pontas
	disp := v * 1.2            // mesmo fator do bh das barras
	if disp > 1 {
		disp = 1
	}
	// gate: abaixo de ~60% da 1ª faixa zera — o LED da base não acende
	// com o piso de ruído do analisador (só com sinal de verdade)
	if disp < 0.6/float32(n) {
		disp = 0
	}
	for k := 0; k < n; k++ {
		lo := float32(k) / float32(n)
		hi := float32(k+1) / float32(n)
		// k=0 na base; "down" inverte (cresce do topo)
		var yTop, yBot int
		if dir == "down" {
			yTop = r.Min.Y + pad + k*(ledH+1)
			yBot = yTop + ledH
		} else {
			yBot = r.Max.Y - pad - k*(ledH+1)
			yTop = yBot - ledH
		}
		// LED apagado: sombra cinza clara se a variante pedir, senão transparente
		if disp <= lo {
			if spec.HasOffLED {
				fillRect(gtx.Ops, image.Rect(x0, yTop, x1, yBot), spec.OffLED)
			}
			continue
		}
		c := col
		t := (lo + hi) / 2
		if spec.Palette == "vu" {
			c = vuColor(t)
		} else if spec.Palette == "fire" {
			c = fireColor(t)
		}
		fillRect(gtx.Ops, image.Rect(x0, yTop, x1, yBot), c)
	}
}

// vuColor mapeia nível 0..1 para verde -> amarelo -> vermelho (LEDs de VU).
func vuColor(t float32) color.NRGBA {
	if t < 0 {
		t = 0
	}
	if t > 1 {
		t = 1
	}
	green := color.NRGBA{R: 0x18, G: 0xC8, B: 0x18, A: 0xFF}
	yellow := color.NRGBA{R: 0xE8, G: 0xC8, B: 0x10, A: 0xFF}
	red := color.NRGBA{R: 0xE0, G: 0x18, B: 0x18, A: 0xFF}
	var a, b color.NRGBA
	f := t
	if t < 0.5 {
		a, b, f = green, yellow, t*2
	} else {
		a, b, f = yellow, red, (t-0.5)*2
	}
	return color.NRGBA{
		R: uint8(float32(a.R) + (float32(b.R)-float32(a.R))*f),
		G: uint8(float32(a.G) + (float32(b.G)-float32(a.G))*f),
		B: uint8(float32(a.B) + (float32(b.B)-float32(a.B))*f),
		A: 0xFF,
	}
}

// fillFireBar desenha a barra em fatias de ~2px com cor de fogo pela
// posição no painel: base amarelo vivo -> meio laranja -> topo vermelho.
func (ui *uiState) fillFireBar(gtx layout.Context, bar image.Rectangle,
	r image.Rectangle, dir string, mid, h float32) {
	for y := bar.Min.Y; y < bar.Max.Y; y += 2 {
		y2 := y + 2
		if y2 > bar.Max.Y {
			y2 = bar.Max.Y
		}
		yc := (float32(y) + float32(y2)) / 2
		var t float32
		switch dir {
		case "down":
			t = (yc - float32(r.Min.Y)) / h
		case "center":
			t = (yc - mid) / (h / 2)
			if t < 0 {
				t = -t
			}
		default:
			t = (float32(r.Max.Y) - yc) / h
		}
		fillRect(gtx.Ops, image.Rect(bar.Min.X, y, bar.Max.X, y2), fireColor(t))
	}
}

// fireColor mapeia posição 0..1 no painel p/ a paleta de chama
// (base amarelo vivo -> meio laranja -> topo vermelho vivo).
func fireColor(t float32) color.NRGBA {
	if t < 0 {
		t = 0
	}
	if t > 1 {
		t = 1
	}
	stops := []struct {
		t float32
		c color.NRGBA
	}{
		{0.0, color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}},
		{0.05, color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0xFF}},
		{0.2, color.NRGBA{R: 0xFF, G: 0xDD, B: 0x00, A: 0xFF}},
		{0.4, color.NRGBA{R: 0xFF, G: 0x88, B: 0x00, A: 0xFF}},
		{1.0, color.NRGBA{R: 0xFF, G: 0x00, B: 0x00, A: 0xFF}},
	}
	for i := 1; i < len(stops); i++ {
		if t <= stops[i].t {
			f := (t - stops[i-1].t) / (stops[i].t - stops[i-1].t)
			a, b := stops[i-1].c, stops[i].c
			return color.NRGBA{
				R: uint8(float32(a.R) + (float32(b.R)-float32(a.R))*f),
				G: uint8(float32(a.G) + (float32(b.G)-float32(a.G))*f),
				B: uint8(float32(a.B) + (float32(b.B)-float32(a.B))*f),
				A: 0xFF,
			}
		}
	}
	return stops[len(stops)-1].c
}

// specLevelY devolve a posição vertical do nível v conforme a direção.
func specLevelY(dir string, mid, h, v float32) float32 {
	switch dir {
	case "down":
		return mid - h/2 + v*h*1.2
	case "center":
		return mid + (0.5-v)*h*0.9
	default:
		return mid + h/2 - v*h*1.2
	}
}

// specColor resolve a cor da barra i: fg sólido > gradiente > VISCOLOR.
func (ui *uiState) specColor(spec *spectrum.Spec, i, n int, v float32) color.NRGBA {
	if spec != nil {
		if spec.HasFG {
			return spec.FG
		}
		if spec.Palette == "vu" {
			return vuColor(v)
		}
		if spec.Palette == "fire" {
			return fireColor(v)
		}
		if len(spec.Grad) > 0 {
			t := float32(i) / float32(max(1, n-1))
			pos := t * float32(len(spec.Grad)-1)
			k := int(pos)
			if k >= len(spec.Grad)-1 {
				return spec.Grad[len(spec.Grad)-1]
			}
			f := pos - float32(k)
			a, b := spec.Grad[k], spec.Grad[k+1]
			return color.NRGBA{
				R: uint8(float32(a.R) + (float32(b.R)-float32(a.R))*f),
				G: uint8(float32(a.G) + (float32(b.G)-float32(a.G))*f),
				B: uint8(float32(a.B) + (float32(b.B)-float32(a.B))*f),
				A: 0xFF,
			}
		}
	}
	ci := int((1 - v) * 17)
	if ci < 0 {
		ci = 0
	}
	if ci > 17 {
		ci = 17
	}
	return ui.skin.Load().VisColor(ci)
}

// eject abre o diálogo nativo de arquivos; as faixas escolhidas são
// anexadas à playlist e a janela Playlist é exibida.
func (ui *uiState) eject() {
	go func() {
		if androidUI() {
			if p := pickReqPath(); p != "" {
				_ = os.WriteFile(p, []byte("1"), 0o644)
				ui.waitPicked()
				return
			}
			ui.mu.Lock()
			open := ui.plMain.plOpen
			ui.mu.Unlock()
			if !open {
				ui.plMain.toggle()
			}
			return
		}
		files := ui.dialogWrap(pickAudioFiles)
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

// dialogWrap desativa o always-on-top das janelas sfrega durante um
// diálogo nativo (senão o zenity/kdialog abre atrás) e restaura depois.
func (ui *uiState) dialogWrap(fn func() []string) []string {
	if !ui.alwaysOnTop {
		return fn()
	}
	for _, n := range ontopWinNames {
		wmOntop(n, false)
	}
	time.Sleep(400 * time.Millisecond)
	defer func() {
		ui.mu.Lock()
		ui.ontopDone = map[string]bool{}
		ui.mu.Unlock()
		for _, n := range ontopWinNames {
			wmOntop(n, true)
		}
	}()
	return fn()
}
