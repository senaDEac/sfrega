#!/usr/bin/env bash
# Baixa binários estáticos do ffmpeg/ffprobe por plataforma para
# dist/ffmpeg/<goos>-<goarch>/. Uso: fetch-ffmpeg.sh [alvo ...]
# Alvos: linux-amd64 linux-arm64 linux-armhf windows-amd64 darwin-amd64 darwin-arm64
# Sem argumentos baixa todos.
set -euo pipefail
cd "$(dirname "$0")/.."
OUT=dist/ffmpeg
mkdir -p "$OUT"

need() { command -v "$1" >/dev/null || { echo "falta: $1" >&2; exit 1; }; }
need curl; need tar

fetch() { # target url dir-in-archive tool...
	local t="$1" url="$2" sub="$3"; shift 3
	local d="$OUT/$t" tmp
	tmp=$(mktemp -d)
	curl -fL --retry 3 -o "$tmp/pkg" "$url"
	case "$url" in
		*.zip) (cd "$tmp" && unzip -oq pkg) ;;
		*)     tar -xf "$tmp/pkg" -C "$tmp" ;;
	esac
	mkdir -p "$d"
	for tool in "$@"; do
		local src
		src=$(find "$tmp" -type f -name "$tool" | head -1)
		[ -n "$src" ] || { echo "ERRO: $tool não achado em $url" >&2; rm -rf "$tmp"; exit 1; }
		cp "$src" "$d/"
		chmod +x "$d/$tool"
	done
	rm -rf "$tmp"
	echo "OK $t"
}

all() {
	# linux x86_64 — BtbN (johnvansickle crasha no getaddrinfo estático)
	fetch linux-amd64 \
		"https://github.com/BtbN/FFmpeg-Builds/releases/download/latest/ffmpeg-master-latest-linux64-gpl.tar.xz" \
		"ffmpeg-master-latest-linux64-gpl/bin" ffmpeg ffprobe
	# linux aarch64
	fetch linux-arm64 \
		"https://johnvansickle.com/ffmpeg/releases/ffmpeg-release-arm64-static.tar.xz" \
		"" ffmpeg ffprobe
	# linux armhf (armv7)
	fetch linux-armhf \
		"https://johnvansickle.com/ffmpeg/releases/ffmpeg-release-armhf-static.tar.xz" \
		"" ffmpeg ffprobe
	# windows x86_64 — gyan.dev essentials
	fetch windows-amd64 \
		"https://www.gyan.dev/ffmpeg/builds/ffmpeg-release-essentials.zip" \
		"" ffmpeg.exe ffprobe.exe
	# macOS x86_64 — evermeet.cx (ffmpeg e ffprobe em zips separados)
	fetch darwin-amd64 \
		"https://evermeet.cx/ffmpeg/getrelease/zip" "" ffmpeg
	fetch darwin-amd64 \
		"https://evermeet.cx/ffmpeg/getrelease/ffprobe/zip" "" ffprobe
	# macOS arm64 — martin-riedl.de
	fetch darwin-arm64 \
		"https://ffmpeg.martin-riedl.de/redirect/latest/macos/arm64/release/ffmpeg.zip" \
		"" ffmpeg ffprobe
}

if [ $# -eq 0 ]; then all; else
	for t in "$@"; do
		case "$t" in
			linux-amd64) fetch linux-amd64 "https://github.com/BtbN/FFmpeg-Builds/releases/download/latest/ffmpeg-master-latest-linux64-gpl.tar.xz" "ffmpeg-master-latest-linux64-gpl/bin" ffmpeg ffprobe ;;
			linux-arm64) fetch linux-arm64 "https://johnvansickle.com/ffmpeg/releases/ffmpeg-release-arm64-static.tar.xz" "" ffmpeg ffprobe ;;
			linux-armhf) fetch linux-armhf "https://johnvansickle.com/ffmpeg/releases/ffmpeg-release-armhf-static.tar.xz" "" ffmpeg ffprobe ;;
			windows-amd64) fetch windows-amd64 "https://www.gyan.dev/ffmpeg/builds/ffmpeg-release-essentials.zip" "" ffmpeg.exe ffprobe.exe ;;
			darwin-amd64) fetch darwin-amd64 "https://evermeet.cx/ffmpeg/getrelease/zip" "" ffmpeg; fetch darwin-amd64 "https://evermeet.cx/ffmpeg/getrelease/ffprobe/zip" "" ffprobe ;;
			darwin-arm64) fetch darwin-arm64 "https://ffmpeg.martin-riedl.de/redirect/latest/macos/arm64/release/ffmpeg.zip" "" ffmpeg ffprobe ;;
			*) echo "alvo desconhecido: $t" >&2; exit 1 ;;
		esac
	done
fi
