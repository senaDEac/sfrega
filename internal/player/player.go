// Package player implementa o núcleo do player: playlist, transporte,
// pipeline de decode → análise de espectro → ring buffer → dispositivo.
package player

import (
	"bufio"
	"encoding/json"
	"errors"
	"image"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"sfrega/internal/audio"
	"sfrega/internal/spectrum"
)

// eqBandFreqs são as frequências centrais do equalizador de 10 bandas (ISO).
var eqBandFreqs = [10]float64{31, 62, 125, 250, 500, 1000, 2000, 4000, 8000, 16000}

// biquad é um filtro biquad (RBJ peaking EQ).
type biquad struct {
	b0, b1, b2, a1, a2 float64
	z1, z2             float64
}

func (b *biquad) process(x float64) float64 {
	y := b.b0*x + b.z1
	b.z1 = b.b1*x - b.a1*y + b.z2
	b.z2 = b.b2*x - b.a2*y
	return y
}

func (b *biquad) reset() { b.z1, b.z2 = 0, 0 }

// eqState contém os filtros EQ por banda e canal.
type eqState struct {
	filters [10][2]biquad
}

// eqFromGains calcula coeficientes para ganhos em dB (len deve ser 10).
func eqFromGains(gainsDb [10]float64, sampleRate uint32) *eqState {
	e := &eqState{}
	for b := 0; b < 10; b++ {
		e.filters[b][0] = biquad{b0: 1} // identity (bypass)
		e.filters[b][1] = biquad{b0: 1}
	}
	Q := 1.4
	for band := 0; band < 10; band++ {
		db := gainsDb[band]
		if math.Abs(db) < 0.01 {
			continue // bypass
		}
		A := math.Pow(10, db/40)
		w0 := 2 * math.Pi * eqBandFreqs[band] / float64(sampleRate)
		cosw := math.Cos(w0)
		sinw := math.Sin(w0)
		alpha := sinw / (2 * Q)
		b0 := 1 + alpha*A
		b1 := -2 * cosw
		b2 := 1 - alpha*A
		a0 := 1 + alpha/A
		a1 := -2 * cosw
		a2 := 1 - alpha/A
		for ch := 0; ch < 2; ch++ {
			e.filters[band][ch] = biquad{
				b0: b0 / a0, b1: b1 / a0, b2: b2 / a0,
				a1: a1 / a0, a2: a2 / a0,
			}
		}
	}
	return e
}

const (
	decodeChunkFrames = 4096
	ringSeconds       = 2 // ~2s de buffer
)

// Event é emitido para a UI.
type Event struct {
	Kind     string // "track-change", "state-change", "eof", "error", "spectrum"
	Index    int
	Title    string
	Playing  bool
	Volume   float32
	Duration time.Duration
	Bands    [spectrum.Bands]float32
	Err      error
}

// pcmChunk é um bloco de PCM decodificado aguardando ser analisado na
// posição em que for efetivamente reproduzido (não na decodificação).
type pcmChunk struct {
	start uint64    // frame absoluto (decoded)
	pcm   []float32 // amostras intercaladas
}

// pcmDecoder é o mínimo que o Player precisa de um decodificador de áudio
// (arquivo local via audio.Decoder ou stream via audio.StreamDecoder).
type pcmDecoder interface {
	ReadPCM(buf []float32, frames uint64) uint64
	SampleRate() uint32
	Channels() uint32
	SeekFrame(frame int64) bool
	Path() string
	Close()
}

// Player é o núcleo do player.
type Player struct {
	mu        sync.Mutex
	tracks    []string
	index     int
	liveTitle string        // título de stream ao vivo ("" = faixa da playlist)
	liveURL   string        // url do stream ao vivo
	queue     []int         // ordem de reprodução de um grupo (nil = playlist inteira)
	qpos      int           // posição atual dentro de queue (-1 = sem fila)
	listFile  string        // playlist persistida em m3u ("" = desativado)
	noPersist atomic.Bool   // outra lista ativa (Radio/Video): não gravar m3u/resume
	tagsFile  string        // cache de tags persistido em tags.json
	lib       *trackLibrary // metadados por faixa (plays/rating/tags)
	dec       pcmDecoder
	rb        *audio.RingBuffer
	dev       *audio.Device
	analyzer  *spectrum.Analyzer

	playing     atomic.Bool
	repeat      atomic.Bool
	shuffle     atomic.Bool
	shufRemain  []int         // faixas restantes da lista ativa em ordem embaralhada
	volume      atomic.Uint32 // float32 bits
	speed       atomic.Uint64 // float64 bits (velocidade de reprodução)
	eq          atomic.Value  // *eqState
	preamp      atomic.Uint32 // float32 bits (ganho pré-EQ em dB, clamp ±12)
	pan         atomic.Uint32 // float32 bits (-1 esquerda .. +1 direita)
	decoded     atomic.Uint64 // frames decodificados totais da faixa
	dualMono    atomic.Bool   // faixa com correlação L/R alta (mono/dual-mono)
	kbpsCache   sync.Map      // path -> kbps estimado
	durCache    sync.Map      // path -> uint64 frames totais (MP3 exige varredura)
	done        chan struct{}
	trackDone   chan struct{} // cancelado ao trocar de faixa
	events      chan Event
	lastBands   atomic.Value // [spectrum.Bands]float32
	aqMu        sync.Mutex
	analyzeQ    []pcmChunk // PCM decodificado aguardando a posição tocada
	idleN       int        // contador p/ decaimento do espectro parado
	waveMu      sync.Mutex
	wave        []float32 // últimas amostras mono p/ osciloscópio
	tagMu       sync.Mutex
	tagCache    map[string]tagInfo // cache de metadados de áudio por path
	artDir      string             // diretório das capas extraídas (covers/)
	coverMu     sync.Mutex
	coverCache  map[string]image.Image // thumbs por nome de capa
	coverPend   map[string]bool        // decodes de thumb em andamento
	genreMu     sync.Mutex
	genresList  []string          // gêneros distintos (preenchido pelo warmTags)
	genreFirst  map[string]string // gênero → path da primeira ocorrência
	genreCount  map[string]int    // gênero → total de faixas
	artistMu    sync.Mutex
	artistsList []string          // artistas distintos (preenchido pelo warmTags)
	artistFirst map[string]string // artista → path da primeira ocorrência
	artistCount map[string]int    // artista → total de faixas
	foldersList []string          // diretórios distintos (preenchido pelo warmTags)
	folderFirst map[string]string // dir → path da primeira ocorrência
	folderCount map[string]int    // dir → total de faixas
	albumsList  []string          // álbuns distintos (preenchido pelo warmTags)
	albumFirst  map[string]string // álbum → path da primeira ocorrência
	albumCount  map[string]int    // álbum → total de faixas

	// OnWarmed é chamado ao fim de cada warmPaths (tags/capas preenchidas).
	// A UI usa para reconstruir índices que dependem do cache de tags.
	OnWarmed func()
}

// tagPeek retorna o tag em cache sem ler o arquivo (seguro para a UI).
func (p *Player) tagPeek(path string) (tagInfo, bool) {
	p.tagMu.Lock()
	defer p.tagMu.Unlock()
	t, ok := p.tagCache[path]
	return t, ok
}

// tagForPath retorna os metadados de áudio da faixa (com cache).
func (p *Player) tagForPath(path string) tagInfo {
	p.tagMu.Lock()
	if t, ok := p.tagCache[path]; ok {
		p.tagMu.Unlock()
		return t
	}
	p.tagMu.Unlock()
	t := readAudioTag(path)
	p.tagMu.Lock()
	if p.tagCache == nil {
		p.tagCache = map[string]tagInfo{}
	}
	p.tagCache[path] = t
	p.tagMu.Unlock()
	return t
}

// warmTags pré-carrega tags das faixas em background e calcula os gêneros.
// Não pode ser chamado com p.mu segurado.
func (p *Player) warmTags(paths []string) {
	cp := append([]string(nil), paths...)
	p.computeGenres(cp) // cache pré-carregado do tags.json: gêneros instantâneos
	p.warmPaths(cp, true)
}

