package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/andr-235/familyspace/core/internal/feed/feederr"
	feedtext "github.com/andr-235/familyspace/core/internal/feed/text"
)

type feedTestBody struct {
	Body string `json:"body"`
}

func decodeWithLimit(t *testing.T, body string, limit int64, contentLength int64) (int, feederr.Code) {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/test", strings.NewReader(body))
	request.ContentLength = contentLength
	recorder := httptest.NewRecorder()
	var destination feedTestBody
	err := ReadFeedJSON(recorder, request, limit, &destination)
	if err == nil {
		return http.StatusOK, ""
	}
	return err.Status, err.Code
}

func TestFeedBodyBoundaries(t *testing.T) {
	prefix := `{"body":"`
	suffix := `"}`
	makeBody := func(limit int) string {
		return prefix + strings.Repeat("a", limit-len(prefix)-len(suffix)) + suffix
	}

	for _, limit := range []int{FeedPostMaxBodyBytes, FeedCommentMaxBodyBytes} {
		t.Run(http.StatusText(http.StatusOK), func(t *testing.T) {
			body := makeBody(limit)
			status, code := decodeWithLimit(t, body, int64(limit), int64(len(body)))
			if status != http.StatusOK || code != "" {
				t.Fatalf("граница %d: статус %d, код %s", limit, status, code)
			}
		})
		t.Run("plus one", func(t *testing.T) {
			body := makeBody(limit + 1)
			status, code := decodeWithLimit(t, body, int64(limit), int64(len(body)))
			if status != http.StatusRequestEntityTooLarge || code != feederr.PayloadTooLarge {
				t.Fatalf("граница +1: статус %d, код %s", status, code)
			}
		})
	}
}

func TestFeedBodyUnknownContentLengthAndStreaming(t *testing.T) {
	body := `{"body":"` + strings.Repeat("a", FeedCommentMaxBodyBytes) + `"}`
	request := httptest.NewRequest(http.MethodPost, "/test", strings.NewReader(body))
	request.ContentLength = -1
	recorder := httptest.NewRecorder()
	var destination feedTestBody
	err := ReadFeedJSON(recorder, request, FeedCommentMaxBodyBytes, &destination)
	if err == nil || err.Status != http.StatusRequestEntityTooLarge || err.Code != feederr.PayloadTooLarge {
		t.Fatalf("неизвестный Content-Length: %+v", err)
	}
}

func TestFeedBodyExactlyLimitWithoutContentLength(t *testing.T) {
	prefix := `{"body":"`
	suffix := `"}`
	body := prefix + strings.Repeat("a", FeedCommentMaxBodyBytes-len(prefix)-len(suffix)) + suffix
	request := httptest.NewRequest(http.MethodPost, "/test", strings.NewReader(body))
	request.ContentLength = -1
	recorder := httptest.NewRecorder()
	var destination feedTestBody
	if err := ReadFeedJSON(recorder, request, FeedCommentMaxBodyBytes, &destination); err != nil {
		t.Fatalf("ровно граничный размер отклонён: %+v", err)
	}
	if destination.Body == "" {
		t.Fatal("тело не декодировано")
	}
}

func TestFeedEmptyAndInvalidJSON(t *testing.T) {
	cases := []struct {
		name string
		body string
		code feederr.Code
	}{
		{"пустое тело", "", feederr.EmptyBody},
		{"не JSON", "не json", coreInvalidRequest},
		{"массив", `[]`, coreInvalidRequest},
		{"несколько значений", `{"body":"a"}{"body":"b"}`, coreInvalidRequest},
		{"неизвестное поле", `{"body":"a","extra":1}`, coreInvalidRequest},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			status, code := decodeWithLimit(t, test.body, FeedCommentMaxBodyBytes, int64(len(test.body)))
			if status != http.StatusBadRequest || code != test.code {
				t.Fatalf("статус %d, код %s, ожидался %s", status, code, test.code)
			}
		})
	}
}

func TestFeedInvalidUTF8(t *testing.T) {
	body := append([]byte(`{"body":"`), 0xff)
	body = append(body, []byte(`"}`)...)
	request := httptest.NewRequest(http.MethodPost, "/test", bytes.NewReader(body))
	recorder := httptest.NewRecorder()
	var destination feedTestBody
	err := ReadFeedJSON(recorder, request, FeedCommentMaxBodyBytes, &destination)
	if err == nil || err.Status != http.StatusBadRequest || err.Code != feederr.InvalidUTF8 {
		t.Fatalf("некорректный UTF-8: %+v", err)
	}
}

func TestFeedJSONSurrogates(t *testing.T) {
	cases := []struct {
		name string
		body string
		ok   bool
	}{
		{"непарный высокий", `{"body":"\ud800"}`, false},
		{"непарный низкий", `{"body":"\udc00"}`, false},
		{"пара", `{"body":"\ud83d\ude00"}`, true},
		{"обычный Unicode escape", `{"body":"\u0442\u0435\u043a\u0441\u0442"}`, true},
		{"экранированный обратный слеш", `{"body":"\\ud800"}`, true},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			status, code := decodeWithLimit(t, test.body, FeedCommentMaxBodyBytes, int64(len(test.body)))
			if test.ok {
				if status != http.StatusOK {
					t.Fatalf("валидный JSON отклонён: статус %d, код %s", status, code)
				}
				return
			}
			if status != http.StatusBadRequest || code != feederr.InvalidUTF8 {
				t.Fatalf("статус %d, код %s, ожидался invalid_utf8", status, code)
			}
		})
	}
}

