//go:build !linux || !amd64

package bench

import "os"

func ramJournal(string) *os.File { panic("RAM journal requires Linux amd64") }
