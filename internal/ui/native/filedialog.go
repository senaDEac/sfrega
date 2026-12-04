package native

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// pickAudioFiles abre o diálogo nativo de arquivos do sistema e retorna
// os caminhos selecionados filtrados por extensão de áudio.
// Retorna nil se o usuário cancelar ou a plataforma não suportar.
func pickAudioFiles() []string {
	var out []byte
	var err error
	switch runtime.GOOS {
	case "linux":
		out, err = pickLinux()
	case "windows":
		out, err = pickWindows()
	case "darwin":
		out, err = pickDarwin()
	default:
		return nil
	}
	if err != nil {
		return nil
	}
	var res []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if audioExts[strings.ToLower(filepath.Ext(line))] {
			res = append(res, line)
		}
	}
	return res
}

var audioExts = map[string]bool{
	".mp3": true, ".wav": true, ".flac": true, ".ogg": true, ".m4a": true,
	".aac": true, ".wma": true, ".opus": true, ".aiff": true, ".ape": true,
	// vídeo: toca a faixa de áudio via ffmpeg (imagem fica p/ fase 2)
	".mp4": true, ".mkv": true, ".avi": true, ".mov": true, ".webm": true,
	".ts": true, ".m4v": true, ".wmv": true, ".flv": true, ".mpg": true,
	".mpeg": true, ".3gp": true, ".vob": true, ".ogv": true, ".divx": true,
}

// pickAudioDir abre o diálogo nativo de seleção de pasta e retorna o
// caminho escolhido ("" se cancelado). O último diretório escolhido fica
// persistido e vira o diretório inicial da próxima abertura.
func pickAudioDir() string {
	start := loadLastDir()
	var out []byte
	var err error
	switch runtime.GOOS {
	case "linux":
		out, err = pickDirLinux(start)
	case "windows":
		out, err = pickDirWindows(start)
	case "darwin":
		out, err = pickDirDarwin()
	default:
		return ""
	}
	if err != nil {
		return ""
	}
	dir := strings.TrimSpace(string(out))
	if dir != "" {
		saveLastDir(dir)
	}
	return dir
}

// lastDirPath é o arquivo que guarda o último diretório do "add dir".
func lastDirPath() string { return configPath("lastdir.txt") }

func loadLastDir() string {
	b, err := os.ReadFile(lastDirPath())
	if err != nil {
		return ""
	}
	d := strings.TrimSpace(string(b))
	if st, err := os.Stat(d); err != nil || !st.IsDir() {
		return ""
	}
	return d
}

func saveLastDir(dir string) {
	p := lastDirPath()
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, []byte(dir+"\n"), 0o644)
}

func pickDirLinux(start string) ([]byte, error) {
	if start == "" {
		start = "."
	}
	if _, err := exec.LookPath("kdialog"); err == nil {
		return exec.Command("kdialog", "--getexistingdirectory", start).Output()
	}
	if _, err := exec.LookPath("zenity"); err == nil {
		return exec.Command("zenity", "--file-selection", "--directory", start).Output()
	}
	return nil, exec.ErrNotFound
}

func pickDirWindows(start string) ([]byte, error) {
	ps := `Add-Type -AssemblyName System.Windows.Forms;` +
		`$d=New-Object System.Windows.Forms.FolderBrowserDialog;` +
		`$d.SelectedPath='` + strings.ReplaceAll(start, "'", "''") + `';` +
		`if($d.ShowDialog() -eq 'OK'){$d.SelectedPath}`
	return exec.Command("powershell", "-NoProfile", "-Command", ps).Output()
}

func pickDirDarwin() ([]byte, error) {
	return exec.Command("osascript", "-e",
		`POSIX path of (choose folder with prompt "sfrega")`).Output()
}

// audioFilesInDir lista recursivamente os arquivos de áudio sob root.
func audioFilesInDir(root string) []string {
	var res []string
	filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() && audioExts[strings.ToLower(filepath.Ext(p))] {
			res = append(res, p)
		}
		return nil
	})
	return res
}

