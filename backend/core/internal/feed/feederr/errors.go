// Package feederr содержит единый каталог машинных кодов ошибок Family Feed
// и их публичное представление в JSON-конверте Core API.
//
// Тексты сообщений статичны: они не включают пользовательский текст, запросы,
// токены, cookie, идентификаторы или сведения о внутренних ошибках.
package feederr

import "net/http"

// Code — машинный код ошибки Family Feed.
type Code string

const (
	VisibilityRequired     Code = "visibility_required"
	InvalidVisibility      Code = "invalid_visibility"
	VisibilityIrreversible Code = "visibility_irreversible"
	PostTooLong            Code = "post_too_long"
	CommentTooLong         Code = "comment_too_long"
	EmptyBody              Code = "empty_body"
	// InvalidUTF8 — некорректная кодировка UTF-8 либо символ U+0000,
	// недопустимый в PostgreSQL text. Оба случая дают HTTP 400.
	InvalidUTF8            Code = "invalid_utf8"
	UnsafeLink             Code = "unsafe_link"
	UnsupportedFormatting  Code = "unsupported_formatting"
	FormattingTooComplex   Code = "formatting_too_complex"
	PayloadTooLarge        Code = "payload_too_large"
	InvalidFilter          Code = "invalid_filter"
	InvalidQuery           Code = "invalid_query"
	InvalidCursor          Code = "invalid_cursor"
	CursorMismatch         Code = "cursor_mismatch"
	InvalidReaction        Code = "invalid_reaction"
	ReactionLimit          Code = "reaction_limit"
	ProtectedContributions Code = "protected_contributions"
	DiscussionsNotAllowed  Code = "discussions_not_allowed"
	SpaceInactive          Code = "space_inactive"
	MembershipEnded        Code = "membership_ended"
	InsufficientStorage    Code = "insufficient_storage"
	Unavailable            Code = "unavailable"
	NotFound               Code = "not_found"
	Forbidden              Code = "forbidden"
	Unauthenticated        Code = "unauthenticated"
	CSRFInvalid            Code = "csrf_invalid"
)

// Public — публичное представление кода: HTTP-статус и безопасный текст.
type Public struct {
	Status  int
	Message string
}

var public = map[Code]Public{
	VisibilityRequired:     {http.StatusBadRequest, "требуется указать видимость публикации"},
	InvalidVisibility:      {http.StatusBadRequest, "недопустимое значение видимости"},
	VisibilityIrreversible: {http.StatusConflict, "изменение видимости необратимо"},
	PostTooLong:            {http.StatusBadRequest, "текст публикации слишком длинный"},
	CommentTooLong:         {http.StatusBadRequest, "текст комментария слишком длинный"},
	EmptyBody:              {http.StatusBadRequest, "текст не должен быть пустым"},
	InvalidUTF8:            {http.StatusBadRequest, "текст должен быть корректным UTF-8 и не содержать U+0000"},
	UnsafeLink:             {http.StatusBadRequest, "ссылка небезопасна или недопустима"},
	UnsupportedFormatting:  {http.StatusBadRequest, "форматирование не поддерживается"},
	FormattingTooComplex:   {http.StatusBadRequest, "форматирование слишком сложное"},
	PayloadTooLarge:        {http.StatusRequestEntityTooLarge, "тело запроса слишком велико"},
	InvalidFilter:          {http.StatusBadRequest, "недопустимый фильтр ленты"},
	InvalidQuery:           {http.StatusBadRequest, "недопустимый поисковый запрос"},
	InvalidCursor:          {http.StatusBadRequest, "недопустимый курсор"},
	CursorMismatch:         {http.StatusBadRequest, "курсор не соответствует запросу"},
	InvalidReaction:        {http.StatusBadRequest, "недопустимая реакция"},
	ReactionLimit:          {http.StatusConflict, "достигнут лимит реакций"},
	ProtectedContributions: {http.StatusConflict, "материалы защищены от изменения"},
	DiscussionsNotAllowed:  {http.StatusConflict, "обсуждение недоступно"},
	SpaceInactive:          {http.StatusConflict, "пространство неактивно"},
	MembershipEnded:        {http.StatusForbidden, "членство завершено"},
	InsufficientStorage:    {http.StatusInsufficientStorage, "недостаточно места для экспорта"},
	Unavailable:            {http.StatusServiceUnavailable, "сервис временно недоступен"},
	NotFound:               {http.StatusNotFound, "объект не найден"},
	Forbidden:              {http.StatusForbidden, "операция запрещена"},
	Unauthenticated:        {http.StatusUnauthorized, "требуется действующая сессия"},
	CSRFInvalid:            {http.StatusForbidden, "csrf-токен отсутствует или недействителен"},
}

// All возвращает полный каталог кодов в порядке design §14.5.
func All() []Code {
	return []Code{
		VisibilityRequired, InvalidVisibility, VisibilityIrreversible,
		PostTooLong, CommentTooLong, EmptyBody, InvalidUTF8, UnsafeLink,
		UnsupportedFormatting, FormattingTooComplex, PayloadTooLarge,
		InvalidFilter, InvalidQuery, InvalidCursor, CursorMismatch,
		InvalidReaction, ReactionLimit, ProtectedContributions,
		DiscussionsNotAllowed, SpaceInactive, MembershipEnded,
		InsufficientStorage, Unavailable, NotFound, Forbidden,
		Unauthenticated, CSRFInvalid,
	}
}

// IsKnown сообщает, входит ли код в согласованный каталог Family Feed.
func IsKnown(code Code) bool {
	_, ok := public[code]
	return ok
}

// PublicFor возвращает публичное представление известного кода.
func PublicFor(code Code) (Public, bool) {
	value, ok := public[code]
	return value, ok
}

// Error — ошибка доменного примитива. Она содержит только код; текст ошибки
// всегда статичен и не включает исходные данные.
type Error struct {
	Code Code
}

func (e *Error) Error() string {
	if value, ok := PublicFor(e.Code); ok {
		return value.Message
	}
	return "ошибка обработки"
}

// New создаёт ошибку с известным кодом. Неизвестный код заменяется на
// unavailable, чтобы наружу не попал незарегистрированный машинный код.
func New(code Code) *Error {
	if !IsKnown(code) {
		code = Unavailable
	}
	return &Error{Code: code}
}