func TestFeedQueryLimit(t *testing.T) {
	if err := ValidateFeedSearchQuery(""); err != nil {
		t.Fatalf("пустой запрос отклонён: %+v", err)
	}
	if err := ValidateFeedSearchQuery(strings.Repeat("я", FeedSearchMaxCodePoints)); err != nil {
		t.Fatalf("200 кодовых точек отклонены: %+v", err)
	}
	err := ValidateFeedSearchQuery(strings.Repeat("я", FeedSearchMaxCodePoints+1))
	if err == nil || err.Status != http.StatusBadRequest || err.Code != feederr.InvalidQuery {
		t.Fatalf("201 кодовая точка: %+v", err)
	}
	err = ValidateFeedSearchQuery(string([]byte{0xff}))
	if err == nil || err.Status != http.StatusBadRequest || err.Code != feederr.InvalidQuery {
		t.Fatalf("некорректный UTF-8 запроса: %+v", err)
	}
}

func TestFeedQueryNULRejected(t *testing.T) {
	cases := []string{"\x00", "а\x00б", "\x00запрос", "запрос\x00"}
	for _, value := range cases {
		err := ValidateFeedSearchQuery(value)
		if err == nil || err.Status != http.StatusBadRequest || err.Code != feederr.InvalidQuery {
			t.Fatalf("запрос %q: %+v, ожидался 400 invalid_query", value, err)
		}
	}
	if err := ValidateFeedSearchQuery(`\u0000`); err != nil {
		t.Fatalf("буквальная последовательность отклонена: %+v", err)
	}
}

func TestFeedJSONEscapedNULReachesDomainValidation(t *testing.T) {
	for _, field := range []string{"body", "q"} {
		t.Run(field, func(t *testing.T) {
			body := `{"` + field + `":"а\u0000б"}`
			request := httptest.NewRequest(http.MethodPost, "/test", strings.NewReader(body))
			recorder := httptest.NewRecorder()
			var destination struct {
				Body string `json:"body"`
				Q    string `json:"q"`
			}
			if err := ReadFeedJSON(recorder, request, FeedCommentMaxBodyBytes, &destination); err != nil {
				t.Fatalf("JSON с экранированным NUL не декодирован: %+v", err)
			}
			decoded := destination.Body
			if field == "q" {
				decoded = destination.Q
			}
			if strings.IndexByte(decoded, 0) < 0 {
				t.Fatalf("JSON-декодирование не дало U+0000: %q", decoded)
			}
			if field == "q" {
				err := ValidateFeedSearchQuery(decoded)
				if err == nil || err.Code != feederr.InvalidQuery || err.Status != http.StatusBadRequest {
					t.Fatalf("поисковый запрос: %+v, ожидался 400 invalid_query", err)
				}
				return
			}
			if _, _, err := feedtext.Validate(decoded, feedtext.Post); err == nil {
				t.Fatal("текст с U+0000 принят доменной проверкой")
			} else if code := errorCode(t, err); code != feederr.InvalidUTF8 {
				t.Fatalf("код = %s, ожидался invalid_utf8", code)
			}
		})
	}
}

func errorCode(t *testing.T, err error) feederr.Code {
	t.Helper()
	var typed *feederr.Error
	if !errors.As(err, &typed) {
		t.Fatalf("ожидалась feederr-ошибка, получено %T: %v", err, err)
	}
	return typed.Code
}

func TestFeedErrorUsesCoreEnvelope(t *testing.T) {
	recorder := httptest.NewRecorder()
	WriteFeedError(recorder, feederr.UnsafeLink)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("статус %d", recorder.Code)
	}
	if contentType := recorder.Header().Get("Content-Type"); contentType != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q", contentType)
	}
	var body map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("JSON: %v", err)
	}
	if len(body) != 2 || body["code"] != string(feederr.UnsafeLink) || body["message"] == "" {
		t.Fatalf("конверт ошибки = %#v", body)
	}
}

func TestFeedErrorsDoNotLeakBody(t *testing.T) {
	secret := "очень секретный текст"
	body := `{"body":"` + secret + `","unknown":true}`
	request := httptest.NewRequest(http.MethodPost, "/test", strings.NewReader(body))
	recorder := httptest.NewRecorder()
	var destination feedTestBody
	err := ReadFeedJSON(recorder, request, FeedCommentMaxBodyBytes, &destination)
	if err == nil {
		t.Fatal("ожидалась ошибка")
	}
	if strings.Contains(err.Message, secret) || strings.Contains(err.Error(), secret) {
		t.Fatalf("утечка тела в ошибке: %+v", err)
	}
	if recorder.Body.Len() != 0 && strings.Contains(recorder.Body.String(), secret) {
		t.Fatalf("утечка тела в ответе: %q", recorder.Body.String())
	}
}

func TestTransportAndCodePointLimitsAreDifferent(t *testing.T) {
	ascii := strings.Repeat("a", 50_000)
	emoji := strings.Repeat("😀", 50_000)
	if !utf8.ValidString(emoji) {
		t.Fatal("тестовое значение не UTF-8")
	}
	if len(ascii) > FeedPostMaxBodyBytes {
		t.Fatalf("ASCII-текст неожиданно превысил транспортный лимит: %d", len(ascii))
	}
	normal := `{"body":"` + emoji + `"}`
	if len(normal) > FeedPostMaxBodyBytes {
		t.Fatalf("обычная UTF-8 сериализация неожиданно превысила лимит: %d", len(normal))
	}
	escaped := `{"body":"` + strings.Repeat(`\ud83d\ude00`, 50_000) + `"}`
	if len(escaped) <= FeedPostMaxBodyBytes {
		t.Fatalf("ожидалось превышение транспортного лимита при JSON-экранировании: %d", len(escaped))
	}
}
