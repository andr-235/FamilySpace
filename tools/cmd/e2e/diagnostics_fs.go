package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	errDiagUnsafePath = errors.New("diagnostics: unsafe path")
	errDiagDiskFull   = errors.New("diagnostics: disk full")
)

var diagRunIDRe = regexp.MustCompile(`^\d{8}T\d{6}Z-[A-Za-z0-9._-]+-[0-9a-f]{8}(?:-[0-9]{1,2})?$`)
var diagArtifactNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)

// sanitizeProject приводит имя проекта к [A-Za-z0-9._-]. Пустое имя, "." и
// ".." запрещены: такой прогон не получает диагностический каталог.
func sanitizeProject(project string) (string, error) {
	var builder strings.Builder
	for _, r := range strings.TrimSpace(project) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			builder.WriteRune(r)
		default:
			builder.WriteRune('-')
		}
	}
	result := strings.Trim(builder.String(), ".-")
	if len(result) > 64 {
		result = result[:64]
	}
	if result == "" || result == "." || result == ".." {
		return "", errDiagUnsafePath
	}
	return result, nil
}

// makeRunID строит YYYYMMDDTHHMMSSZ-<project>-<8 hex> из UTC-времени начала
// прогона и crypto/rand. Другой источник случайности не используется.
func makeRunID(start time.Time, project string, source io.Reader) (string, error) {
	if source == nil {
		source = rand.Reader
	}
	buffer := make([]byte, 4)
	if _, err := io.ReadFull(source, buffer); err != nil {
		return "", errDiagUnsafePath
	}
	return start.UTC().Format("20060102T150405Z") + "-" + project + "-" + hex.EncodeToString(buffer), nil
}

func diagAbs(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return filepath.Clean(path)
	}
	return filepath.Clean(abs)
}

// diagWithin сообщает, находится ли path внутри root (включая сам root).
// Сравнение выполняется через filepath.Rel, а не по префиксу строки.
func diagWithin(root, path string) bool {
	root = diagAbs(root)
	path = diagAbs(path)
	rel, err := filepath.Rel(root, path)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// diagWithinPhysical сравнивает пути через os.SameFile, поэтому учитывает
// короткие имена Windows (8.3) и разные написания одного каталога. Путь может
// ещё не существовать: проверяются существующие родительские компоненты.
func diagWithinPhysical(root, path string) bool {
	rootInfo, err := os.Stat(root)
	if err != nil {
		return false
	}
	current := diagAbs(path)
	for {
		info, statErr := os.Stat(current)
		if statErr == nil && os.SameFile(rootInfo, info) {
			return true
		}
		parent := filepath.Dir(current)
		if parent == current {
			return false
		}
		current = parent
	}
}

// checkNoLinkComponents проверяет каждый существующий компонент пути от root
// до target. Символические ссылки и Windows reparse points не разыменовываются.
func checkNoLinkComponents(root, target string) error {
	root = diagAbs(root)
	target = diagAbs(target)
	if !diagWithin(root, target) {
		return errDiagUnsafePath
	}
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return errDiagUnsafePath
	}
	if rel == "." {
		return diagPathLinkError(root)
	}
	current := root
	if err := diagPathLinkError(current); err != nil {
		return err
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		current = filepath.Join(current, part)
		info, statErr := os.Lstat(current)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				continue
			}
			return errDiagUnsafePath
		}
		if diagIsReparse(info) {
			return errDiagUnsafePath
		}
	}
	return nil
}

func diagPathLinkError(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return errDiagUnsafePath
	}
	if diagIsReparse(info) {
		return errDiagUnsafePath
	}
	return nil
}

// ensureDiagBase создаёт базовый каталог через os.Mkdir (не MkdirAll),
// проверяет расположение вне репозитория и внутри временного каталога.
func ensureDiagBase(base, repoRoot string) error {
	base = diagAbs(base)
	repoRoot = diagAbs(repoRoot)
	if diagWithinPhysical(repoRoot, base) {
		return errDiagUnsafePath
	}
	if !diagWithinPhysical(os.TempDir(), base) {
		return errDiagUnsafePath
	}
	if err := platformBaseAllowed(base); err != nil {
		return errDiagUnsafePath
	}
	if err := ensureDiagDir(filepath.Dir(base)); err != nil {
		return err
	}
	if err := ensureDiagDir(base); err != nil {
		return err
	}
	if err := checkNoLinkComponents(diagCheckRoot(base), base); err != nil {
		return err
	}
	return secureDirPermissions(base)
}

// ensureDiagDir принимает существующий каталог или создаёт новый через
// os.Mkdir (не MkdirAll); ссылки и reparse points отклоняются.
func ensureDiagDir(path string) error {
	info, err := os.Lstat(path)
	if err == nil {
		if !info.IsDir() || diagIsReparse(info) {
			return errDiagUnsafePath
		}
		return nil
	}
	if !os.IsNotExist(err) {
		return errDiagUnsafePath
	}
	if mkdirErr := os.Mkdir(path, secureDirMode()); mkdirErr != nil {
		return errDiagUnsafePath
	}
	return nil
}

func diagCheckRoot(base string) string {
	if diagWithin(os.TempDir(), base) {
		return os.TempDir()
	}
	return filepath.Dir(base)
}