// warmPaths preenche tags e capas das faixas em background. withIndices=true
// recalcula os índices do player (só a lista ativa); uma lista que pertence a
// outra janela usa false — os índices dela são da própria janela (plMeta).
// Não pode ser chamado com p.mu segurado.
func (p *Player) warmPaths(cp []string, withIndices bool) {
	jobs := make(chan string)
	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for path := range jobs {
				t := p.tagForPath(path)
				if t.Cover == "" {
					art := t.Art
					if len(art) == 0 {
						art = readAudioTag(path).Art // tag do cache: relê p/ arte
					}
					cov := p.saveCover(path, art)
					p.tagMu.Lock()
					if c, ok := p.tagCache[path]; ok {
						c.Cover = cov
						c.Art = nil
						p.tagCache[path] = c
					}
					p.tagMu.Unlock()
				}
			}
		}()
	}
	done := make(chan struct{})
	go func() { // gêneros progridem enquanto o warm roda
		tk := time.NewTicker(2 * time.Second)
		defer tk.Stop()
		for {
			select {
			case <-done:
				return
			case <-tk.C:
				if withIndices {
					p.computeGenres(cp)
					p.computeArtists(cp)
				}
			}
		}
	}()
	go func() {
		for _, path := range cp {
			jobs <- path
		}
		close(jobs)
		wg.Wait()
		close(done)
		if withIndices {
			p.computeGenres(cp)
			p.computeArtists(cp)
		}
		p.saveTags()
		if p.OnWarmed != nil {
			p.OnWarmed()
		}
	}()
}

// computeGenres recalcula a lista de gêneros distintos na ordem das faixas.
func (p *Player) computeGenres(paths []string) {
	seen := map[string]bool{}
	first := map[string]string{}
	count := map[string]int{}
	var genres []string
	for _, path := range paths {
		t, _ := p.tagPeek(path)
		if t.Genre == "" {
			continue
		}
		count[t.Genre]++
		if !seen[t.Genre] {
			seen[t.Genre] = true
			first[t.Genre] = path
			genres = append(genres, t.Genre)
		}
	}
	sort.Slice(genres, func(a, b int) bool {
		return strings.ToLower(genres[a]) < strings.ToLower(genres[b])
	})
	p.genreMu.Lock()
	p.genresList = genres
	p.genreFirst = first
	p.genreCount = count
	p.genreMu.Unlock()
}

// GenreTrackCount retorna o total de faixas do gênero.
func (p *Player) GenreTrackCount(genre string) int {
	p.genreMu.Lock()
	defer p.genreMu.Unlock()
	return p.genreCount[genre]
}

// GenreCover retorna a capa da primeira faixa do gênero (nil se não houver).
func (p *Player) GenreCover(genre string) image.Image {
	p.genreMu.Lock()
	path := p.genreFirst[genre]
	p.genreMu.Unlock()
	return p.coverForPath(path)
}

// computeArtists recalcula a lista de artistas distintos na ordem das faixas.
func (p *Player) computeArtists(paths []string) {
	seen := map[string]bool{}
	first := map[string]string{}
	count := map[string]int{}
	var artists []string
	seenF := map[string]bool{}
	fFirst := map[string]string{}
	fCount := map[string]int{}
	var folders []string
	seenA := map[string]bool{}
	aFirst := map[string]string{}
	aCount := map[string]int{}
	var albums []string
	for _, path := range paths {
		t, _ := p.tagPeek(path)
		if t.Artist != "" {
			count[t.Artist]++
			if !seen[t.Artist] {
				seen[t.Artist] = true
				first[t.Artist] = path
				artists = append(artists, t.Artist)
			}
		}
		dir := filepath.Dir(path)
		fCount[dir]++
		if !seenF[dir] {
			seenF[dir] = true
			fFirst[dir] = path
			folders = append(folders, dir)
		}
		if t.Album != "" {
			aCount[t.Album]++
			if !seenA[t.Album] {
				seenA[t.Album] = true
				aFirst[t.Album] = path
				albums = append(albums, t.Album)
			}
		}
	}
	sort.Slice(artists, func(a, b int) bool {
		return strings.ToLower(artists[a]) < strings.ToLower(artists[b])
	})
	sort.Slice(folders, func(a, b int) bool {
		return strings.ToLower(filepath.Base(folders[a])) < strings.ToLower(filepath.Base(folders[b]))
	})
	sort.Slice(albums, func(a, b int) bool {
		return strings.ToLower(albums[a]) < strings.ToLower(albums[b])
	})
	p.artistMu.Lock()
	p.artistsList = artists
	p.artistFirst = first
	p.artistCount = count
	p.foldersList = folders
	p.folderFirst = fFirst
	p.folderCount = fCount
	p.albumsList = albums
	p.albumFirst = aFirst
	p.albumCount = aCount
	p.artistMu.Unlock()
}

// ArtistTrackCount retorna o total de faixas do artista.
func (p *Player) ArtistTrackCount(artist string) int {
	p.artistMu.Lock()
	defer p.artistMu.Unlock()
	return p.artistCount[artist]
}

// ArtistCover retorna a capa da primeira faixa do artista (nil se não houver).
func (p *Player) ArtistCover(artist string) image.Image {
	p.artistMu.Lock()
	path := p.artistFirst[artist]
	p.artistMu.Unlock()
	return p.coverForPath(path)
}

// Artists retorna os artistas distintos das faixas (cache do warmTags).
func (p *Player) Artists() []string {
	p.artistMu.Lock()
	defer p.artistMu.Unlock()
	return append([]string(nil), p.artistsList...)
}

// Folders retorna os diretórios distintos das faixas, ordenados por nome.
func (p *Player) Folders() []string {
	p.artistMu.Lock()
	defer p.artistMu.Unlock()
	return append([]string(nil), p.foldersList...)
}

// FolderName retorna o nome de exibição do diretório (base).
func (p *Player) FolderName(dir string) string {
	return filepath.Base(dir)
}

// FolderTrackCount retorna o total de faixas do diretório.
func (p *Player) FolderTrackCount(dir string) int {
	p.artistMu.Lock()
	defer p.artistMu.Unlock()
	return p.folderCount[dir]
}

// FolderCover retorna a capa da primeira faixa do diretório (nil se não houver).
func (p *Player) FolderCover(dir string) image.Image {
	p.artistMu.Lock()
	path := p.folderFirst[dir]
	p.artistMu.Unlock()
	return p.coverForPath(path)
}

// FolderTracks retorna os índices das faixas do diretório.
func (p *Player) FolderTracks(dir string) []int {
	p.mu.Lock()
	tracks := append([]string(nil), p.tracks...)
	p.mu.Unlock()
	var out []int
	for i, path := range tracks {
		if filepath.Dir(path) == dir {
			out = append(out, i)
		}
	}
	return out
}

// Albums retorna os álbuns distintos das faixas, ordenados por nome.
func (p *Player) Albums() []string {
	p.artistMu.Lock()
	defer p.artistMu.Unlock()
	return append([]string(nil), p.albumsList...)
}

// AlbumTrackCount retorna o total de faixas do álbum.
func (p *Player) AlbumTrackCount(album string) int {
	p.artistMu.Lock()
	defer p.artistMu.Unlock()
	return p.albumCount[album]
}

// AlbumCover retorna a capa da primeira faixa do álbum (nil se não houver).
func (p *Player) AlbumCover(album string) image.Image {
	p.artistMu.Lock()
	path := p.albumFirst[album]
	p.artistMu.Unlock()
	return p.coverForPath(path)
}

// AlbumTracks retorna os índices das faixas do álbum.
func (p *Player) AlbumTracks(album string) []int {
	var out []int
	for i := 0; i < p.Count(); i++ {
		if p.trackAlbum(i) == album {
			out = append(out, i)
		}
	}
	return out
}

