package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"golang.org/x/term"

	"github.com/andr-235/familyspace/core/internal/config"
	"github.com/andr-235/familyspace/core/internal/database"
	"github.com/andr-235/familyspace/core/internal/ownerrecover"
)

// runOwnerRecover выполняет локальную аварийную команду. Пароль читается
// только из терминала или stdin без аргументов и переменных окружения; при
// вводе с терминала символы не отображаются.
func runOwnerRecover(args []string) int {
	if len(args) != 0 {
		fmt.Fprintln(os.Stderr, "owner-recover не принимает аргументов: пароль вводится интерактивно")
		return 2
	}

	cfg, err := config.Load(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "owner-recover: конфигурация некорректна")
		return 1
	}

	db, err := database.Open(cfg.DatabaseDSN)
	if err != nil {
		fmt.Fprintln(os.Stderr, "owner-recover: подключение к базе не настроено")
		return 1
	}
	defer db.Close()

	input := newPasswordInput(os.Stdin, os.Stderr)
	next, err := readConfirmedPassword(input)
	if err != nil {
		fmt.Fprintln(os.Stderr, "owner-recover: пароль не принят")
		return 1
	}

	service := ownerrecover.New(db.Pool())
	if _, err := service.Recover(context.Background(), next); err != nil {
		// Классификация не содержит пароля, хеша и значений запроса.
		switch {
		case errors.Is(err, ownerrecover.ErrNoOwner):
			fmt.Fprintln(os.Stderr, "owner-recover: текущий владелец не найден")
		case errors.Is(err, ownerrecover.ErrInvalidState):
			fmt.Fprintln(os.Stderr, "owner-recover: состояние владельца противоречиво; изменения не применены")
		case errors.Is(err, ownerrecover.ErrUnavailable):
			fmt.Fprintln(os.Stderr, "owner-recover: PostgreSQL недоступен; изменения не применены")
		default:
			fmt.Fprintln(os.Stderr, "owner-recover: пароль не изменён; изменения не применены")
		}
		return 1
	}

	fmt.Fprintln(os.Stdout, "owner-recover: пароль текущего владельца изменён; сессии и резервные коды отозваны")
	return 0
}

func readConfirmedPassword(input *passwordInput) (string, error) {
	first, err := input.Read("Новый пароль: ")
	if err != nil {
		return "", err
	}
	second, err := input.Read("Повторите пароль: ")
	if err != nil {
		return "", err
	}
	if first != second {
		return "", errors.New("пароли не совпадают")
	}
	return first, nil
}

// passwordInput читает секрет без эха с терминала. Если stdin не является
// терминалом (например, документированный запуск через pipe), читается строка
// без аргументов командной строки и без записи в shell history; ввод при этом
// не отображается, потому что поток не терминальный.
type passwordInput struct {
	file     *os.File
	out      io.Writer
	terminal bool
	reader   *bufio.Reader
}

func newPasswordInput(file *os.File, out io.Writer) *passwordInput {
	return &passwordInput{
		file:     file,
		out:      out,
		terminal: term.IsTerminal(int(file.Fd())),
		reader:   bufio.NewReader(file),
	}
}

func (p *passwordInput) Read(prompt string) (string, error) {
	if p.terminal {
		fmt.Fprint(p.out, prompt)
		value, err := term.ReadPassword(int(p.file.Fd()))
		fmt.Fprintln(p.out)
		if err != nil {
			return "", err
		}
		return string(value), nil
	}

	fmt.Fprint(p.out, prompt)
	value, err := p.reader.ReadString('\n')
	if err != nil && !(errors.Is(err, io.EOF) && value != "") {
		return "", err
	}
	value = trimLineEnding(value)
	return value, nil
}

func trimLineEnding(value string) string {
	if len(value) > 0 && value[len(value)-1] == '\n' {
		value = value[:len(value)-1]
	}
	if len(value) > 0 && value[len(value)-1] == '\r' {
		value = value[:len(value)-1]
	}
	return value
}