// createDiagRunDir создаёт итоговый каталог без перезаписи. При коллизии
// добавляется суффикс -1…-99; после -99 сбор пропускается.
func createDiagRunDir(base, runID string) (string, error) {
	base = diagAbs(base)
	if !diagRunIDRe.MatchString(runID) {
		return "", errDiagUnsafePath
	}
	for attempt := 0; attempt <= 99; attempt++ {
		name := runID
		if attempt > 0 {
			name = fmt.Sprintf("%s-%d", runID, attempt)
		}
		path := filepath.Join(base, name)
		if !diagWithin(base, path) || filepath.Base(path) != name {
			return "", errDiagUnsafePath
		}
		err := os.Mkdir(path, secureDirMode())
		if err != nil {
			if os.IsExist(err) {
				continue
			}
			return "", errDiagUnsafePath
		}
		info, statErr := os.Lstat(path)
		if statErr != nil || !info.IsDir() || diagIsReparse(info) {
			_ = os.Remove(path)
			return "", errDiagUnsafePath
		}
		if err := checkNoLinkComponents(base, path); err != nil {
			_ = os.Remove(path)
			return "", err
		}
		if err := secureDirPermissions(path); err != nil {
			_ = os.Remove(path)
			return "", errDiagUnsafePath
		}
		return path, nil
	}
	return "", errDiagUnsafePath
}

func validDiagArtifactName(name string) bool {
	return name != "" && name != "." && name != ".." && filepath.Base(name) == name && diagArtifactNameRe.MatchString(name)
}

// writeDiagFile пишет уже отфильтрованный поток в фиксированное имя через
// O_CREATE|O_EXCL. Неудачная запись удаляет только собственный файл.
func writeDiagFile(dir, name string, source io.Reader, maxFile, maxDir, dirUsed int64, deadline time.Time, now func() time.Time) (int64, error) {
	if !validDiagArtifactName(name) {
		return 0, errDiagUnsafePath
	}
	dir = diagAbs(dir)
	path := filepath.Join(dir, name)
	if !diagWithin(dir, path) || filepath.Base(path) != name {
		return 0, errDiagUnsafePath
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() || diagIsReparse(info) {
		return 0, errDiagUnsafePath
	}
	if err := checkNoLinkComponents(diagCheckRoot(dir), dir); err != nil {
		return 0, err
	}
	file, err := openExclusiveFile(path, secureFileMode())
	if err != nil {
		if isDiskFull(err) {
			return 0, errDiagDiskFull
		}
		return 0, errDiagUnsafePath
	}
	written := int64(0)
	removeFile := func() {
		_ = file.Close()
		_ = os.Remove(path)
	}
	buffer := make([]byte, 32<<10)
	for {
		if !now().Before(deadline) {
			removeFile()
			return written, errDiagBudget
		}
		read, readErr := source.Read(buffer)
		if read > 0 {
			if written+int64(read) > maxFile {
				removeFile()
				return written, errDiagLimit
			}
			if dirUsed+written+int64(read) > maxDir {
				removeFile()
				return written, errDiagBudget
			}
			if _, writeErr := file.Write(buffer[:read]); writeErr != nil {
				removeFile()
				if isDiskFull(writeErr) {
					return written, errDiagDiskFull
				}
				return written, writeErr
			}
			written += int64(read)
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			removeFile()
			return written, readErr
		}
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(path)
		if isDiskFull(err) {
			return written, errDiagDiskFull
		}
		return written, err
	}
	return written, nil
}

// diagDirIntact подтверждает, что каталог прогона всё ещё существует и не
// подменён ссылкой: конкурентная ротация другого прогона могла его удалить.
// В этом случае нельзя сообщать о сохранённой диагностике.
func diagDirIntact(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || diagIsReparse(info) {
		return errDiagUnsafePath
	}
	return nil
}

type diagRunEntry struct {
	name string
	mod  time.Time
}

type diagRotationConfig struct {
	baseDir   string
	current   string
	now       time.Time
	maxAge    time.Duration
	keep      int
	removeAll func(string) error
}

// rotateDiagRuns удаляет только собственные каталоги строгого формата runID.
// Текущий каталог и чужие файлы не затрагиваются; хранятся не более keep
// последних каталогов и не дольше maxAge.
func rotateDiagRuns(cfg diagRotationConfig) (removed, failed int) {
	if cfg.removeAll == nil {
		cfg.removeAll = os.RemoveAll
	}
	entries, err := os.ReadDir(cfg.baseDir)
	if err != nil {
		return 0, 1
	}
	all := make([]diagRunEntry, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if !diagRunIDRe.MatchString(name) {
			continue
		}
		path := filepath.Join(cfg.baseDir, name)
		info, statErr := os.Lstat(path)
		if statErr != nil || !info.IsDir() || diagIsReparse(info) {
			continue
		}
		all = append(all, diagRunEntry{name: name, mod: info.ModTime()})
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].mod.Equal(all[j].mod) {
			return all[i].name > all[j].name
		}
		return all[i].mod.After(all[j].mod)
	})
	for index, entry := range all {
		if entry.name == cfg.current {
			continue
		}
		if index < cfg.keep && cfg.now.Sub(entry.mod) <= cfg.maxAge {
			continue
		}
		path := filepath.Join(cfg.baseDir, entry.name)
		info, statErr := os.Lstat(path)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				continue
			}
			failed++
			continue
		}
		if !info.IsDir() || diagIsReparse(info) {
			continue
		}
		if err := cfg.removeAll(path); err != nil && !os.IsNotExist(err) {
			failed++
			continue
		}
		removed++
	}
	return removed, failed
}