// TrackAlbum retorna o álbum da faixa i (metadado), "" se não houver.
func (p *Player) TrackAlbum(i int) string { return p.trackAlbum(i) }

// trackAlbum retorna o álbum do metadado da faixa i ("" se não houver).
func (p *Player) trackAlbum(i int) string {
	p.mu.Lock()
	var path string
	if i >= 0 && i < len(p.tracks) {
		path = p.tracks[i]
	}
	p.mu.Unlock()
	if path == "" {
		return ""
	}
	t, _ := p.tagPeek(path)
	return t.Album
}

// TracksForArtist retorna os índices das faixas do artista ("" = todas).
func (p *Player) TracksForArtist(artist string) []int {
	p.mu.Lock()
	n := len(p.tracks)
	p.mu.Unlock()
	if artist == "" {
		out := make([]int, n)
		for i := range out {
			out[i] = i
		}
		return out
	}
	var out []int
	for i := 0; i < n; i++ {
		if p.trackArtist(i) == artist {
			out = append(out, i)
		}
	}
	return out
}

// trackArtist retorna o artista do metadado da faixa i ("" se não houver).
func (p *Player) trackArtist(i int) string {
	p.mu.Lock()
	var path string
	if i >= 0 && i < len(p.tracks) {
		path = p.tracks[i]
	}
	p.mu.Unlock()
	if path == "" {
		return ""
	}
	t, _ := p.tagPeek(path)
	return t.Artist
}

// TrackTitle retorna o nome de exibição da faixa i: título do metadado
// (ou "Artista - Título") quando existe; senão o nome do arquivo.
// hasMeta indica se o nome veio de metadados (para destaque na UI).
func (p *Player) TrackTitle(i int) (name string, hasMeta bool) {
	p.mu.Lock()
	var path string
	if i >= 0 && i < len(p.tracks) {
		path = p.tracks[i]
	}
	p.mu.Unlock()
	if path == "" {
		return "", false
	}
	t, _ := p.tagPeek(path)
	return displayNameCached(t, path), t.Title != "" || t.Artist != ""
}

// TrackParts retorna artista e título separados do metadado da faixa i.
func (p *Player) TrackParts(i int) (artist, title string, hasMeta bool) {
	p.mu.Lock()
	var path string
	if i >= 0 && i < len(p.tracks) {
		path = p.tracks[i]
	}
	p.mu.Unlock()
	if path == "" {
		return "", "", false
	}
	t, _ := p.tagPeek(path)
	return t.Artist, t.Title, t.Title != "" || t.Artist != ""
}

// TrackGenre retorna o gênero da faixa i (metadado), "" se não houver.
func (p *Player) TrackGenre(i int) string {
	p.mu.Lock()
	var path string
	if i >= 0 && i < len(p.tracks) {
		path = p.tracks[i]
	}
	p.mu.Unlock()
	if path == "" {
		return ""
	}
	t, _ := p.tagPeek(path)
	return t.Genre
}

// Genres retorna os gêneros distintos das faixas (cache do warmTags).
func (p *Player) Genres() []string {
	p.genreMu.Lock()
	defer p.genreMu.Unlock()
	return append([]string(nil), p.genresList...)
}

// TracksForGenre retorna os índices das faixas do gênero ("" = todas).
func (p *Player) TracksForGenre(genre string) []int {
	p.mu.Lock()
	n := len(p.tracks)
	p.mu.Unlock()
	if genre == "" {
		out := make([]int, n)
		for i := range out {
			out[i] = i
		}
		return out
	}
	var out []int
	for i := 0; i < n; i++ {
		if p.TrackGenre(i) == genre {
			out = append(out, i)
		}
	}
	return out
}

func displayNameCached(t tagInfo, path string) string {
	if t.Title != "" && t.Artist != "" {
		return t.Artist + " - " + t.Title
	}
	if t.Title != "" {
		return t.Title
	}
	if t.Artist != "" {
		return t.Artist
	}
	return filepath.Base(path)
}

// New cria um Player. rate/channels são do dispositivo de saída.
func New(rate uint32, channels uint32) (*Player, error) {
	capSamples := uint64(rate) * uint64(channels) * ringSeconds
	rb := audio.NewRingBuffer(capSamples)
	if rb == nil {
		return nil, errors.New("player: falha ao criar ring buffer")
	}
	p := &Player{
		rb:       rb,
		done:     make(chan struct{}),
		events:   make(chan Event, 64),
		analyzer: spectrum.New(),
	}
	p.volume.Store(math.Float32bits(1.0))
	p.preamp.Store(math.Float32bits(1))
	p.pan.Store(math.Float32bits(0))
	p.eq.Store(eqFromGains([10]float64{}, 44100))
	go p.resumeLoop()
	go p.analyzeLoop()
	return p, nil
}

func (p *Player) Events() <-chan Event { return p.events }

func (p *Player) emit(e Event) {
	// persiste a última faixa tocada (Title carrega o path) para retomada
	if e.Kind == "track-change" && e.Title != "" && e.Index >= 0 && p.listFile != "" &&
		!p.noPersist.Load() {
		_ = os.WriteFile(p.resumePath(), []byte(e.Title), 0o644)
	}
	select {
	case p.events <- e:
	default:
	}
}

// resumePath retorna o arquivo que guarda a última faixa + posição.
func (p *Player) resumePath() string {
	return filepath.Join(filepath.Dir(p.listFile), "resume.txt")
}

// streamPath é onde o PlayStream grava a última estação tocada
// (name<TAB>url). Qualquer reprodução de arquivo o remove — assim, no
// boot, a existência do arquivo indica que a rádio foi a última a tocar.
func (p *Player) streamPath() string {
	return filepath.Join(filepath.Dir(p.listFile), "stream.txt")
}

// saveResume grava path + fração de posição da faixa atual.
func (p *Player) saveResume() {
	if p.listFile == "" || p.noPersist.Load() {
		return
	}
	p.mu.Lock()
	if p.index < 0 || p.index >= len(p.tracks) {
		p.mu.Unlock()
		return
	}
	data := p.tracks[p.index]
	frac := 0.0
	if p.dec != nil {
		if dur := p.durationFrames(data); dur > 0 {
			frac = float64(p.playedFrames(p.dec.SampleRate(), p.dec.Channels())) / float64(dur)
		}
	}
	// 2ª linha: fração da faixa; 3ª: estado no fechamento
	// ("1" tocando / "0" parado) — define se o boot retoma ou não
	data += "\n" + strconv.FormatFloat(frac, 'g', -1, 64)
	if p.playing.Load() {
		data += "\n1"
	} else {
		data += "\n0"
	}
	p.mu.Unlock()
	_ = os.WriteFile(p.resumePath(), []byte(data), 0o644)
}

// resumeLoop grava a posição periodicamente (sobrevive a kill -9/SIGTERM).
func (p *Player) resumeLoop() {
	tk := time.NewTicker(5 * time.Second)
	defer tk.Stop()
	for {
		select {
		case <-p.done:
			return
		case <-tk.C:
			p.saveResume()
		}
	}
}

// SetPlaylistFile define o arquivo m3u onde a playlist é persistida
// a cada mutação ("" desativa).
func (p *Player) SetPlaylistFile(path string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.listFile = path
	if path != "" {
		dir := filepath.Dir(path)
		p.lib = newTrackLibrary(filepath.Join(dir, "library.json"))
		p.tagsFile = filepath.Join(dir, "tags.json")
		p.artDir = filepath.Join(dir, "covers")
		_ = os.MkdirAll(p.artDir, 0o755)
		p.loadTags()
	} else {
		p.lib = nil
		p.tagsFile = ""
		p.artDir = ""
	}
}

// loadTags carrega o cache de tags persistido (título/artista/gênero).
func (p *Player) loadTags() {
	if p.tagsFile == "" {
		return
	}
	b, err := os.ReadFile(p.tagsFile)
	if err != nil {
		return
	}
	var m map[string]tagInfo
	if json.Unmarshal(b, &m) != nil {
		return
	}
	p.tagMu.Lock()
	if p.tagCache == nil {
		p.tagCache = map[string]tagInfo{}
	}
	for k, v := range m {
		p.tagCache[k] = v
	}
	p.tagMu.Unlock()
}

