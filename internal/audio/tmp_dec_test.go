package audio

import (
	"fmt"
	"testing"
)

func TestTmpDecode(t *testing.T) {
	path := "/home/sena/Músicas/musicas/Dance/Aqua - Barbie girl (Extended).mp3"
	d, err := OpenDecoder(path)
	if err != nil {
		t.Log("miniaudio falhou:", err)
		d2, err2 := OpenFFmpeg(path)
		if err2 != nil {
			t.Fatal("ffmpeg também falhou:", err2)
		}
		defer d2.Close()
		buf := make([]float32, 4096*2)
		n := d2.ReadPCM(buf, 4096)
		fmt.Println("ffmpeg ReadPCM:", n, "rate", d2.SampleRate(), "ch", d2.Channels(), "len", d2.LengthFrames())
		return
	}
	defer d.Close()
	buf := make([]float32, 4096*2)
	n := d.ReadPCM(buf, 4096)
	fmt.Println("miniaudio ReadPCM:", n, "rate", d.SampleRate(), "ch", d.Channels(), "len", d.LengthFrames())
}
