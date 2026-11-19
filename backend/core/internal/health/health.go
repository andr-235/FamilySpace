// Package health выполняет проверки зависимостей сервиса и формирует отчёт,
// общий для /readyz и /v1/status.
package health

import "context"

// Итоговые состояния отчёта.
const (
	StatusOK       = "ok"
	StatusDegraded = "degraded"
)

// Состояния одной проверки.
const (
	// CheckOK — зависимость проверена и доступна.
	CheckOK = "ok"
	// CheckFailed — проверка выполнена, зависимость недоступна.
	CheckFailed = "failed"
	// CheckNotIntegrated — проверка объявлена, но не реализована в этой сборке.
	CheckNotIntegrated = "not_integrated"
)

// Check — одна проверка зависимости. Пустой Probe означает, что проверка ещё не
// интегрирована: такая зависимость не может считаться доступной.
type Check struct {
	Name  string
	Probe func(context.Context) error
}

// Result — результат одной проверки в публичном ответе.
type Result struct {
	Name string `json:"name"`
	// State принимает значения ok, failed или not_integrated.
	State string `json:"state"`
	// Detail попадает в /v1/status, поэтому описание отказа не должно
	// содержать строк подключения, паролей и внутренних адресов.
	Detail string `json:"detail,omitempty"`
}

// Report — итог выполнения проверок.
type Report struct {
	Status string   `json:"status"`
	Checks []Result `json:"checks"`
}

// OK сообщает, подтверждена ли готовность.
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

// Pending объявляет зависимость, проверка которой появится в следующих задачах
// change. Состояние not_integrated никогда не считается успешным.
func Pending(name string) Check {
	return Check{Name: name}
}

// Evaluate выполняет проверки последовательно и формирует отчёт.
//
// Готовность подтверждается только интегрированной и пройденной проверкой:
// сборка без единой интегрированной проверки считается неготовой, поэтому
// отсутствие проверок не превращается в ложный успех.
func (c *Checker) Evaluate(ctx context.Context) Report {
	report := Report{Status: StatusOK, Checks: make([]Result, 0, len(c.checks))}
	integrated := 0
	failed := 0

	for _, check := range c.checks {
		result := Result{Name: check.Name}
		switch {
		case check.Probe == nil:
			result.State = CheckNotIntegrated
			result.Detail = "проверка не интегрирована в этой сборке"
		default:
			integrated++
			if err := check.Probe(ctx); err != nil {
				result.State = CheckFailed
				result.Detail = err.Error()
				failed++
			} else {
				result.State = CheckOK
			}
		}
		report.Checks = append(report.Checks, result)
	}

	if integrated == 0 || failed > 0 {
		report.Status = StatusDegraded
	}
	return report
}