// saveTags grava o cache de tags de forma atômica.
func (p *Player) saveTags() {
	if p.tagsFile == "" {
		return
	}
	p.tagMu.Lock()
	m := make(map[string]tagInfo, len(p.tagCache))
	for k, v := range p.tagCache {
		m[k] = v
	}
	p.tagMu.Unlock()
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	tmp := p.tagsFile + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		_ = os.Rename(tmp, p.tagsFile)
	}
}

// saveTracksLocked grava a playlist em p.listFile (formato m3u).
func (p *Player) saveTracksLocked() {
	if p.listFile == "" || p.noPersist.Load() {
		return
	}
	p.writeM3U(p.listFile, p.tracks)
}

// writeM3U grava tracks em path no formato m3u.
func (p *Player) writeM3U(path string, tracks []string) {
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	for _, t := range tracks {
		b.WriteString(t + "\n")
	}
	_ = os.WriteFile(path, []byte(b.String()), 0o644)
}

// SavePlaylistFile grava tracks no arquivo de playlist da janela principal
// (playlist.m3u), mesmo quando outra janela está ativa no player — edições
// na Playlist com Radio/Video tocando não podem se perder.
func (p *Player) SavePlaylistFile(tracks []string) {
	p.mu.Lock()
	path := p.listFile
	p.mu.Unlock()
	if path == "" {
		return
	}
	p.writeM3U(path, tracks)
}

// LoadPlaylist lê um arquivo m3u e retorna as faixas (ignora comentários).
func LoadPlaylist(path string) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		out = append(out, l)
	}
	return out
}

// PlaylistFilePath retorna o caminho padrão de persistência da playlist.
func PlaylistFilePath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "/tmp"
	}
	return filepath.Join(home, ".local", "share", "sfrega", "configs", "playlist.m3u")
}

// SetTracks define a playlist.
func (p *Player) SetTracks(tracks []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tracks = append([]string(nil), tracks...)
	p.index = -1
	p.queue = nil
	p.qpos = -1
	p.shufRemain = nil
	// com stream ao vivo (liveTitle) não assume a faixa 0: index=-1 mantém
	// o título do stream e evita que TrackTitle de uma música o sobreponha
	if len(tracks) > 0 && p.liveTitle == "" {
		p.index = 0
	}
	p.ensureMetaLocked()
	p.saveTracksLocked()
	p.emit(Event{Kind: "track-change", Index: p.index, Title: p.currentTitle()})
	p.warmTags(tracks)
	if len(tracks) == 0 {
		p.Pause() // playlist esvaziada: para a reprodução
	}
}

// AddTracks anexa faixas ao fim da playlist sem interromper a reprodução.
// Faixas cujo path já está na playlist são puladas (dedup por caminho).
func (p *Player) AddTracks(tracks []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(tracks) == 0 {
		return
	}
	have := make(map[string]bool, len(p.tracks)+len(tracks))
	for _, t := range p.tracks {
		have[filepath.Clean(t)] = true
	}
	var added []string
	for _, t := range tracks {
		c := filepath.Clean(t)
		if have[c] {
			continue
		}
		have[c] = true
		p.tracks = append(p.tracks, t)
		added = append(added, t)
	}
	if len(added) == 0 {
		return
	}
	// com stream ao vivo não assume a faixa 0 (mesmo motivo do SetTracks)
	if p.index < 0 && p.liveTitle == "" {
		p.index = 0
	}
	p.ensureMetaLocked()
	p.saveTracksLocked()
	p.emit(Event{Kind: "track-change", Index: p.index, Title: p.currentTitle()})
	p.warmTags(added)
}

// ensureMetaLocked cria entradas de metadados (com hashtags) para faixas novas.
func (p *Player) ensureMetaLocked() {
	if p.lib == nil {
		return
	}
	for _, t := range p.tracks {
		p.lib.ensure(t)
	}
	p.lib.flush()
}

// TrackMeta retorna os metadados persistidos da faixa (nil se sem biblioteca).
func (p *Player) TrackMeta(path string) *TrackMeta {
	p.mu.Lock()
	lib := p.lib
	p.mu.Unlock()
	if lib == nil {
		return nil
	}
	return lib.get(path)
}

// SetRating define a nota (0..5) da faixa.
func (p *Player) SetRating(path string, r int) {
	p.mu.Lock()
	lib := p.lib
	p.mu.Unlock()
	if lib == nil {
		return
	}
	lib.setRating(path, r)
	lib.flush()
}

// ResetShuffleCounts zera o contador de shuffle de todas as faixas.
func (p *Player) ResetShuffleCounts() {
	p.mu.Lock()
	lib := p.lib
	p.mu.Unlock()
	if lib != nil {
		lib.resetAllShuffle()
	}
}

// ResetPlayCounts zera o contador de plays de todas as faixas.
func (p *Player) ResetPlayCounts() {
	p.mu.Lock()
	lib := p.lib
	p.mu.Unlock()
	if lib != nil {
		lib.resetAllPlays()
	}
}

// ResetTags remove as hashtags de todas as faixas.
func (p *Player) ResetTags() {
	p.mu.Lock()
	lib := p.lib
	p.mu.Unlock()
	if lib != nil {
		lib.resetAllTags()
	}
}

func (p *Player) currentTitle() string {
	if p.liveTitle != "" {
		return p.liveTitle
	}
	if p.index >= 0 && p.index < len(p.tracks) {
		return p.tracks[p.index]
	}
	return ""
}

// TrackAt retorna o caminho da faixa i (ou "").
func (p *Player) TrackAt(i int) string {
	if i >= 0 && i < len(p.tracks) {
		return p.tracks[i]
	}
	return ""
}

// PlayIndex toca a faixa i da playlist (contexto: playlist inteira).
func (p *Player) PlayIndex(i int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.queue = nil
	p.qpos = -1
	return p.playIndexLocked(i)
}

// PlayInOrder toca a faixa i usando order como sequência de reprodução
// (ex.: faixas do álbum/pasta/artista expandido). Se i não estiver em
// order, cai no comportamento de PlayIndex.
func (p *Player) PlayInOrder(i int, order []int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.queue = nil
	p.qpos = -1
	for k, ti := range order {
		if ti == i {
			p.queue = append([]int(nil), order...)
			p.qpos = k
			break
		}
	}
	return p.playIndexLocked(i)
}

// playQueueAtLocked troca para a posição k da fila ativa.
func (p *Player) playQueueAtLocked(k int) {
	if k < 0 || k >= len(p.queue) {
		return
	}
	p.qpos = k
	p.index = p.queue[k]
	p.playNextLocked()
}

// playQueueAt é playQueueAtLocked com lock (uso fora de Next/autoAdvance).
func (p *Player) playQueueAt(k int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.playQueueAtLocked(k)
}

func (p *Player) playIndexLocked(i int) error {
	if i < 0 || i >= len(p.tracks) {
		return errors.New("player: índice inválido")
	}
	p.index = i
	p.liveTitle = ""
	p.liveURL = ""
	if p.dec != nil {
		p.closeTrackLocked()
		p.rb.Clear()
		p.clearAnalyzeQ()
		p.decoded.Store(0)
	}
	if err := p.openCurrentLocked(); err != nil {
		return err
	}
	p.playing.Store(true)
	if p.shuffle.Load() {
		p.rebuildShufLocked()
	} else {
		p.shufRemain = nil
	}
	p.emit(Event{Kind: "track-change", Index: i, Title: p.currentTitle()})
	return nil
}

func (p *Player) Index() int    { return p.index }
func (p *Player) Count() int    { return len(p.tracks) }
func (p *Player) Playing() bool { return p.playing.Load() }

