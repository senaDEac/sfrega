package audio

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"
)

// FFmpegDecoder decodifica QUALQUER formato que o ffmpeg suporte (áudio
// e o áudio de containers de vídeo) via pipe PCM — o mesmo contrato do
// Decoder/StreamDecoder: float32 estéreo intercalado a 44100 Hz.
//
// O binário é resolvido por ffmpegPath(): SFREGA_FFMPEG → bundlado ao
// lado do executável → PATH.
type FFmpegDecoder struct {
	mu     sync.Mutex
	cmd    *exec.Cmd
	r      *bufio.Reader
	path   string
	length uint64 // frames @44100 (0 = desconhecido)
}

const ffRate = 44100

// ffTool resolve o caminho de uma ferramenta ffmpeg (ffmpeg/ffprobe):
// env SFREGA_FFMPEG(SFREGA_FFPROBE) → ffmpeg/<goos>-<goarch>/ ao lado do
// executável → bin/ → PATH.
func ffTool(env, name string) string {
	if p := os.Getenv(env); p != "" {
		return p
	}
	dir := ""
	if exe, err := os.Executable(); err == nil {
		dir = filepath.Dir(exe)
	}
	return ffToolIn(dir, name)
}

// ffToolIn resolve name procurando em dir (layouts bundlados) e no PATH.
func ffToolIn(dir, name string) string {
	exeName := name
	if runtime.GOOS == "windows" {
		exeName += ".exe"
	}
	if dir != "" {
		target := runtime.GOOS + "-" + runtime.GOARCH
		cands := []string{
			filepath.Join(dir, exeName),
			filepath.Join(dir, "bin", exeName),
			filepath.Join(dir, "ffmpeg", target, exeName),
			filepath.Join(dir, "dist", "ffmpeg", target, exeName),
			filepath.Join(dir, "..", "lib", "sfrega", "ffmpeg", target, exeName),
		}
		for _, c := range cands {
			if st, err := os.Stat(c); err == nil && !st.IsDir() {
				return c
			}
		}
	}
	// Android: o binário vai embarcado como lib nativa (nativeLibraryDir
	// é o único lugar onde o SELinux permite exec) — a GioActivity grava
	// o path completo em <dataDir>/ffmpeg.dir.
	if runtime.GOOS == "android" && name == "ffmpeg" {
		if home, err := os.UserHomeDir(); err == nil {
			if b, err := os.ReadFile(filepath.Join(home, "ffmpeg.dir")); err == nil {
				if p := strings.TrimSpace(string(b)); p != "" {
					if st, err := os.Stat(p); err == nil && !st.IsDir() {
						return p
					}
				}
			}
		}
	}
	if p, err := exec.LookPath(exeName); err == nil {
		return p
	}
	return ""
}

// ffmpegCmdEnv devolve o env extra p/ o processo ffmpeg (Android:
// libc++_shared.so fica ao lado do binário no filesDir).
func ffmpegCmdEnv() []string {
	if runtime.GOOS != "android" {
		return nil
	}
	bin := ffmpegBin()
	if bin == "" {
		return nil
	}
	dir := filepath.Dir(bin)
	env := append(os.Environ(), "LD_LIBRARY_PATH="+dir)
	if home, err := os.UserHomeDir(); err == nil {
		env = append(env, "SSL_CERT_FILE="+filepath.Join(home, "cacerts.pem"))
	}
	return env
}

func ffmpegBin() string { return ffTool("SFREGA_FFMPEG", "ffmpeg") }
func ffprobeBin() string {
	return ffTool("SFREGA_FFPROBE", "ffprobe")
}

// FFmpegAvailable indica se há ffmpeg utilizável (bundlado ou PATH).
func FFmpegAvailable() bool { return ffmpegBin() != "" }

// probeDurationSeconds devolve a duração do arquivo via ffprobe
// (0 = desconhecido). Cache por path — ffprobe é caro (~50-100ms).
var durCache sync.Map // path -> float64 seconds

