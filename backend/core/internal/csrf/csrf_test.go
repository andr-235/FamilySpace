package csrf

import (
	"strings"
	"testing"
	"time"
)

func testIssuer(t *testing.T, now func() time.Time) *Issuer {
	t.Helper()
	issuer, err := NewIssuer()
	if err != nil {
		t.Fatalf("NewIssuer() вернул ошибку: %v", err)
	}
	issuer.now = now
	return issuer
}

func TestIssueAndVerify(t *testing.T) {
	t.Parallel()

	issuer := testIssuer(t, time.Now)
	value, token, err := issuer.Issue()
	if err != nil {
		t.Fatalf("Issue() вернул ошибку: %v", err)
	}
	if value == "" || token == "" {
		t.Fatal("Issue() вернул пустую пару")
	}
	if strings.Contains(value, token) || strings.Contains(token, value) {
		t.Fatal("токен и cookie не различаются")
	}
	if err := issuer.Verify(value, token); err != nil {
		t.Fatalf("Verify() отклонил собственную пару: %v", err)
	}
}

func TestVerifyRejectsForeignAndTamperedValues(t *testing.T) {
	t.Parallel()

	issuer := testIssuer(t, time.Now)
	value, token, err := issuer.Issue()
	if err != nil {
		t.Fatalf("Issue() вернул ошибку: %v", err)
	}
	_, otherToken, err := issuer.Issue()
	if err != nil {
		t.Fatalf("Issue() вернул ошибку: %v", err)
	}

	tests := []struct {
		name  string
		value string
		token string
	}{
		{name: "пустые значения"},
		{name: "чужой токен", value: value, token: otherToken},
		{name: "чужое значение cookie", value: strings.SplitN(value, ".", 2)[0] + ".1", token: token},
		{name: "токен без base64", value: value, token: "***"},
		{name: "значение без времени", value: strings.SplitN(value, ".", 2)[0], token: token},
		{name: "null вместо значения", value: "null", token: token},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if err := issuer.Verify(test.value, test.token); err == nil {
				t.Fatal("Verify() принял недопустимую пару")
			}
		})
	}
}

func TestVerifyRejectsExpiredAndFutureValues(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	current := base
	issuer := testIssuer(t, func() time.Time { return current })

	value, token, err := issuer.Issue()
	if err != nil {
		t.Fatalf("Issue() вернул ошибку: %v", err)
	}

	current = base.Add(TTL - time.Second)
	if err := issuer.Verify(value, token); err != nil {
		t.Fatalf("пара отклонена внутри срока: %v", err)
	}

	current = base.Add(TTL + time.Second)
	if err := issuer.Verify(value, token); err == nil {
		t.Fatal("просроченная пара принята")
	}

	current = base.Add(-2 * clockSkew)
	if err := issuer.Verify(value, token); err == nil {
		t.Fatal("пара из будущего принята")
	}
}

func TestNewIssuerWithClock(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	current := base
	issuer, err := NewIssuerWithClock(func() time.Time { return current })
	if err != nil {
		t.Fatalf("NewIssuerWithClock() вернул ошибку: %v", err)
	}

	value, token, err := issuer.Issue()
	if err != nil {
		t.Fatalf("Issue() вернул ошибку: %v", err)
	}
	current = base.Add(TTL + time.Second)
	if err := issuer.Verify(value, token); err == nil {
		t.Fatal("пара с заданными часами не истекла")
	}
}

func TestIssuerKeyIsPerProcess(t *testing.T) {
	t.Parallel()

	now := time.Now
	first := testIssuer(t, now)
	second := testIssuer(t, now)

	value, token, err := first.Issue()
	if err != nil {
		t.Fatalf("Issue() вернул ошибку: %v", err)
	}
	if err := second.Verify(value, token); err == nil {
		t.Fatal("пара принята издателем с другим ключом")
	}
}