// StreamTitle retorna o nome da estação em reprodução via PlayStream
// ("" quando uma faixa da playlist está tocando).
func (p *Player) StreamTitle() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.liveTitle
}

// StreamICY retorna o título ICY ("música corrente") do stream ao vivo,
// ou "" quando não há stream ou a estação não envia metadados.
// StreamKey retorna a url do stream ao vivo ("" = faixa da playlist).
func (p *Player) StreamKey() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.liveURL
}

func (p *Player) StreamICY() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if sd, ok := p.dec.(*audio.StreamDecoder); ok {
		return sd.ICYTitle()
	}
	return ""
}

// SetRepeat liga/desliga o repeat da playlist.
func (p *Player) SetRepeat(on bool) { p.repeat.Store(on) }

// Repeat retorna o estado do repeat.
func (p *Player) Repeat() bool { return p.repeat.Load() }

// SetShuffle liga/desliga o shuffle da lista ativa (fila de grupo ou
// playlist inteira). Ao ligar, monta a ordem embaralhada a partir da
// faixa atual; faixas já tocadas nesta sessão podem repetir até a fila
// zerar (aí para, ou reembaralha com repeat ligado).
func (p *Player) SetShuffle(on bool) {
	p.shuffle.Store(on)
	p.mu.Lock()
	defer p.mu.Unlock()
	if on && p.index >= 0 && p.index < len(p.tracks) {
		p.rebuildShufLocked()
	} else if !on {
		p.shufRemain = nil
	}
}

// activeListLocked retorna os índices da lista ativa: a fila do grupo
// expandido quando existe, senão a playlist inteira.
func (p *Player) activeListLocked() []int {
	if p.qpos >= 0 && len(p.queue) > 0 {
		return p.queue
	}
	out := make([]int, len(p.tracks))
	for i := range out {
		out[i] = i
	}
	return out
}

// rebuildShufLocked monta shufRemain com as faixas da lista ativa que
// ainda têm shuffle==0 (não tocadas >=15s neste ciclo), exceto a atual,
// embaralhadas. Quando nenhuma resta, a fila zera e o shuffle para
// (ou zera os contadores e recomeça, se repeat ligado).
func (p *Player) rebuildShufLocked() {
	rem := make([]int, 0)
	for _, ti := range p.activeListLocked() {
		if ti == p.index {
			continue
		}
		if p.lib != nil && p.lib.shuffleCount(p.tracks[ti]) > 0 {
			continue
		}
		rem = append(rem, ti)
	}
	rand.Shuffle(len(rem), func(a, b int) { rem[a], rem[b] = rem[b], rem[a] })
	p.shufRemain = rem
}

// resetShufCountsLocked zera o contador shuffle de todas as faixas da
// lista ativa (início de um novo ciclo com repeat).
func (p *Player) resetShufCountsLocked() {
	if p.lib == nil {
		return
	}
	for _, ti := range p.activeListLocked() {
		if ti >= 0 && ti < len(p.tracks) {
			p.lib.resetShuffle(p.tracks[ti])
		}
	}
	if p.index >= 0 && p.index < len(p.tracks) {
		p.lib.addShuffle(p.tracks[p.index]) // atual já está tocando
	}
	p.lib.flush()
}

// Volume retorna 0..1.
func (p *Player) Volume() float32 { return math.Float32frombits(p.volume.Load()) }

// SetVolume define volume 0..1.
func (p *Player) SetVolume(v float32) {
	if v < 0 {
		v = 0
	}
	if v > 1 {
		v = 1
	}
	p.volume.Store(math.Float32bits(v))
	p.mu.Lock()
	if p.dev != nil {
		p.dev.SetVolume(v)
	}
	p.mu.Unlock()
	p.emit(Event{Kind: "state-change", Volume: v, Playing: p.playing.Load()})
}

// SetEQ define os ganhos do equalizador em dB (10 bandas ISO).
// Requer sampleRate para calcular coeficientes; use EQSampleRate ou 0 para
// usar a taxa da faixa atual quando souber.
func (p *Player) SetEQ(gainsDb [10]float64, sampleRate uint32) {
	if sampleRate == 0 {
		p.mu.Lock()
		if p.dec != nil {
			sampleRate = p.dec.SampleRate()
		}
		p.mu.Unlock()
		if sampleRate == 0 {
			sampleRate = 44100
		}
	}
	p.eq.Store(eqFromGains(gainsDb, sampleRate))
}

// EQGains retorna ganhos atuais (se trackeados externamente).
// SetPreamp define ganho pré-EQ em dB (±12).
func (p *Player) SetPreamp(db float64) {
	if db > 12 {
		db = 12
	}
	if db < -12 {
		db = -12
	}
	// converte dB para multiplicador e guarda em volume-like? guardamos o
	// multiplicador linear em preamp (float32 bits)
	p.preamp.Store(math.Float32bits(float32(math.Pow(10, db/20))))
}

func (p *Player) Preamp() float32 { return math.Float32frombits(p.preamp.Load()) }

// Speed devolve a velocidade de reprodução (1.0 = normal).
func (p *Player) Speed() float64 {
	return math.Float64frombits(p.speed.Load())
}

// SetSpeed define a velocidade de reprodução (clamp 0.1..8).
func (p *Player) SetSpeed(f float64) {
	if f < 0.1 {
		f = 0.1
	}
	if f > 8 {
		f = 8
	}
	p.speed.Store(math.Float64bits(f))
}

// SetBalance define o balanço -1 (esquerda) .. +1 (direita).
func (p *Player) SetBalance(b float32) {
	if b < -1 {
		b = -1
	}
	if b > 1 {
		b = 1
	}
	p.pan.Store(math.Float32bits(b))
	p.mu.Lock()
	if p.dev != nil {
		p.dev.SetPan(b)
	}
	p.mu.Unlock()
}

func (p *Player) Balance() float32 { return math.Float32frombits(p.pan.Load()) }

// Channels retorna o número de canais da faixa atual (0 se nenhuma).
func (p *Player) Channels() uint32 {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dec == nil {
		return 0
	}
	return p.dec.Channels()
}

// Mono reporta se a faixa atual é essencialmente mono (canais L/R
// correlacionados — dual-mono ou mistura quase mono).
func (p *Player) Mono() bool { return p.dualMono.Load() }

// SampleRate retorna a taxa de amostragem da faixa atual (0 se nenhuma).
func (p *Player) SampleRate() uint32 {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dec == nil {
		return 0
	}
	return p.dec.SampleRate()
}

// BitrateKbps estima o bitrate médio da faixa atual (tamanho/duração).
// Retorna 0 enquanto a duração ainda não foi calculada.
func (p *Player) BitrateKbps() int {
	p.mu.Lock()
	if p.dec == nil || p.index < 0 || p.index >= len(p.tracks) {
		p.mu.Unlock()
		return 0
	}
	path := p.tracks[p.index]
	rate := p.dec.SampleRate()
	dur := p.durationFrames(path)
	p.mu.Unlock()
	if dur == 0 || rate == 0 {
		return 0
	}
	if v, ok := p.kbpsCache.Load(path); ok {
		return v.(int)
	}
	fi, err := os.Stat(path)
	if err != nil {
		return 0
	}
	kbps := int(float64(fi.Size()) * 8 / (float64(dur) / float64(rate)) / 1000)
	p.kbpsCache.Store(path, kbps)
	return kbps
}

// SeekFraction posiciona em fração 0..1 da duração.
func (p *Player) SeekFraction(f float64) error {
	if f < 0 {
		f = 0
	}
	if f > 1 {
		f = 1
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dec == nil || p.index < 0 || p.index >= len(p.tracks) {
		return errors.New("player: nada tocando")
	}
	total := p.durationFrames(p.tracks[p.index])
	if total == 0 {
		return errors.New("player: duração desconhecida")
	}
	if !p.dec.SeekFrame(int64(float64(total) * f)) {
		return errors.New("player: seek falhou")
	}
	p.rb.Clear()
	p.clearAnalyzeQ()
	p.decoded.Store(uint64(int64(float64(total) * f)))
	return nil
}

// Tracks retorna uma cópia da playlist.
func (p *Player) Tracks() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.tracks...)
}

