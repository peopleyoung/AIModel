//go:build unix

package assetimport

import (
	"os"

	"golang.org/x/sys/unix"
)

// A source may be replaced after its directory entry was inspected. Opening
// nonblocking prevents a substituted FIFO from hanging before fstat rejects it.
func openSource(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY|unix.O_NONBLOCK, 0)
}
