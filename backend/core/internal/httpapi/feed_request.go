package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/andr-235/familyspace/core/internal/feed/feederr"
)

const (
	// FeedPostMaxBodyBytes — транспортный лимит тела публикации.
	FeedPostMaxBodyBytes = 256 << 10
	// FeedCommentMaxBodyBytes — транспортный лимит тела комментария.
	FeedCommentMaxBodyBytes = 32 << 10
	// FeedSearchMaxCodePoints — инженерный предел поискового запроса.
	FeedSearchMaxCodePoints = 200

	// coreInvalidRequest — существующий код некорректного JSON Core API.
	coreInvalidRequest feederr.Code = "invalid_request"
)

// FeedRequestError — безопасная ошибка HTTP-примитива Family Feed. Поле
// Message всегда статично и не содержит тело запроса.
type FeedRequestError struct {
	Status  int
	Code    feederr.Code
	Message string
}

func (e *FeedRequestError) Error() string {
	return string(e.Code)
}

// WriteFeedError записывает ошибку каталога в существующий JSON-конверт Core
// API. Альтернативный формат не создаётся.
func WriteFeedError(w http.ResponseWriter, code feederr.Code) {
	public, ok := feederr.PublicFor(code)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "unavailable", "сервис временно недоступен")
		return
	}
	writeError(w, public.Status, string(code), public.Message)
}

func feedError(status int, code feederr.Code) *FeedRequestError {
	message := "некорректный запрос"
	if value, ok := feederr.PublicFor(code); ok {
		message = value.Message
	}
	return &FeedRequestError{Status: status, Code: code, Message: message}
}

// ReadFeedBody читает тело с жёстким лимитом, не доверяя Content-Length.
// Ровно граничный размер принимается, превышение на один байт отклоняется.
func ReadFeedBody(w http.ResponseWriter, r *http.Request, limit int64) ([]byte, *FeedRequestError) {
	if limit <= 0 {
		return nil, feedError(http.StatusRequestEntityTooLarge, feederr.PayloadTooLarge)
	}
	if r.ContentLength > limit {
		return nil, feedError(http.StatusRequestEntityTooLarge, feederr.PayloadTooLarge)
	}
	if r.Body == nil {
		return nil, feedError(http.StatusBadRequest, feederr.EmptyBody)
	}

	limited := http.MaxBytesReader(w, r.Body, limit)
	body, err := io.ReadAll(limited)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return nil, feedError(http.StatusRequestEntityTooLarge, feederr.PayloadTooLarge)
		}
		return nil, feedError(http.StatusBadRequest, feederr.InvalidUTF8)
	}
	if int64(len(body)) > limit {
		return nil, feedError(http.StatusRequestEntityTooLarge, feederr.PayloadTooLarge)
	}
	if !utf8.Valid(body) {
		return nil, feedError(http.StatusBadRequest, feederr.InvalidUTF8)
	}
	if hasUnpairedSurrogate(body) {
		return nil, feedError(http.StatusBadRequest, feederr.InvalidUTF8)
	}
	return body, nil
}

// ReadFeedJSON читает ровно один JSON-объект из ограниченного тела.
func ReadFeedJSON(w http.ResponseWriter, r *http.Request, limit int64, destination any) *FeedRequestError {
	body, requestError := ReadFeedBody(w, r, limit)
	if requestError != nil {
		return requestError
	}
	if len(body) == 0 {
		return feedError(http.StatusBadRequest, feederr.EmptyBody)
	}

	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		return feedError(http.StatusBadRequest, coreInvalidRequest)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return feedError(http.StatusBadRequest, coreInvalidRequest)
	}
	return nil
}

// ValidateFeedSearchQuery проверяет поисковый запрос по кодовым точкам и
// отклоняет U+0000, недопустимый в PostgreSQL text. Пустое значение допустимо
// и означает отсутствие фильтра.
func ValidateFeedSearchQuery(value string) *FeedRequestError {
	if !utf8.ValidString(value) || strings.IndexByte(value, 0) >= 0 {
		return feedError(http.StatusBadRequest, feederr.InvalidQuery)
	}
	if utf8.RuneCountInString(value) > FeedSearchMaxCodePoints {
		return feedError(http.StatusBadRequest, feederr.InvalidQuery)
	}
	return nil
}

func hasUnpairedSurrogate(body []byte) bool {
	for i := 0; i < len(body); i++ {
		if body[i] != '\\' || i+1 >= len(body) {
			continue
		}
		if body[i+1] == '\\' {
			i++
			continue
		}
		if body[i+1] != 'u' || i+5 >= len(body) {
			continue
		}
		value, ok := hex4(body[i+2 : i+6])
		if !ok {
			continue
		}
		if value >= 0xDC00 && value <= 0xDFFF {
			return true
		}
		if value < 0xD800 || value > 0xDBFF {
			continue
		}
		next := i + 6
		if next+5 >= len(body) || body[next] != '\\' || body[next+1] != 'u' {
			return true
		}
		low, ok := hex4(body[next+2 : next+6])
		if !ok || low < 0xDC00 || low > 0xDFFF {
			return true
		}
		i = next + 5
	}
	return false
}

func hex4(value []byte) (uint16, bool) {
	var result uint16
	for _, b := range value {
		var digit uint16
		switch {
		case b >= '0' && b <= '9':
			digit = uint16(b - '0')
		case b >= 'a' && b <= 'f':
			digit = uint16(b-'a') + 10
		case b >= 'A' && b <= 'F':
			digit = uint16(b-'A') + 10
		default:
			return 0, false
		}
		result = result<<4 | digit
	}
	return result, true
}
