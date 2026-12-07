//go:build !windows

package main

import (
	"errors"
	"os"
	"syscall"
)

// platformBaseAllowed: на Unix дополнительных ограничений расположения нет;
// проверка внутри os.TempDir выполняется в ensureDiagBase.
func platformBaseAllowed(string) error {
	return nil
}

func diagIsReparse(info os.FileInfo) bool {
	return info.Mode()&os.ModeSymlink != 0
}

// openExclusiveFile создаёт файл только если его ещё нет и не разыменовывает
// символическую ссылку на месте файла.
func openExclusiveFile(path string, perm os.FileMode) (*os.File, error) {
	fd, err := syscall.Open(path, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_NOFOLLOW, uint32(perm))
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(fd), path), nil
}

func isDiskFull(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}

func secureDirMode() os.FileMode  { return 0o700 }
func secureFileMode() os.FileMode { return 0o600 }

func secureDirPermissions(path string) error {
	return os.Chmod(path, 0o700)
}

func openReadOnly(path string) (*os.File, error) {
	return os.Open(path)
}