// pickM3UFiles abre o diálogo nativo filtrado p/ playlists (.m3u/.pls/.txt).
func pickM3UFiles() []string {
	var out []byte
	var err error
	switch runtime.GOOS {
	case "linux":
		out, err = pickLinuxM3U()
	case "windows":
		out, err = pickWindowsM3U()
	case "darwin":
		out, err = pickDarwinM3U()
	default:
		return nil
	}
	if err != nil {
		return nil
	}
	var res []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			res = append(res, line)
		}
	}
	return res
}

func pickLinuxM3U() ([]byte, error) {
	if _, err := exec.LookPath("kdialog"); err == nil {
		filter := "Playlist (*.m3u *.pls *.txt)|*.m3u *.pls *.txt"
		return exec.Command("kdialog", "--getopenfilename", ".",
			filter, "--multiple", "--separate-output").Output()
	}
	if _, err := exec.LookPath("zenity"); err == nil {
		filter := "Playlist|*.m3u *.pls *.txt"
		return exec.Command("zenity", "--file-selection", "--multiple",
			"--separator=\n", "--file-filter", filter).Output()
	}
	return nil, exec.ErrNotFound
}

func pickWindowsM3U() ([]byte, error) {
	ps := `Add-Type -AssemblyName System.Windows.Forms;` +
		`$d=New-Object System.Windows.Forms.OpenFileDialog;` +
		`$d.Multiselect=$true;` +
		`$d.Filter='Playlist|*.m3u;*.pls;*.txt';` +
		`if($d.ShowDialog() -eq 'OK'){$d.FileNames -join [string][char]10}`
	return exec.Command("powershell", "-NoProfile", "-Command", ps).Output()
}

func pickDarwinM3U() ([]byte, error) {
	return exec.Command("osascript", "-e",
		`set fs to choose file with prompt "sfrega" with multiple selections allowed`,
		"-e", `set out to ""`,
		"-e", `repeat with f in fs`,
		"-e", `set out to out & POSIX path of f & linefeed`,
		"-e", `end repeat`,
		"-e", `return out`).Output()
}

// pickLinux tenta kdialog e depois zenity (zenity 4.x depende do portal
// xdg e pode falhar silenciosamente em algumas sessões).
func pickLinux() ([]byte, error) {
	exts := "*.mp3 *.wav *.flac *.ogg *.m4a *.aac *.wma *.opus *.aiff *.ape"
	if _, err := exec.LookPath("kdialog"); err == nil {
		filter := "Audio (" + exts + ")|" + exts
		return exec.Command("kdialog", "--getopenfilename", ".",
			filter, "--multiple", "--separate-output").Output()
	}
	if _, err := exec.LookPath("zenity"); err == nil {
		filter := "Audio|" + exts
		return exec.Command("zenity", "--file-selection", "--multiple",
			"--separator=\n", "--file-filter", filter).Output()
	}
	return nil, exec.ErrNotFound
}

// pickWindows usa OpenFileDialog via PowerShell.
func pickWindows() ([]byte, error) {
	ps := `Add-Type -AssemblyName System.Windows.Forms;` +
		`$d=New-Object System.Windows.Forms.OpenFileDialog;` +
		`$d.Multiselect=$true;` +
		`$d.Filter='Audio|*.mp3;*.wav;*.flac;*.ogg;*.m4a;*.aac;*.wma;*.opus;*.aiff;*.ape';` +
		`if($d.ShowDialog() -eq 'OK'){$d.FileNames -join [string][char]10}`
	return exec.Command("powershell", "-NoProfile", "-Command", ps).Output()
}

// pickDarwin usa o comando choose file do AppleScript.
func pickDarwin() ([]byte, error) {
	return exec.Command("osascript", "-e",
		`set fs to choose file with prompt "sfrega" with multiple selections allowed`,
		"-e", `set out to ""`,
		"-e", `repeat with f in fs`,
		"-e", `set out to out & POSIX path of f & linefeed`,
		"-e", `end repeat`,
		"-e", `return out`).Output()
}
