//go:build !unix

package main

// singleInstance: sem flock fora de unix — sempre permite.
func singleInstance() bool { return true }
