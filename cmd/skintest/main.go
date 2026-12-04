package main

import (
	"fmt"
	"image"
	"sfrega/internal/skins"
)

func main() {
	s, err := skins.OpenDir("internal/skins/00")
	if err != nil { fmt.Println("open:", err); return }
	for _, n := range []string{"TEXT","MAIN","PLEDIT"} {
		im := s.Get(n)
		if im == nil { fmt.Println(n, "nil"); continue }
		fmt.Println(n, im.Bounds())
	}
	g := s.Spr("TEXT", image.Rect(0,0,5,6))
	fmt.Println("glyph A:", g != nil, g.Bounds())
	if g != nil {
		for y:=0;y<6;y++ { for x:=0;x<5;x++ { p:=g.RGBAAt(x,y); fmt.Printf("%02x%02x%02x ",p.R,p.G,p.B) }; fmt.Println() }
	}
}
