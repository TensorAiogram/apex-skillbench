//go:build unix

package execution

import "os"

func renameFile(oldpath, newpath string) error {
	return os.Rename(oldpath, newpath)
}
