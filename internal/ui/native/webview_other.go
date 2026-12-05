//go:build !linux || android

package native

// Sem webview flutuante fora do Linux desktop (Android usa a
// WebActivity fullscreen via "Web player").
func webviewSync(*plw) {}
func webviewStop()     {}