// RemoveAt remove a faixa i da playlist.
func (p *Player) RemoveAt(i int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if i < 0 || i >= len(p.tracks) {
		return
	}
	p.tracks = append(p.tracks[:i], p.tracks[i+1:]...)
	p.queue = nil
	p.qpos = -1
	p.shufRemain = nil
	if len(p.tracks) == 0 {
		p.index = -1
		p.resetLocked()
		p.saveTracksLocked()
		return
	}
	if i < p.index {
		p.index--
	} else if i == p.index {
		p.index = -1
		p.index = 0
		if p.dec != nil {
			p.closeTrackLocked()
			p.decoded.Store(0)
		}
	}
	p.saveTracksLocked()
	p.emit(Event{Kind: "track-change", Index: p.index, Title: p.currentTitle()})
}

// Move move a faixa de from para to.
func (p *Player) Move(from, to int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if from < 0 || from >= len(p.tracks) || to < 0 || to >= len(p.tracks) || from == to {
		return
	}
	t := p.tracks[from]
	p.tracks = append(p.tracks[:from], p.tracks[from+1:]...)
	p.tracks = append(p.tracks[:to], append([]string{t}, p.tracks[to:]...)...)
	p.queue = nil
	p.qpos = -1
	p.shufRemain = nil
	if p.index == from {
		p.index = to
	} else if from < p.index && to >= p.index {
		p.index--
	} else if from > p.index && to <= p.index {
		p.index++
	}
	p.saveTracksLocked()
}

// Play inicia a faixa atual.
func (p *Player) Play() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.index < 0 || p.index >= len(p.tracks) {
		return errors.New("player: playlist vazia")
	}
	if p.dec == nil {
		if err := p.openCurrentLocked(); err != nil {
			return err
		}
	}
	if !p.playing.Load() {
		p.playing.Store(true)
		p.emit(Event{Kind: "state-change", Playing: true, Volume: p.Volume()})
	}
	return nil
}

func (p *Player) Pause() {
	if p.playing.CompareAndSwap(true, false) {
		p.rb.Clear()
		p.clearAnalyzeQ()
		p.emit(Event{Kind: "state-change", Playing: false, Volume: p.Volume()})
	}
}

func (p *Player) Toggle() {
	if p.playing.Load() {
		p.Pause()
	} else {
		_ = p.Play()
	}
}

// Next avança; no fim da playlist/fila para (com repeat, volta ao início).
func (p *Player) Next() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.shuffle.Load() && p.shufRemain != nil {
		if len(p.shufRemain) == 0 {
			if p.repeat.Load() {
				p.resetShufCountsLocked()
				p.rebuildShufLocked()
			}
			if len(p.shufRemain) == 0 {
				p.index = -1
				p.resetLocked()
				return
			}
		}
		nxt := p.shufRemain[0]
		p.shufRemain = p.shufRemain[1:]
		p.index = nxt
		if p.qpos >= 0 {
			for k, ti := range p.queue {
				if ti == nxt {
					p.qpos = k
					break
				}
			}
		}
		p.playNextLocked()
		return
	}
	if p.qpos >= 0 {
		switch {
		case p.qpos+1 < len(p.queue):
			p.playQueueAtLocked(p.qpos + 1)
		case p.repeat.Load() && len(p.queue) > 1:
			p.playQueueAtLocked(0)
		default:
			p.index = -1
			p.resetLocked()
		}
		return
	}
	if p.index+1 < len(p.tracks) {
		p.index++
		p.playNextLocked()
	} else {
		p.index = -1
		p.resetLocked()
	}
}

// Prev volta.
func (p *Player) Prev() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.qpos >= 0 {
		if p.qpos > 0 {
			p.playQueueAtLocked(p.qpos - 1)
		} else {
			p.resetLocked()
		}
	} else if p.index-1 >= 0 {
		p.index--
		p.playNextLocked()
	} else {
		p.resetLocked()
	}
	p.emit(Event{Kind: "track-change", Index: p.index, Title: p.currentTitle()})
}

// playNextLocked assume lock; troca de faixa mantendo estado de play.
func (p *Player) playNextLocked() {
	wasPlaying := p.playing.Load()
	p.closeTrackLocked()
	p.rb.Clear()
	p.clearAnalyzeQ()
	p.decoded.Store(0)
	if wasPlaying {
		p.playing.Store(false)
		_ = p.openCurrentLocked()
		p.playing.Store(true)
	} else {
		p.playing.Store(false)
	}
	p.emit(Event{Kind: "track-change", Index: p.index, Title: p.currentTitle()})
}

func (p *Player) resetLocked() {
	p.closeTrackLocked()
	p.rb.Clear()
	p.clearAnalyzeQ()
	p.playing.Store(false)
	p.decoded.Store(0)
	p.emit(Event{Kind: "track-change", Index: p.index, Title: p.currentTitle()})
}

func (p *Player) closeTrackLocked() {
	if p.trackDone != nil {
		close(p.trackDone)
		p.trackDone = nil
	}
	if p.dec != nil {
		p.dec.Close()
		p.dec = nil
	}
	if p.dev != nil {
		p.dev.Close()
		p.dev = nil
	}
}

func (p *Player) openCurrentLocked() error {
	// uma faixa de arquivo passou a tocar: a rádio não é mais a última
	if p.listFile != "" {
		_ = os.Remove(p.streamPath())
	}
	path := p.tracks[p.index]
	// miniaudio primeiro (formatos comuns); ffmpeg cobre todo o resto —
	// inclusive o áudio de containers de vídeo
	var dec pcmDecoder
	if d, err := audio.OpenDecoder(path); err == nil {
		dec = d
	} else if d2, err2 := audio.OpenFFmpeg(path); err2 == nil {
		dec = d2
	} else {
		p.emit(Event{Kind: "error", Err: err, Index: p.index})
		return err
	}
	rate := dec.SampleRate()
	ch := dec.Channels()
	dev, err := audio.OpenDevice(rate, ch, p.rb)
	if err != nil {
		dec.Close()
		return err
	}
	dev.SetVolume(p.Volume())
	dev.SetPan(p.Balance())
	p.dec = dec
	p.dev = dev
	p.dualMono.Store(false)
	if !dev.Start() {
		dec.Close()
		dev.Close()
		p.dec, p.dev = nil, nil
		return errors.New("player: falha ao iniciar dispositivo")
	}
	p.decoded.Store(0)
	p.decoded.Store(0)
	if p.lib != nil {
		p.lib.addPlay(path)
		p.lib.flush()
	}
	p.trackDone = make(chan struct{})
	p.emit(Event{Kind: "track-change", Index: p.index, Title: path,
		Duration: p.duration(path, rate)})
	go p.warmDuration(path)
	go p.decodeLoop(dec, rate, ch, p.trackDone, path, false)
	return nil
}

// PlayStream toca um stream HTTP ao vivo (rádio) via ffmpeg → PCM → ring
// buffer. Não entra na playlist: index fica -1 e o título exibido é o nome
// da estação. Seek/repeat/shuffle não se aplicam.
func (p *Player) PlayStream(name, url string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.queue = nil
	p.qpos = -1
	p.shufRemain = nil
	p.index = -1
	p.liveTitle = name
	p.liveURL = url
	p.closeTrackLocked()
	p.rb.Clear()
	p.clearAnalyzeQ()
	p.decoded.Store(0)
	dec, err := audio.OpenStream(url)
	if err != nil {
		p.emit(Event{Kind: "error", Err: err, Index: -1})
		return err
	}
	dev, err := audio.OpenDevice(44100, 2, p.rb)
	if err != nil {
		dec.Close()
		p.emit(Event{Kind: "error", Err: err, Index: -1})
		return err
	}
	dev.SetVolume(p.Volume())
	dev.SetPan(p.Balance())
	p.dec = dec
	p.dev = dev
	p.dualMono.Store(false)
	if !dev.Start() {
		dec.Close()
		dev.Close()
		p.dec, p.dev = nil, nil
		return errors.New("player: falha ao iniciar dispositivo")
	}
	p.playing.Store(true)
	p.trackDone = make(chan struct{})
	p.emit(Event{Kind: "track-change", Index: -1, Title: name})
	go p.decodeLoop(dec, 44100, 2, p.trackDone, name, true)
	// persiste p/ retomar no próximo boot (última coisa tocada = rádio)
	if p.listFile != "" {
		_ = os.WriteFile(p.streamPath(), []byte(name+"\t"+url), 0o644)
	}
	return nil
}

