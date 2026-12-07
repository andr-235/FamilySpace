//go:build windows

package main

import (
	"errors"
	"os"
	"syscall"
)

// platformBaseAllowed реализует минимальное проверяемое правило Windows:
// каталог обязан находиться внутри os.TempDir() и профиля пользователя.
// Это не доказывает приватность ACL и не объявляет chmod защитой.
func platformBaseAllowed(base string) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return errDiagUnsafePath
	}
	if !diagWithinPhysical(os.TempDir(), base) || !diagWithinPhysical(home, base) {
		return errDiagUnsafePath
	}
	return nil
}

func diagIsReparse(info os.FileInfo) bool {
	if info.Mode()&os.ModeSymlink != 0 {
		return true
	}
	data, ok := info.Sys().(*syscall.Win32FileAttributeData)
	if !ok {
		return false
	}
	return data.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

// openExclusiveFile не перезаписывает файл и проверяет, что создан обычный
// файл, а не ссылка. DACL наследуется от пользовательского %TEMP%.
func openExclusiveFile(path string, perm os.FileMode) (*os.File, error) {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return nil, err
	}
	info, statErr := file.Stat()
	if statErr != nil || !info.Mode().IsRegular() {
		file.Close()
		_ = os.Remove(path)
		return nil, errDiagUnsafePath
	}
	link, linkErr := os.Lstat(path)
	if linkErr != nil || diagIsReparse(link) {
		file.Close()
		_ = os.Remove(path)
		return nil, errDiagUnsafePath
	}
	return file, nil
}

// Коды Win32, которых нет в syscall на этой версии Go.
const (
	errorDiskFull       = syscall.Errno(112)
	errorHandleDiskFull = syscall.Errno(39)
)

func isDiskFull(err error) bool {
	return errors.Is(err, errorDiskFull) || errors.Is(err, errorHandleDiskFull)
}

func secureDirMode() os.FileMode  { return 0o700 }
func secureFileMode() os.FileMode { return 0o600 }

// secureDirPermissions на Windows ничего не делает: режим файла не является
// ACL, а DACL наследуется от пользовательского %TEMP%.
func secureDirPermissions(string) error {
	return nil
}

func openReadOnly(path string) (*os.File, error) {
	return os.Open(path)
}
