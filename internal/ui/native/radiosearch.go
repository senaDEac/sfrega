package native

import (
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"

	"sfrega/internal/language"

	"gioui.org/io/event"
	"gioui.org/io/key"
	"gioui.org/io/pointer"
	"gioui.org/layout"
	"gioui.org/op"
	"gioui.org/op/clip"
	"gioui.org/unit"
	"gioui.org/widget"
)

// Busca de rádios — mesma cadeia do VintageRadio (assets/js/radio.js):
// api.tunein.com/profiles → opml.radiotime.com/Tune.ashx →
// stream.core-prod.us-west-2.tunenet.io/listen.stream.

// radioResult é uma estação encontrada na busca (dados do TuneIn).
type radioResult struct {
	Title    string
	Subtitle string
	Desc     string
	Image    string
	GuideID  string
	URL      string // stream direto (estações do catálogo local)
}

var tuneInHTTP = &http.Client{Timeout: 20 * time.Second}

func getJSON(u string, v any) error {
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 sfrega")
	resp, err := tuneInHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errStatus(resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(v)
}

type errStatus string

func (e errStatus) Error() string { return "http " + string(e) }

// tuneInProfiles espelha a resposta de api.tunein.com/profiles.
type tuneInProfiles struct {
	Items []struct {
		Title    string `json:"Title"`
		Children []struct {
			Title       string `json:"Title"`
			Type        string `json:"Type"`
			Image       string `json:"Image"`
			Subtitle    string `json:"Subtitle"`
			Description string `json:"Description"`
			Properties  struct {
				SEOInfo struct {
					Title string `json:"Title"`
				} `json:"SEOInfo"`
			} `json:"Properties"`
			Actions struct {
				Follow struct {
					GuideID string `json:"GuideId"`
				} `json:"Follow"`
			} `json:"Actions"`
		} `json:"Children"`
	} `json:"Items"`
}

// searchTuneIn busca estações no TuneIn (mesma query do VintageRadio).
func searchTuneIn(query string) ([]radioResult, error) {
	u := "https://api.tunein.com/profiles?fullTextSearch=true&query=" +
		url.QueryEscape(query) +
		"&formats=mp3,aac,ogg,flash,html,hls" +
		"&serial=369bf28b-5bc3-4ee1-bb43-14c29616cfd5" +
		"&partnerId=RadioTime&version=4.3507&itemUrlScheme=secure&reqAttempt=1"
	var resp tuneInProfiles
	if err := getJSON(u, &resp); err != nil {
		return nil, err
	}
	// o título do container varia com o idioma ("Rádios"/"Stations") —
	// coletar estações de todos os grupos
	var out []radioResult
	seen := map[string]bool{}
	for _, it := range resp.Items {
		for _, c := range it.Children {
			if c.Type != "Station" || c.Actions.Follow.GuideID == "" || seen[c.Actions.Follow.GuideID] {
				continue
			}
			seen[c.Actions.Follow.GuideID] = true
			title := c.Properties.SEOInfo.Title
			if title == "" {
				title = c.Title
			}
			out = append(out, radioResult{
				Title:    title,
				Subtitle: c.Subtitle,
				Desc:     c.Description,
				Image:    c.Image,
				GuideID:  c.Actions.Follow.GuideID,
			})
		}
	}
	return out, nil
}

// normRadioQuery normaliza texto para comparação: minúsculo, sem acentos
// e só [a-z0-9] — "Rádio 80 FM" e "radio80fm" viram a mesma chave.
var radioNormT = transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC)