// SetStreamInfo marca um stream como corrente sem decodificar áudio —
// usado quando um player externo (mpv) assume a saída de A/V. Para a UI
// equivale a um PlayStream, mas playing fica false (não há decoder).
func (p *Player) SetStreamInfo(name, url string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.queue = nil
	p.qpos = -1
	p.shufRemain = nil
	p.index = -1
	p.liveTitle = name
	p.liveURL = url
	p.closeTrackLocked()
	p.rb.Clear()
	p.clearAnalyzeQ()
	p.decoded.Store(0)
	p.playing.Store(false)
	p.emit(Event{Kind: "track-change", Index: -1, Title: name})
	if p.listFile != "" {
		_ = os.WriteFile(p.streamPath(), []byte(name+"\t"+url), 0o644)
	}
}

// warmDuration calcula o total de frames da faixa em background.
// Para MP3 sem header VBR o miniaudio varre o arquivo decodificando —
// caro demais para rodar na thread de UI/playback. Usa um decoder
// separado para não disputar o mutex do decoder de reprodução.
func (p *Player) warmDuration(path string) {
	if _, ok := p.durCache.Load(path); ok {
		return
	}
	d2, err := audio.OpenDecoder(path)
	if err == nil {
		n := d2.LengthFrames()
		d2.Close()
		if n > 0 {
			p.durCache.Store(path, n)
			return
		}
	}
	// formato fora do miniaudio: duração via ffprobe
	if n := audio.ProbeFrames(path); n > 0 {
		p.durCache.Store(path, n)
	}
}

// durationFrames retorna os frames totais cacheados da faixa (0 = ainda
// desconhecido; a UI preenche quando warmDuration terminar).
func (p *Player) durationFrames(path string) uint64 {
	if v, ok := p.durCache.Load(path); ok {
		return v.(uint64)
	}
	return 0
}

// duration converte frames em time.Duration usando a sample rate informada.
func (p *Player) duration(path string, rate uint32) time.Duration {
	frames := p.durationFrames(path)
	if frames == 0 || rate == 0 {
		return 0
	}
	return time.Duration(frames) * time.Second / time.Duration(rate)
}

// speedResampler reamostra PCM por interpolação linear com fase
// contínua entre chunks: pos é a posição de leitura (em frames de
// entrada) dentro do chunk corrente.
type speedResampler struct{ pos float64 }

// process devolve o PCM reamostrado (speedx frames de saída por frame
// de entrada). speed == 1 devolve a entrada sem cópia.
func (r *speedResampler) process(in []float32, channels int, speed float64) []float32 {
	nIn := len(in) / channels
	if nIn < 2 || speed == 1 {
		r.pos = 0 // sem resample: realinha a fase p/ quando voltar != 1
		return in
	}
	step := 1.0 / speed
	out := make([]float32, 0, int(float64(nIn)*speed)*channels+channels)
	for r.pos < float64(nIn)-1 {
		i := int(r.pos)
		f := float32(r.pos - float64(i))
		i1 := i + 1
		if i1 >= nIn {
			i1 = nIn - 1
		}
		for c := 0; c < channels; c++ {
			a := in[i*channels+c]
			b := in[i1*channels+c]
			out = append(out, a+(b-a)*f)
		}
		r.pos += step
	}
	r.pos -= float64(nIn) - 1
	if r.pos < 0 {
		r.pos = 0
	}
	return out
}

// decodeLoop decodifica a faixa, aplica EQ/preamp, alimenta analisador e ring buffer.
func (p *Player) decodeLoop(dec pcmDecoder, rate, channels uint32, stop <-chan struct{}, path string, live bool) {
	chBuf := make([]float32, decodeChunkFrames*channels)
	eq := p.eq.Load().(*eqState)
	preamp := p.Preamp()
	shufCounted := false
	var rs speedResampler
	var rsBase uint64 // decoded esperado no início do chunk (seek reseta)
	// correlação L/R acumulada p/ detectar faixa essencialmente mono
	var cN, cSl, cSr, cSll, cSrr, cSlr float64
	for {
		select {
		case <-p.done:
			return
		case <-stop:
			return
		default:
		}
		if !p.playing.Load() {
			time.Sleep(20 * time.Millisecond)
			continue
		}
		frames := dec.ReadPCM(chBuf, decodeChunkFrames)
		if frames == 0 {
			if live {
				// stream caiu/encerrou: para sem avançar a playlist
				p.emit(Event{Kind: "error", Err: errors.New("stream encerrado"), Index: -1})
				return
			}
			p.emit(Event{Kind: "eof", Index: p.index})
			p.autoAdvance()
			return
		}
		// seek/troca externa de decoded zera a fase do resampler
		if d := p.decoded.Load(); d != rsBase {
			rs.pos = 0
			rsBase = d
		}
		samples := int(frames) * int(channels)
		chunk := chBuf[:samples]
		if channels == 2 {
			for i := 0; i+1 < samples; i += 2 {
				l, r := float64(chunk[i]), float64(chunk[i+1])
				if l*l+r*r < 1e-6 { // ignora silêncio (não infla correlação)
					continue
				}
				cN++
				cSl += l
				cSr += r
				cSll += l * l
				cSrr += r * r
				cSlr += l * r
			}
			if cN > 4096 {
				num := cSlr - cSl*cSr/cN
				den := math.Sqrt((cSll - cSl*cSl/cN) * (cSrr - cSr*cSr/cN))
				p.dualMono.Store(den > 0 && num/den > 0.95)
			}
		}
		// EQ + preamp (recarrega estado a cada chunk p/ sliders ao vivo)
		if eq2, ok := p.eq.Load().(*eqState); ok && eq2 != eq {
			eq = eq2
		}
		preamp = p.Preamp()
		if channels == 2 {
			for i := 0; i < samples; i += 2 {
				l := float64(chunk[i])
				r := float64(chunk[i+1])
				for b := 0; b < 10; b++ {
					l = eq.filters[b][0].process(l)
					r = eq.filters[b][1].process(r)
				}
				chunk[i] = float32(l * float64(preamp))
				chunk[i+1] = float32(r * float64(preamp))
			}
		} else {
			for i := 0; i < samples; i++ {
				l := float64(chunk[i])
				for b := 0; b < 10; b++ {
					l = eq.filters[b][0].process(l)
				}
				chunk[i] = float32(l * float64(preamp))
			}
		}
		// enfileira p/ o analisador: o FFT roda quando este trecho
		// realmente tocar (playedFrames), não ~2s antes (buffer).
		cp := make([]float32, samples)
		copy(cp, chunk)
		p.aqMu.Lock()
		p.analyzeQ = append(p.analyzeQ, pcmChunk{
			start: p.decoded.Load(), pcm: cp}) // decoded = início do chunk
		p.aqMu.Unlock()
		// resample p/ velocidade de reprodução (fase contínua entre chunks)
		sp := p.Speed()
		if sp <= 0 {
			sp = 1
		}
		out := rs.process(chunk, int(channels), sp)
		// escreve no ring buffer (parcial + espera)
		written := 0
		for written < len(out) {
			n := p.rb.Write(out[written:])
			if n == 0 {
				time.Sleep(2 * time.Millisecond)
				continue
			}
			written += n
		}
		p.decoded.Add(uint64(frames))
		rsBase += uint64(frames)
		// >=15s reproduzidos: conta 1 no shuffle da faixa (uma vez por play)
		if !shufCounted && channels > 0 {
			sp := p.Speed()
			if sp <= 0 {
				sp = 1
			}
			availIn := uint64(float64(p.rb.Available()) / float64(channels) / sp)
			played := p.decoded.Load() - availIn
			if float64(played)/float64(rate) >= 15 {
				shufCounted = true
				p.mu.Lock()
				if p.lib != nil && p.index >= 0 && p.index < len(p.tracks) && p.tracks[p.index] == path {
					p.lib.addShuffle(path)
					p.lib.flush()
				}
				p.mu.Unlock()
			}
		}
	}
}

