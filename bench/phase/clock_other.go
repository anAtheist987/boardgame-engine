//go:build !windows

package phase

import "time"

var epoch = time.Now()

func Now() int64 { return time.Since(epoch).Nanoseconds() }