func normRadioQuery(s string) string {
	t, _, err := transform.String(radioNormT, strings.ToLower(s))
	if err != nil {
		t = strings.ToLower(s)
	}
	var b strings.Builder
	for _, r := range t {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// mergeRadioResults antepõe estações do catálogo local que casam com a
// busca (nome normalizado contido na query ou vice-versa). O catálogo tem
// URLs diretas valendo mais que o GuideId do TuneIn, que nem sempre resolve.
func mergeRadioResults(query string, remote []radioResult) []radioResult {
	q := normRadioQuery(query)
	if q == "" {
		return remote
	}
	var out []radioResult
	seen := map[string]bool{}
	for _, st := range radiosList {
		n := normRadioQuery(st.Name)
		if n == "" || !(strings.Contains(n, q) || strings.Contains(q, n)) {
			continue
		}
		seen[n] = true
		out = append(out, radioResult{
			Title:    st.Name,
			Subtitle: st.Desc,
			Image:    st.Icon,
			GuideID:  st.Guide,
			URL:      st.URL,
		})
	}
	for _, r := range remote {
		n := normRadioQuery(r.Title)
		if n != "" && seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, r)
	}
	return out
}

// resolveRadioStream resolve o GuideId num URL de stream reproduzível.
// O Tune.ashx já devolve a url direta do áudio; o endpoint listen.stream
// da cadeia original do site está fora do ar (DNS morto) — fica como
// fallback para o caso de voltar.
func resolveRadioStream(guideID string) (streamURL string, err error) {
	u := "https://opml.radiotime.com/Tune.ashx?id=" + url.QueryEscape(guideID) +
		"&render=json&formats=mp3,aac,ogg,flash,html,hls&partnerId=RadioTime"
	var tune struct {
		Body []struct {
			GuideID string `json:"guide_id"`
			URL     string `json:"url"`
		} `json:"body"`
	}
	if err := getJSON(u, &tune); err != nil {
		return "", err
	}
	if len(tune.Body) == 0 {
		return "", errStatus("sem body")
	}
	if tune.Body[0].URL != "" {
		return tune.Body[0].URL, nil
	}
	if tune.Body[0].GuideID == "" {
		return "", errStatus("sem guide_id")
	}
	// JS faz guide_id.replace('e','') — remove o 'e' inicial do id
	id := strings.TrimPrefix(tune.Body[0].GuideID, "e")

	u2 := "https://stream.core-prod.us-west-2.tunenet.io/listen.stream?streamId=" +
		url.QueryEscape(id) + "&render=json"
	var ls struct {
		Streams []struct {
			URL string `json:"Url"`
		} `json:"Streams"`
	}
	if err := getJSON(u2, &ls); err != nil {
		return "", err
	}
	if len(ls.Streams) == 0 || ls.Streams[0].URL == "" {
		return "", errStatus("sem stream")
	}
	return ls.Streams[0].URL, nil
}

// ---- UI: painel de busca na janela Radio (botão LIST) ----

const (
	radioSrchRowH  = 42 // linha de resultado (ícone + nome + info)
	radioSrchPageN = 10 // resultados por página (setas ◀ ▶)
)

// startRadioSearch dispara a busca TuneIn em background.
func (pl *plw) startRadioSearch() {
	q := strings.TrimSpace(pl.radioEd.Text())
	if q == "" || pl.radioSearching {
		return
	}
	pl.radioSearching = true
	pl.radioSrchStat = language.T("radio.search.busy")
	pl.radioResults = nil
	pl.radioPage = 0
	pl.radioScroll = 0
	pl.radioScrollAcc = 0
	if pl.win != nil {
		pl.win.Invalidate()
	}
	go func() {
		res, err := searchTuneIn(q)
		pl.radioSearching = false
		if err != nil {
			pl.radioSrchStat = language.T("radio.search.error") + " " + err.Error()
			res = nil
		}
		pl.radioResults = mergeRadioResults(q, res)
		if err == nil {
			pl.radioSrchStat = ""
		}
		if pl.win != nil {
			pl.win.Invalidate()
		}
	}()
}

// playRadioResult resolve o stream da estação e toca (background — a
// resolução são 2 chamadas HTTP).
func (pl *plw) playRadioResult(r radioResult) {
	if r.URL != "" {
		_ = pl.ui.p.PlayStream(r.Title, r.URL)
		return
	}
	pl.radioSrchStat = fmt.Sprintf(language.T("radio.search.resolving"), r.Title)
	if pl.win != nil {
		pl.win.Invalidate()
	}
	go func() {
		u, err := resolveRadioStream(r.GuideID)
		pl.radioSrchStat = ""
		if err == nil && u != "" {
			_ = pl.ui.p.PlayStream(r.Title, u)
		}
		if pl.win != nil {
			pl.win.Invalidate()
		}
	}()
}

// plRadioSearch desenha o painel de busca no lugar da lista de faixas.
func (pl *plw) plRadioSearch(gtx layout.Context, listR image.Rectangle) {
	ui := pl.ui

	cs := clip.Rect(listR).Push(gtx.Ops)
	defer cs.Pop()

	// campo de busca no topo
	inR := image.Rect(listR.Min.X, listR.Min.Y, listR.Max.X, listR.Min.Y+24)
	fillRect(gtx.Ops, inR, color.NRGBA{R: 0x10, G: 0x10, B: 0x18, A: 0xFF})
	bevel(gtx, inR, colBevelLight, colBevelDark)

	// editor dentro do clip+offset da caixa: Update e Layout registram as
	// áreas de evento (clique/foco) na posição certa
	// clique no campo dá foco ao editor (o clicker interno não recebe
	// os eventos dentro do op.Offset desta lista)
	{
		dc := clip.Rect(inR).Push(gtx.Ops)
		event.Op(gtx.Ops, &pl.radioEdDbg)
		dc.Pop()
		for {
			_, ok := gtx.Event(pointer.Filter{Target: &pl.radioEdDbg, Kinds: pointer.Release})
			if !ok {
				break
			}
			gtx.Execute(key.FocusCmd{Tag: &pl.radioEd})
		}
	}
	ic := clip.Rect(inR).Push(gtx.Ops)
	off := op.Offset(image.Pt(inR.Min.X+6, inR.Min.Y+5)).Push(gtx.Ops)
	gtxE := gtx
	gtxE.Constraints = layout.Constraints{Min: image.Point{}, Max: image.Pt(inR.Dx()-12, 14)}
	textMat := ui.txtMat(gtx, color.NRGBA{R: 0xEE, G: 0xEE, B: 0xEE, A: 0xFF})
	selMat := ui.txtMat(gtx, color.NRGBA{R: 0x40, G: 0x80, B: 0xFF, A: 0xFF})
	ui.shapeMu.Lock()
	for {
		ev, ok := pl.radioEd.Update(gtxE)
		if !ok {
			break
		}
		if _, isSubmit := ev.(widget.SubmitEvent); isSubmit {
			pl.startRadioSearch()
		}
	}
	pl.radioEd.Layout(gtxE, ui.shaper, ui.fontUI, unit.Sp(10), textMat, selMat)
	ui.shapeMu.Unlock()
	off.Pop()
	ic.Pop()
	if pl.radioEd.Len() == 0 {
		ui.plTextAt(gtx, language.T("radio.search.hint"),
			color.NRGBA{R: 0x60, G: 0x60, B: 0x68, A: 0xFF}, image.Pt(inR.Min.X+7, inR.Min.Y+7))
	}

	// status / resultados
	resTop := inR.Max.Y + 4
	navR := image.Rect(listR.Max.X-92, resTop, listR.Max.X-6, resTop+18)
	pageTop := resTop + 22
	areaH := listR.Max.Y - pageTop
	if pl.radioSearching {
		ui.plTextAt(gtx, language.T("radio.search.searching"),
			colRadioDim, image.Pt(listR.Min.X+4, pageTop+2))
	}
	if pl.radioSrchStat != "" {
		ui.plTextAt(gtx, pl.radioSrchStat,
			colRadioDim, image.Pt(listR.Min.X+4, pageTop+2))
	}

	all := pl.radioResults
	pages := (len(all) + radioSrchPageN - 1) / radioSrchPageN
	if pages < 1 {
		pages = 1
	}
	if pl.radioPage >= pages {
		pl.radioPage = pages - 1
	}
	if pl.radioPage < 0 {
		pl.radioPage = 0
	}
	pStart := pl.radioPage * radioSrchPageN
	pEnd := pStart + radioSrchPageN
	if pEnd > len(all) {
		pEnd = len(all)
	}
	results := all[pStart:pEnd]

	// navegação ◀ ▶ + "página/total"
	if len(all) > 0 {
		pgBtn := func(idx int, r image.Rectangle, label string, enabled bool, fn func()) {
			fillRect(gtx.Ops, r, color.NRGBA{R: 0x30, G: 0x30, B: 0x3A, A: 0xFF})
			fg := colRadioDim
			if enabled {
				fg = colRadioTxt
			}
			ui.plTextAt(gtx, label, fg,
				image.Pt(r.Min.X+r.Dx()/2-4, r.Min.Y+4))
			if !enabled || pl.radioPop != nil {
				return
			}
			if ui.button(gtx, &pl.radioPgBtns[idx], r, func(gtx layout.Context, down bool) {
				if down {
					fillRect(gtx.Ops, image.Rect(0, 0, r.Dx(), r.Dy()),
						color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0x14})
				}
			}) && !pl.radioPgBtns[idx].lastBtns.Contain(pointer.ButtonSecondary) {
				fn()
			}
		}
		prevR := image.Rect(navR.Min.X, navR.Min.Y, navR.Min.X+22, navR.Max.Y)
		nextR := image.Rect(navR.Max.X-22, navR.Min.Y, navR.Max.X, navR.Max.Y)
		pgBtn(0, prevR, "◀", pl.radioPage > 0, func() {
			pl.radioPage--
			pl.radioScroll = 0
		})
		pgBtn(1, nextR, "▶", pl.radioPage < pages-1, func() {
			pl.radioPage++
			pl.radioScroll = 0
		})
		ui.plTextAt(gtx,
			fmt.Sprintf("%d/%d", pl.radioPage+1, pages), colRadioDim,
			image.Pt(prevR.Max.X+4, navR.Min.Y+4))
	}

	contentH := len(results) * radioSrchRowH
	maxScroll := contentH - areaH
	if maxScroll < 0 {
		maxScroll = 0
	}
	if pl.radioScrollAcc != 0 {
		pl.radioScroll -= pl.radioScrollAcc
		pl.radioScrollAcc = 0
	}
	if pl.radioScroll > float32(maxScroll) {
		pl.radioScroll = float32(maxScroll)
	}
	if pl.radioScroll < 0 {
		pl.radioScroll = 0
	}
	if len(all) == 0 && !pl.radioSearching && pl.radioSrchStat == "" {
		ui.plTextAt(gtx, language.T("radio.search.empty"),
			colRadioDim, image.Pt(listR.Min.X+4, pageTop+2))
		// aviso ~20px abaixo da mensagem de vazio
		pl.plRadioNote(gtx, image.Rect(listR.Min.X+4, pageTop+24, listR.Max.X-4, listR.Max.Y))
	}

	visTop := int(pl.radioScroll) / radioSrchRowH
	visBot := (int(pl.radioScroll) + areaH + radioSrchRowH - 1) / radioSrchRowH
	for row := visTop; row <= visBot && row < len(results); row++ {
		if row < 0 {
			continue
		}
		r := results[row]
		ry := pageTop + row*radioSrchRowH - int(pl.radioScroll)
		line := image.Rect(listR.Min.X, ry, listR.Max.X, ry+radioSrchRowH-1)
		if line.Max.Y < pageTop || line.Min.Y > listR.Max.Y {
			continue
		}

		// ícone (reusa o cache de ícones remotos)
		st := radioStation{Icon: r.Image, Name: r.Title}
		ir := image.Rect(line.Min.X+4, ry+4, line.Min.X+36, ry+36)
		if img := radioIcon(st); img != nil {
			blit(gtx, img, ir)
		} else {
			fillRect(gtx.Ops, ir, colRadioPh)
			if img := radioFallbackIcon(); img != nil {
				blit(gtx, img, ir)
			}
		}
		if ui.p.StreamTitle() != "" && ui.p.StreamTitle() == r.Title {
			rrectBorder(gtx, ir, 6, 2, color.NRGBA{R: 0x30, G: 0xD0, B: 0x40, A: 0xFF})
		}

		// nome + info clipados à direita do ícone
		nc := clip.Rect(image.Rect(line.Min.X+42, ry+2, line.Max.X-10, ry+radioSrchRowH-2)).Push(gtx.Ops)
		ui.plTextAt(gtx, r.Title, colRadioTxt,
			image.Pt(line.Min.X+42, ry+6))
		info := r.Subtitle
		if r.Desc != "" {
			if info != "" {
				info += "  ·  " + r.Desc
			} else {
				info = r.Desc
			}
		}
		if info != "" {
			ui.plTextAt(gtx, info, colRadioDim,
				image.Pt(line.Min.X+42, ry+24))
		}
		nc.Pop()

		for len(pl.radioSrchBtns) < len(results) {
			pl.radioSrchBtns = append(pl.radioSrchBtns, uibtn{})
		}
		b := &pl.radioSrchBtns[row]
		if pl.radioPop == nil {
			b.scrollFn = func(dy float32) { pl.radioScrollAcc += dy }
			b.dragFn = func(dx, dy float32) { pl.radioScrollAcc += dy }
		} else {
			b.scrollFn = nil
			b.dragFn = nil
		}
		if ui.button(gtx, b, line, func(gtx layout.Context, down bool) {
			if down {
				fillRect(gtx.Ops, image.Rect(0, 0, line.Dx(), line.Dy()),
					color.NRGBA{R: 0xFF, G: 0xFF, B: 0xFF, A: 0x14})
			}
		}) {
			pick := radioPickOfResult(r)
			if b.lastBtns.Contain(pointer.ButtonSecondary) {
				pl.openRadioPop(line.Min.X+10, line.Min.Y+10, pick)
			} else {
				now := time.Now()
				dbl := now.Sub(b.lastClick) < 500*time.Millisecond
				b.lastClick = now
				if dbl {
					b.lastClick = time.Time{}
					pl.playRadioPick(pick)
				}
			}
		}
	}
}
