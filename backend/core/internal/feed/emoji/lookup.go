package emoji

// Canonical возвращает каноническую fully-qualified форму точной официальной
// Unicode-последовательности. Второй результат сообщает, допустима ли
// последовательность как реакция.
func Canonical(sequence string) (string, bool) {
	canonical, ok := canonicalTable[sequence]
	return canonical, ok
}
