package audio

import (
	"bufio"
	"image"
	"io"
	"os/exec"
	"sync"
	"time"
)

// VideoPreview decodifica o vídeo de um stream ao vivo (IPTV) via ffmpeg:
// saída rawvideo RGBA em pipe, amostrada a ~15 fps. O consumidor busca o
// frame mais recente com Frame() — frames intermediários são descartados.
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

// OpenVideoPreview inicia o ffmpeg para url. O processo pode demorar a
// entregar o primeiro frame (conexão + keyframe); Frame() devolve nil
// até lá.
func OpenVideoPreview(url string) (*VideoPreview, error) {
	cmd := exec.Command(ffmpegBin(),
		"-hide_banner", "-loglevel", "error",
		"-reconnect", "1", "-reconnect_streamed", "1", "-reconnect_delay_max", "5",
		"-i", url,
		"-vf", "scale=320:180",
		"-f", "rawvideo", "-pix_fmt", "rgba",
		"pipe:1")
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

// readLoop consome frames rawvideo do pipe; guarda só ~1 a cada 66 ms.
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
		if now.Sub(last) < 66*time.Millisecond {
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
