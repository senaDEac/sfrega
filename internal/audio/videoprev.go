package audio

import (
	"bufio"
	"image"
	"io"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"time"
)

// VideoPreview decodifica o vídeo de um stream ao vivo (IPTV) via ffmpeg:
// saída rawvideo RGBA em pipe, guardando o frame mais recente (~30 fps).
// O consumidor busca o frame atual com Frame() — frames já substituídos
// são descartados.
// Requer ffmpeg no PATH; usa as mesmas flags de reconexão do StreamDecoder.
type VideoPreview struct {
	cmd  *exec.Cmd
	done chan struct{}
	once sync.Once

	mu    sync.Mutex
	frame *image.RGBA // último frame (prevW×prevH)
	seq   uint64
}

const (
	prevW = 320
	prevH = 180
)

// vaapiOK indica se há GPU VA-API utilizável (só desktop Linux; o ffmpeg
// do Android não é compilado com libva).
func vaapiOK() bool {
	if runtime.GOOS == "android" {
		return false
	}
	_, err := os.Stat("/dev/dri/renderD128")
	return err == nil
}

// OpenVideoPreview inicia o ffmpeg para url. O processo pode demorar a
// entregar o primeiro frame (conexão + keyframe); Frame() devolve nil
// até lá. No desktop tenta decode VA-API (GPU) com fallback p/ software.
func OpenVideoPreview(url string) (*VideoPreview, error) {
	args := []string{
		"-hide_banner", "-loglevel", "error",
		"-reconnect", "1", "-reconnect_streamed", "1", "-reconnect_delay_max", "5",
	}
	vf := "scale=320:180"
	if vaapiOK() {
		args = append(args,
			"-hwaccel", "vaapi", "-hwaccel_device", "/dev/dri/renderD128",
			"-hwaccel_output_format", "vaapi")
		// frames saem da GPU p/ memória só no tamanho final — decode
		// inteiro roda no hardware
		vf = "hwdownload,format=nv12,scale=320:180,format=rgba"
	} else {
		// decode em baixa resolução: a caixa é ~176px, decodificar
		// 1080p inteiro só trava o pipeline (opção do decoder → antes do -i)
		args = append(args, "-lowres", "2")
	}
	args = append(args,
		"-i", url,
		// sem áudio/legendas — só o vídeo interessa aqui
		"-an", "-sn", "-dn",
		"-vf", vf,
		"-f", "rawvideo", "-pix_fmt", "rgba",
		"pipe:1")
	cmd := exec.Command(ffmpegBin(), args...)
	cmd.Env = ffmpegCmdEnv()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go func() { _ = cmd.Wait() }() // colhe o processo p/ não virar zumbi
	v := &VideoPreview{cmd: cmd, done: make(chan struct{})}
	go v.readLoop(bufio.NewReaderSize(stdout, 1<<20))
	return v, nil
}

// Frame devolve o frame mais recente e o seq do mesmo — nil enquanto o
// stream não entrega vídeo.
func (v *VideoPreview) Frame() (*image.RGBA, uint64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.frame, v.seq
}

// Close encerra o ffmpeg e a goroutine de leitura.
func (v *VideoPreview) Close() {
	v.once.Do(func() {
		_ = v.cmd.Process.Kill()
		<-v.done
	})
}

// readLoop consome frames rawvideo do pipe; guarda ~1 a cada 33 ms
// (a janela repinta a 30fps — guardar todos só geraria lixo).
func (v *VideoPreview) readLoop(r *bufio.Reader) {
	defer close(v.done)
	size := prevW * prevH * 4
	scratch := make([]byte, size)
	last := time.Now()
	for {
		if _, err := io.ReadFull(r, scratch); err != nil {
			return
		}
		now := time.Now()
		if now.Sub(last) < 33*time.Millisecond {
			continue
		}
		last = now
		img := image.NewRGBA(image.Rect(0, 0, prevW, prevH))
		copy(img.Pix, scratch)
		v.mu.Lock()
		v.frame = img
		v.seq++
		v.mu.Unlock()
	}
}
