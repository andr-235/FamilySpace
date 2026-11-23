package export

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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

// Имена обязательных файлов формата версии 1.
const (
	manifestName = "manifest.json"
	accountName  = "account.json"
	readmeName   = "README.txt"
)

// entryNamePattern разрешает только относительные пути из ASCII-символов.
// Точки в начале сегмента допустимы, но сегменты "." и ".." запрещены
// отдельной проверкой: они меняют путь при распаковке.
var entryNamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]+(?:/[A-Za-z0-9._-]+)*$`)

// errArchiveTooLarge — инженерный предел размера архива. Ошибка отделена от
// отказа диска, чтобы HTTP-слой мог ответить предсказуемо.
var errArchiveTooLarge = errors.New("архив превышает допустимый размер")

// snapshot — данные аккаунта, из которых собирается архив. Поля членства и
// пространства отсутствуют, если аккаунт не связан с пространством.
type snapshot struct {
	Account       accountSnapshot
	Membership    *membershipSnapshot
	Space         *spaceSnapshot
	Notifications []notificationSnapshot
}

type accountSnapshot struct {
	ID          string
	Login       string
	DisplayName string
	State       string
	CreatedAt   time.Time
	PurgeDueAt  *time.Time
}

type membershipSnapshot struct {
	SpaceID     string
	Slot        int
	State       string
	AuthorAlias string
	JoinedAt    time.Time
	EndedAt     *time.Time
	PurgeDueAt  *time.Time
}

type spaceSnapshot struct {
	State            string
	PurgeEffectiveAt *time.Time
	PurgeNotBefore   *time.Time
}

type notificationSnapshot struct {
	Kind      string
	Payload   json.RawMessage
	CreatedAt time.Time
}

// archive — готовый ZIP во временном каталоге. Вызывающая сторона удаляет
// каталог после загрузки в хранилище.
type archive struct {
	path string
	size int64
}

type tempFile struct {
	path   string
	name   string
	size   int64
	sha256 string
}

// manifestDocument — контракт manifest.json версии 1. Поля не опускаются:
// отсутствующее значение представляется null, а не пропуском ключа.
type manifestDocument struct {
	FormatVersion int              `json:"format_version"`
	GeneratedAt   string           `json:"generated_at"`
	AccountID     string           `json:"account_id"`
	SpaceID       *string          `json:"space_id"`
	Mode          string           `json:"mode"`
	Files         []manifestFile   `json:"files"`
	Sections      manifestSections `json:"sections"`
}

type manifestFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type manifestSections struct {
	Shared sectionDocument `json:"shared"`
	Media  sectionDocument `json:"media"`
}

type sectionDocument struct {
	Path    string `json:"path"`
	Entries int    `json:"entries"`
}

// accountDocument — контракт account.json версии 1. Внутренние идентификаторы
// членства и уведомлений не экспортируются: account_id и space_id уже есть в
// манифесте, а получателю нужны только собственные данные.
type accountDocument struct {
	Account       accountDocumentAccount        `json:"account"`
	Membership    *accountDocumentMembership    `json:"membership"`
	Notifications []accountDocumentNotification `json:"notifications"`
}

type accountDocumentAccount struct {
	Login       string  `json:"login"`
	DisplayName string  `json:"display_name"`
	State       string  `json:"state"`
	CreatedAt   string  `json:"created_at"`
	PurgeDueAt  *string `json:"purge_due_at"`
}

type accountDocumentMembership struct {
	Slot        int     `json:"slot"`
	State       string  `json:"state"`
	AuthorAlias string  `json:"author_alias"`
	JoinedAt    string  `json:"joined_at"`
	EndedAt     *string `json:"ended_at"`
	PurgeDueAt  *string `json:"purge_due_at"`
}

type accountDocumentNotification struct {
	Kind      string          `json:"kind"`
	Payload   json.RawMessage `json:"payload"`
	CreatedAt string          `json:"created_at"`
}

// buildArchive собирает ZIP в указанном каталоге с пределом по умолчанию.
func buildArchive(dir string, value snapshot, generatedAt time.Time) (archive, error) {
	return buildArchiveWithLimit(dir, value, generatedAt, DefaultMaxArchiveBytes)
}

// buildArchiveWithLimit собирает ZIP и ограничивает каждый временный файл и
// итоговый архив. Манифест записывается первым, но перечисляет только
// остальные файлы: собственный SHA-256 в нём невозможен, а целостность
// манифеста покрывает CRC-32 ZIP.
func buildArchiveWithLimit(dir string, value snapshot, generatedAt time.Time, maxBytes int64) (archive, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxArchiveBytes
	}
	generatedAt = generatedAt.UTC().Truncate(time.Microsecond)

	accountFile, err := writeJSONTemp(dir, accountName, newAccountDocument(value), maxBytes)
	if err != nil {
		return archive{}, err
	}
	readmeFile, err := writeTextTemp(dir, readmeName, readmeText(generatedAt), maxBytes)
	if err != nil {
		return archive{}, err
	}

	files := []manifestFile{
		{Path: accountFile.name, SHA256: accountFile.sha256, Size: accountFile.size},
		{Path: readmeFile.name, SHA256: readmeFile.sha256, Size: readmeFile.size},
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })

	var spaceID *string
	if value.Membership != nil && value.Membership.SpaceID != "" {
		id := value.Membership.SpaceID
		spaceID = &id
	}
	manifest := manifestDocument{
		FormatVersion: FormatVersion,
		GeneratedAt:   formatTimestamp(generatedAt),
		AccountID:     value.Account.ID,
		SpaceID:       spaceID,
		Mode:          mode(value),
		Files:         files,
		Sections: manifestSections{
			Shared: section("shared/", files),
			Media:  section("media/", files),
		},
	}
	manifestBytes, err := encodeJSON(manifest)
	if err != nil {
		return archive{}, err
	}

	path := filepath.Join(dir, "export.zip")
	output, err := os.Create(path)
	if err != nil {
		return archive{}, fmt.Errorf("временный архив не создан: %w", err)
	}

	limited := &boundedWriter{writer: output, remaining: maxBytes}
	writer := zip.NewWriter(limited)
	writeErr := addBytes(writer, manifestName, manifestBytes, generatedAt)
	if writeErr == nil {
		writeErr = addFile(writer, accountFile, generatedAt)
	}
	if writeErr == nil {
		writeErr = addFile(writer, readmeFile, generatedAt)
	}
	closeWriterErr := writer.Close()
	closeFileErr := output.Close()
	if writeErr != nil {
		return archive{}, writeErr
	}
	if closeWriterErr != nil {
		return archive{}, fmt.Errorf("архив не завершён: %w", closeWriterErr)
	}
	if closeFileErr != nil {
		return archive{}, fmt.Errorf("архив не записан: %w", closeFileErr)
	}

	info, err := os.Stat(path)
	if err != nil {
		return archive{}, fmt.Errorf("размер архива не прочитан: %w", err)
	}
	return archive{path: path, size: info.Size()}, nil
}

func newAccountDocument(value snapshot) accountDocument {
	document := accountDocument{
		Account: accountDocumentAccount{
			Login:       value.Account.Login,
			DisplayName: value.Account.DisplayName,
			State:       value.Account.State,
			CreatedAt:   formatTimestamp(value.Account.CreatedAt),
			PurgeDueAt:  formatOptionalTimestamp(value.Account.PurgeDueAt),
		},
		Notifications: make([]accountDocumentNotification, 0, len(value.Notifications)),
	}
	if value.Membership != nil {
		document.Membership = &accountDocumentMembership{
			Slot:        value.Membership.Slot,
			State:       value.Membership.State,
			AuthorAlias: value.Membership.AuthorAlias,
			JoinedAt:    formatTimestamp(value.Membership.JoinedAt),
			EndedAt:     formatOptionalTimestamp(value.Membership.EndedAt),
			PurgeDueAt:  formatOptionalTimestamp(value.Membership.PurgeDueAt),
		}
	}
	for _, item := range value.Notifications {
		document.Notifications = append(document.Notifications, accountDocumentNotification{
			Kind:      item.Kind,
			Payload:   safeNotificationPayload(item.Kind, item.Payload),
			CreatedAt: formatTimestamp(item.CreatedAt),
		})
	}
	return document
}

// mode различает активного участника и исключённый аккаунт: у исключённого нет
// доступа к общей истории, даже если его собственные данные ещё не очищены.
func mode(value snapshot) string {
	if value.Membership != nil && value.Membership.State == "active" {
		return "active"
	}
	return "excluded"
}

func section(prefix string, files []manifestFile) sectionDocument {
	entries := 0
	for _, file := range files {
		if strings.HasPrefix(file.Path, prefix) {
			entries++
		}
	}
	return sectionDocument{Path: prefix, Entries: entries}
}

func writeJSONTemp(dir, name string, value any, maxBytes int64) (tempFile, error) {
	file, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		return tempFile{}, fmt.Errorf("временный файл %s не создан: %w", name, err)
	}

	hasher := sha256.New()
	limited := &boundedWriter{writer: file, remaining: maxBytes}
	encoder := json.NewEncoder(io.MultiWriter(limited, hasher))
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	encodeErr := encoder.Encode(value)
	closeErr := file.Close()
	if encodeErr != nil {
		if errors.Is(encodeErr, errArchiveTooLarge) {
			return tempFile{}, errArchiveTooLarge
		}
		return tempFile{}, fmt.Errorf("файл %s не закодирован: %w", name, encodeErr)
	}
	if closeErr != nil {
		return tempFile{}, fmt.Errorf("файл %s не записан: %w", name, closeErr)
	}
	return describeTemp(dir, name, hex.EncodeToString(hasher.Sum(nil)))
}

func writeTextTemp(dir, name, text string, maxBytes int64) (tempFile, error) {
	file, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		return tempFile{}, fmt.Errorf("временный файл %s не создан: %w", name, err)
	}

	hasher := sha256.New()
	limited := &boundedWriter{writer: file, remaining: maxBytes}
	_, writeErr := io.WriteString(io.MultiWriter(limited, hasher), text)
	closeErr := file.Close()
	if writeErr != nil {
		if errors.Is(writeErr, errArchiveTooLarge) {
			return tempFile{}, errArchiveTooLarge
		}
		return tempFile{}, fmt.Errorf("файл %s не записан: %w", name, writeErr)
	}
	if closeErr != nil {
		return tempFile{}, fmt.Errorf("файл %s не записан: %w", name, closeErr)
	}
	return describeTemp(dir, name, hex.EncodeToString(hasher.Sum(nil)))
}

func describeTemp(dir, name, digest string) (tempFile, error) {
	info, err := os.Stat(filepath.Join(dir, name))
	if err != nil {
		return tempFile{}, fmt.Errorf("размер файла %s не прочитан: %w", name, err)
	}
	if !safeEntryName(name) {
		return tempFile{}, errors.New("недопустимое имя файла архива")
	}
	return tempFile{
		path:   filepath.Join(dir, name),
		name:   name,
		size:   info.Size(),
		sha256: digest,
	}, nil
}

func addBytes(writer *zip.Writer, name string, data []byte, modified time.Time) error {
	target, err := createZipEntry(writer, name, modified)
	if err != nil {
		return err
	}
	if _, err := target.Write(data); err != nil {
		return fmt.Errorf("файл %s не записан в архив: %w", name, err)
	}
	return nil
}

func addFile(writer *zip.Writer, file tempFile, modified time.Time) error {
	target, err := createZipEntry(writer, file.name, modified)
	if err != nil {
		return err
	}
	source, err := os.Open(file.path)
	if err != nil {
		return fmt.Errorf("файл %s не открыт: %w", file.name, err)
	}
	defer func() { _ = source.Close() }()

	copied, err := io.Copy(target, source)
	if err != nil {
		return fmt.Errorf("файл %s не записан в архив: %w", file.name, err)
	}
	if copied != file.size {
		return fmt.Errorf("файл %s записан не полностью", file.name)
	}
	return nil
}

func createZipEntry(writer *zip.Writer, name string, modified time.Time) (io.Writer, error) {
	if !safeEntryName(name) {
		return nil, errors.New("недопустимое имя файла архива")
	}
	header := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: modified.UTC()}
	header.SetMode(0o644)
	target, err := writer.CreateHeader(header)
	if err != nil {
		return nil, fmt.Errorf("запись %s не создана в архиве: %w", name, err)
	}
	return target, nil
}

// safeEntryName запрещает абсолютные пути, обратные слеши, пустые сегменты,
// "." и "..". Имена фиксированы построителем, но проверка остаётся на границе
// записи: будущие разделы shared/ и media/ не должны обходить правило.
func safeEntryName(name string) bool {
	if name == "" || !entryNamePattern.MatchString(name) {
		return false
	}
	for _, segment := range strings.Split(name, "/") {
		if segment == "." || segment == ".." {
			return false
		}
	}
	return true
}

func encodeJSON(value any) ([]byte, error) {
	var buffer strings.Builder
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(value); err != nil {
		return nil, fmt.Errorf("JSON не закодирован: %w", err)
	}
	return []byte(buffer.String()), nil
}

// boundedWriter ограничивает суммарный объём записи и возвращает отдельную
// ошибку предела, чтобы вызывающая сторона не путала её с отказом диска.
type boundedWriter struct {
	writer    io.Writer
	remaining int64
}

func (b *boundedWriter) Write(p []byte) (int, error) {
	if int64(len(p)) <= b.remaining {
		written, err := b.writer.Write(p)
		b.remaining -= int64(written)
		return written, err
	}
	written := 0
	if b.remaining > 0 {
		n, err := b.writer.Write(p[:b.remaining])
		written = n
		b.remaining -= int64(n)
		if err != nil {
			return written, err
		}
	}
	return written, errArchiveTooLarge
}

// formatTimestamp фиксирует дату в UTC по RFC 3339 с дробными секундами до
// шести знаков: точность PostgreSQL и требование схемы совпадают.
func formatTimestamp(value time.Time) string {
	return value.UTC().Truncate(time.Microsecond).Format("2006-01-02T15:04:05.999999Z")
}

func formatOptionalTimestamp(value *time.Time) *string {
	if value == nil {
		return nil
	}
	formatted := formatTimestamp(*value)
	return &formatted
}
