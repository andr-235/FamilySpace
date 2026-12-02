// Package emoji предоставляет зафиксированную таблицу Unicode-последовательностей,
// допустимых как реакции Family Feed.
//
//go:generate go run ../../../cmd/emoji-table -source testdata/emoji-test.txt -output table.go -data table.txt
package emoji
