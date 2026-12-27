// Package ui holds the built dashboard. Released programs carry it inside, so
// they need no other file. A program built from source reads it from ui/dist.
package ui

import "io/fs"

// Files is the built dashboard, or nil when the program does not carry it.
var Files fs.FS
