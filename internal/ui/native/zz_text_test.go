package native

import (
	"fmt"
	"testing"

	"sfrega/internal/skins"
)

func TestTextGlyph(t *testing.T) {
	s, err := skins.OpenEmbedded("base-2.91")
	if err != nil {
		t.Skip("embedded:", err)
	}
	ui := &uiState{}
	ui.skin.Store(s)
	for _, c := range "AaZz09.-" {
		g := ui.textGlyph(c)
		fmt.Printf("%c -> %v\n", c, g != nil)
	}
	fmt.Println("sanitize:", textSanitize("Ação ÇÉÉ"))
	fmt.Println("width:", textWidth("Olá, Mundo! 123"))
}
