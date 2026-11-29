package audio

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestFFToolInBundled(t *testing.T) {
	target := runtime.GOOS + "-" + runtime.GOARCH
	dir := t.TempDir()
	// layout dist/ffmpeg/<target>/ffmpeg
	sub := filepath.Join(dir, "dist", "ffmpeg", target)
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(sub, "ffmpeg")
	if runtime.GOOS == "windows" {
		fake += ".exe"
	}
	if err := os.WriteFile(fake, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := ffToolIn(dir, "ffmpeg"); got != fake {
		t.Fatalf("ffToolIn = %q, want %q", got, fake)
	}
}