func probeDurationSeconds(path string) float64 {
	if v, ok := durCache.Load(path); ok {
		return v.(float64)
	}
	fp := ffprobeBin()
	if fp == "" {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, fp,
		"-v", "quiet", "-show_entries", "format=duration",
		"-of", "csv=p=0", path).Output()
	if err != nil {
		return 0
	}
	d, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil || d <= 0 {
		return 0
	}
	durCache.Store(path, d)
	return d
}

// ProbeFrames devolve a duração da faixa em frames @44100 via ffprobe
// (0 = desconhecido) — usado p/ fallback de duração de formatos que o
// miniaudio não abre.
func ProbeFrames(path string) uint64 {
	d := probeDurationSeconds(path)
	if d <= 0 {
		return 0
	}
	return uint64(d * ffRate)
}

// OpenFFmpeg abre path para decodificação via ffmpeg.
func OpenFFmpeg(path string) (*FFmpegDecoder, error) {
	bin := ffmpegBin()
	if bin == "" {
		return nil, errors.New("audio: ffmpeg não encontrado")
	}
	d := &FFmpegDecoder{path: path}
	if sec := probeDurationSeconds(path); sec > 0 {
		d.length = uint64(sec * ffRate)
	}
	if err := d.start(0); err != nil {
		return nil, err
	}
	return d, nil
}

// start (re)inicia o ffmpeg em offsetSec — usado no SeekFrame.
func (d *FFmpegDecoder) start(offsetSec float64) error {
	d.kill()
	args := []string{
		"-hide_banner", "-loglevel", "error", "-nostdin",
	}
	if offsetSec > 0.001 {
		args = append(args, "-ss", strconv.FormatFloat(offsetSec, 'f', 3, 64))
	}
	args = append(args,
		"-i", d.path,
		"-vn", "-map", "0:a:0",
		"-f", "f32le", "-acodec", "pcm_f32le",
		"-ar", strconv.Itoa(ffRate), "-ac", "2",
		"pipe:1")
	cmd := exec.Command(ffmpegBin(), args...)
	cmd.Env = ffmpegCmdEnv()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("audio: ffmpeg falhou em %s: %w", d.path, err)
	}
	d.cmd = cmd
	d.r = bufio.NewReaderSize(stdout, 1<<16)
	go func() {
		_ = cmd.Wait()
	}()
	return nil
}

func (d *FFmpegDecoder) kill() {
	if d.cmd != nil && d.cmd.Process != nil {
		_ = d.cmd.Process.Kill()
		_ = d.cmd.Wait()
	}
	d.cmd, d.r = nil, nil
}

// ReadPCM lê até frames frames estéreo p/ buf (mesmo formato do StreamDecoder).
func (d *FFmpegDecoder) ReadPCM(buf []float32, frames uint64) uint64 {
	if len(buf) == 0 || frames == 0 {
		return 0
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.r == nil {
		return 0
	}
	need := int(frames) * 2 * 4
	if need > len(buf)*4 {
		need = len(buf) * 4
	}
	raw := unsafe.Slice((*byte)(unsafe.Pointer(&buf[0])), need)
	n, err := io.ReadFull(d.r, raw)
	if n == 0 {
		return 0
	}
	got := uint64(n/4) / 2
	if err != nil && got == 0 {
		return 0
	}
	return got
}

func (d *FFmpegDecoder) SampleRate() uint32  { return ffRate }
func (d *FFmpegDecoder) Channels() uint32    { return 2 }
func (d *FFmpegDecoder) LengthFrames() uint64 { return d.length }
func (d *FFmpegDecoder) Path() string        { return d.path }

// SeekFrame reinicia o ffmpeg em frame/44100 segundos.
func (d *FFmpegDecoder) SeekFrame(frame int64) bool {
	if frame < 0 {
		frame = 0
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.path == "" {
		return false
	}
	sec := float64(frame) / ffRate
	if d.length > 0 && sec*ffRate >= float64(d.length) {
		sec = float64(d.length) / ffRate * 0.999
	}
	return d.start(sec) == nil
}

// Close mata o processo ffmpeg.
func (d *FFmpegDecoder) Close() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.kill()
}


