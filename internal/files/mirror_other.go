//go:build !linux

package files

import "os"

func prepareMirror(*os.File, string) (*os.File, bool) { return nil, false }
