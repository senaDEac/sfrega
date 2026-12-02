package player

import "image"

// Este arquivo expõe, sem alterar o comportamento existente, o que a UI
// precisa para derivar metadados de listas que não são a ativa (Radio/Video).
// Todas as funções são NÃO-BLOQUEANTES: leem apenas o cache de tags — faixas
// ainda não aquecidas aparecem pelo nome do arquivo até o warmTags preencher
// o cache (o hook OnWarmed avisa a UI para reconstruir os índices).

// TagsForPath devolve artista/título/álbum/gênero do caminho pelo cache
// compartilhado por path (mesmo cache de p.TagForPath interno).
func (p *Player) TagsForPath(path string) (artist, title, album, genre string) {
	t, _ := p.tagPeek(path)
	return t.Artist, t.Title, t.Album, t.Genre
}

// DisplayNameForPath devolve o nome de exibição da faixa e se veio de metadados.
func (p *Player) DisplayNameForPath(path string) (string, bool) {
	t, _ := p.tagPeek(path)
	return displayNameCached(t, path), t.Title != "" || t.Artist != ""
}

// CoverForPath devolve a capa da faixa (nil até o warm extrair a arte).
func (p *Player) CoverForPath(path string) image.Image {
	return p.coverForPath(path)
}

// WarmTracks preenche tags e capas de uma lista que não é a ativa, sem tocar
// nos índices do player (eles são da janela que possui a lista).
func (p *Player) WarmTracks(paths []string) {
	if len(paths) == 0 {
		return
	}
	p.warmPaths(append([]string(nil), paths...), false)
}

// SetNoPersist liga/desliga a gravação do m3u e do resume: usado quando a
// lista ativa no player não é a playlist principal (ex.: Radio/Video), para
// nunca sobrescrever a playlist.m3u com a lista de outra janela.
func (p *Player) SetNoPersist(on bool) {
	p.mu.Lock()
	p.noPersist.Store(on)
	p.mu.Unlock()
}
