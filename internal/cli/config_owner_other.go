//go:build !unix

package cli

import "os"

func ownedByCurrentUser(os.FileInfo) bool { return true }
