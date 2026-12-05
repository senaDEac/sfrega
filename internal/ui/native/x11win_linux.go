//go:build linux && !android

package native

/*
#cgo linux CFLAGS: -I${SRCDIR}
#cgo linux LDFLAGS: -lX11
#include "x11win_linux.h"
#include "x11win_linux.inc"
#include <stdlib.h>
*/
import "C"

import (
	"sync"
	"unsafe"
)

// Serializa chamadas X11 vindas das goroutines das 3 janelas.
var wmMu sync.Mutex

func wmNoDecorations() {
	wmMu.Lock()
	defer wmMu.Unlock()
	C.sfrega_no_decorations()
}

func wmSaveGeometry() {
	wmMu.Lock()
	defer wmMu.Unlock()
	C.sfrega_geo_save()
}

func wmRestoreGeometry() {
	wmMu.Lock()
	defer wmMu.Unlock()
	C.sfrega_geo_restore()
}

func wmShadeToggle(titleH int) {
	wmMu.Lock()
	defer wmMu.Unlock()
	C.sfrega_shade_toggle(C.int(titleH))
}

func wmShadeFull(name string, h int) {
	wmMu.Lock()
	defer wmMu.Unlock()
	cs := C.CString(name)
	defer C.free(unsafe.Pointer(cs))
	C.sfrega_shade_full(cs, C.int(h))
}

func wmShadeSet(name string, titleH, fullH int) bool {
	wmMu.Lock()
	defer wmMu.Unlock()
	cs := C.CString(name)
	defer C.free(unsafe.Pointer(cs))
	return C.sfrega_shade_set(cs, C.int(titleH), C.int(fullH)) != 0
}

func wmResize(name string, w, h int) {
	wmMu.Lock()
	defer wmMu.Unlock()
	cs := C.CString(name)
	defer C.free(unsafe.Pointer(cs))
	C.sfrega_resize(cs, C.int(w), C.int(h))
}

func wmResizeDrag(name string, w0, h0, minw, minh int) {
	wmMu.Lock()
	defer wmMu.Unlock()
	cs := C.CString(name)
	defer C.free(unsafe.Pointer(cs))
	C.sfrega_resize_drag(cs, C.int(w0), C.int(h0), C.int(minw), C.int(minh))
}

func wmResizeWDrag(name string, w0, h0, minw int) {
	wmMu.Lock()
	defer wmMu.Unlock()
	cs := C.CString(name)
	defer C.free(unsafe.Pointer(cs))
	C.sfrega_resize_w_drag(cs, C.int(w0), C.int(h0), C.int(minw))
}

func wmOntop(name string, on bool) bool {
	wmMu.Lock()
	defer wmMu.Unlock()
	cs := C.CString(name)
	defer C.free(unsafe.Pointer(cs))
	v := C.int(0)
	if on {
		v = 1
	}
	return C.sfrega_ontop(cs, v) != 0
}

func wmCenter(name string) bool {
	wmMu.Lock()
	defer wmMu.Unlock()
	cs := C.CString(name)
	defer C.free(unsafe.Pointer(cs))
	return C.sfrega_center(cs) != 0
}

func wmBelow(name, ref string, gap int) bool {
	wmMu.Lock()
	defer wmMu.Unlock()
	cn := C.CString(name)
	defer C.free(unsafe.Pointer(cn))
	cr := C.CString(ref)
	defer C.free(unsafe.Pointer(cr))
	return C.sfrega_below(cn, cr, C.int(gap)) != 0
}

// wmGeo devolve posição na raiz e tamanho (px) de uma janela nossa.
func wmGeo(name string) (x, y, w, h int, ok bool) {
	wmMu.Lock()
	defer wmMu.Unlock()
	cs := C.CString(name)
	defer C.free(unsafe.Pointer(cs))
	var cx, cy, cw, ch C.int
	if C.sfrega_geo_get(cs, &cx, &cy, &cw, &ch) == 0 {
		return 0, 0, 0, 0, false
	}
	return int(cx), int(cy), int(cw), int(ch), true
}
