//go:build unix

package main

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

var instanceLock *os.File

// singleInstance trava ~/.local/share/sfrega/sfrega.lock.
// Retorna false se já houver outra instância rodando.
func singleInstance() bool {
	home, err := os.UserHomeDir()
	if err != nil {
		return true
	}
	dir := filepath.Join(home, ".local", "share", "sfrega")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return true
	}
	f, err := os.OpenFile(filepath.Join(dir, "sfrega.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return true
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		return false
	}
	instanceLock = f // mantém o fd aberto enquanto o processo vive
	return true
}
