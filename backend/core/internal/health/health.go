// Package health выполняет проверки зависимостей сервиса и формирует отчёт,
// общий для /readyz и /v1/status.
package health

import (
	"context"
	"errors"
)

// Итоговые состояния отчёта.
const (
	StatusOK       = "ok"
	StatusDegraded = "degraded"
)

// ErrNotImplemented возвращает проверка, которая объявлена, но ещё не имеет
// реализации в этой сборке.
var ErrNotImplemented = errors.New("проверка не реализована в этой сборке")

// Check — одна проверка зависимости: имя для ответа и функция выполнения.
type Check struct {
	Name  string
	Probe func(context.Context) error
}

// Result — результат одной проверки в публичном ответе.
type Result struct {
	Name string `json:"name"`
	OK   bool   `json:"ok"`
	// Detail попадает в /v1/status, поэтому описание отказа не должно
	// содержать строк подключения, паролей и внутренних адресов.
	Detail string `json:"detail,omitempty"`
}

// Report — итог выполнения проверок.
type Report struct {
	Status string   `json:"status"`
	Checks []Result `json:"checks"`
}

// OK сообщает, пройдены ли все проверки.
func (r Report) OK() bool {
	return r.Status == StatusOK
}

// Checker выполняет набор проверок.
type Checker struct {
	checks []Check
}

// NewChecker создаёт набор проверок; порядок сохраняется в ответе.
func NewChecker(checks ...Check) *Checker {
	return &Checker{checks: checks}
}

// Pending объявляет зависимость, проверка которой появится в следующих
// задачах change. Такая проверка никогда не считается пройденной.
func Pending(name string) Check {
	return Check{
		Name: name,
		Probe: func(context.Context) error {
			return ErrNotImplemented
		},
	}
}

// Evaluate выполняет проверки последовательно и формирует отчёт.
func (c *Checker) Evaluate(ctx context.Context) Report {
	report := Report{Status: StatusOK, Checks: make([]Result, 0, len(c.checks))}
	for _, check := range c.checks {
		result := Result{Name: check.Name, OK: true}
		if err := check.Probe(ctx); err != nil {
			result.OK = false
			result.Detail = err.Error()
			report.Status = StatusDegraded
		}
		report.Checks = append(report.Checks, result)
	}
	return report
}
