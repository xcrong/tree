//go:build !unix

package tools

import "os"

func checkFileAccess(abs string) error {
	f, err := os.OpenFile(abs, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	return f.Close()
}