// autoAdvance decide o que fazer ao fim da faixa: próxima faixa, wrap
// com repeat, ou volta ao início pausado.
func (p *Player) autoAdvance() {
	p.mu.Lock()
	if p.shuffle.Load() && p.shufRemain != nil {
		p.mu.Unlock()
		p.Next()
		return
	}
	if p.qpos >= 0 && len(p.queue) > 0 {
		hasNext := p.qpos+1 < len(p.queue)
		rep := p.repeat.Load()
		p.mu.Unlock()
		switch {
		case hasNext:
			p.Next()
		case rep && len(p.queue) > 1:
			p.playQueueAt(0)
		default:
			_ = p.SeekFrame(0)
			p.Pause()
		}
		return
	}
	n := len(p.tracks)
	hasNext := p.index+1 < n
	rep := p.repeat.Load()
	p.mu.Unlock()
	switch {
	case hasNext:
		p.Next()
	case rep && n > 1:
		_ = p.PlayIndex(0)
	default:
		_ = p.SeekFrame(0)
		p.Pause()
	}
}

// analyzeLoop alimenta o analisador de FFT na posição real de reprodução.
func (p *Player) analyzeLoop() {
	tick := time.NewTicker(8 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-p.done:
			return
		case <-tick.C:
			p.pumpAnalyzer()
		}
	}
}

// pumpAnalyzer consome da fila os chunks cuja faixa já foi reproduzida.
func (p *Player) pumpAnalyzer() {
	p.mu.Lock()
	dec := p.dec
	p.mu.Unlock()
	if dec == nil || !p.playing.Load() || p.rb.Available() == 0 {
		// nada tocando (ou buffer vazio): alimenta silêncio p/ o espectro
		// descer à base — cobre também playing travado em true após stop
		p.idleN++
		if p.idleN == 1 {
			p.waveMu.Lock()
			p.wave = p.wave[:0]
			p.waveMu.Unlock()
		}
		if p.idleN%4 == 0 {
			p.feedAnalyzer(zeroPCM[:], 2, 44100)
		}
		return
	}
	p.idleN = 0
	rate := dec.SampleRate()
	ch := int(dec.Channels())
	if ch <= 0 {
		ch = 2
	}
	played := p.playedFrames(rate, uint32(ch))

	p.aqMu.Lock()
	var ready []pcmChunk
	for len(p.analyzeQ) > 0 {
		c := p.analyzeQ[0]
		frames := uint64(len(c.pcm) / ch)
		if c.start+frames > played {
			break
		}
		ready = append(ready, c)
		p.analyzeQ = p.analyzeQ[1:]
	}
	p.aqMu.Unlock()
	for _, c := range ready {
		p.feedAnalyzer(c.pcm, ch, rate)
	}
}

// zeroPCM é um bloco mudo usado p/ decair o espectro quando nada toca.
var zeroPCM [8192]float32

// feedAnalyzer roda o FFT em sub-blocos (~23ms) para resposta fluida.
func (p *Player) feedAnalyzer(pcm []float32, channels int, rate uint32) {
	// guarda amostras mono p/ o osciloscópio (janela de ~93ms)
	mono := make([]float32, 0, len(pcm)/channels)
	for i := 0; i+channels <= len(pcm); i += channels {
		if channels == 2 {
			mono = append(mono, (pcm[i]+pcm[i+1])*0.5)
		} else {
			mono = append(mono, pcm[i])
		}
	}
	p.waveMu.Lock()
	p.wave = append(p.wave, mono...)
	if len(p.wave) > 8192 {
		p.wave = append([]float32(nil), p.wave[len(p.wave)-8192:]...)
	}
	p.waveMu.Unlock()
	sub := len(pcm) / 4
	if sub < 1 {
		sub = len(pcm)
	}
	for s := 0; s < len(pcm); s += sub {
		end := s + sub
		if end > len(pcm) {
			end = len(pcm)
		}
		bands := p.analyzer.Feed(pcm[s:end], channels, rate)
		p.lastBands.Store(bands)
	}
}

// clearAnalyzeQ descarta PCM enfileirado (seek/troca de faixa/parada).
func (p *Player) clearAnalyzeQ() {
	p.aqMu.Lock()
	p.analyzeQ = p.analyzeQ[:0]
	p.aqMu.Unlock()
}

// playedFrames estima frames já tocados = decodificados - buffer restante.
func (p *Player) playedFrames(rate, channels uint32) uint64 {
	dec := p.decoded.Load()
	avail := p.rb.Available()
	ch := uint64(channels)
	if ch == 0 {
		ch = 2
	}
	// rb guarda frames de SAÍDA (pós-resample): converte p/ frames de
	// entrada dividindo pela velocidade antes de descontar do decoded
	sp := p.Speed()
	if sp <= 0 {
		sp = 1
	}
	buffered := uint64(float64(avail) / float64(ch) / sp)
	if dec > buffered {
		return dec - buffered
	}
	return 0
}

// PositionFrames retorna posição aproximada em frames.
func (p *Player) PositionFrames() uint64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dec == nil {
		return 0
	}
	return p.playedFrames(p.dec.SampleRate(), p.dec.Channels())
}

// SeekFrame posiciona em frame de PCM.
func (p *Player) SeekFrame(frame int64) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dec == nil {
		return errors.New("player: nada tocando")
	}
	if !p.dec.SeekFrame(frame) {
		return errors.New("player: seek falhou")
	}
	p.rb.Clear()
	p.clearAnalyzeQ()
	p.decoded.Store(uint64(frame))
	return nil
}

// Wave retorna as últimas amostras mono reproduzidas (osciloscópio).
func (p *Player) Wave() []float32 {
	p.waveMu.Lock()
	defer p.waveMu.Unlock()
	return append([]float32(nil), p.wave...)
}

// Spectrum retorna o último espectro calculado.
func (p *Player) Spectrum() [spectrum.Bands]float32 {
	if v, ok := p.lastBands.Load().([spectrum.Bands]float32); ok {
		return v
	}
	return [spectrum.Bands]float32{}
}

// Duration retorna duração da faixa atual.
func (p *Player) Duration() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dec == nil || p.index < 0 || p.index >= len(p.tracks) {
		return 0
	}
	return p.duration(p.tracks[p.index], p.dec.SampleRate())
}

// Position retorna posição atual (aprox., baseada em frames escritos no buffer
// menos o buffer restante — estimativa simples por pos de decode).
func (p *Player) Position() time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dec == nil {
		return 0
	}
	return time.Duration(p.playedFrames(p.dec.SampleRate(), p.dec.Channels())) * time.Second / time.Duration(p.dec.SampleRate())
}

// Stats retorna (frames decodificados, frames no buffer, frames tocados).
func (p *Player) Stats() (decoded, buffered, played uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dec == nil {
		return 0, 0, 0
	}
	ch := p.dec.Channels()
	if ch == 0 {
		ch = 2
	}
	return p.decoded.Load(), p.rb.Available() / uint64(ch), p.playedFrames(p.dec.SampleRate(), ch)
}

// Close libera recursos.
func (p *Player) Close() {
	close(p.done)
	p.saveResume() // antes do lock; decoder ainda vivo
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closeTrackLocked()
	p.rb.Destroy()
	if p.lib != nil {
		p.lib.flush()
	}
	p.saveTags()
}
