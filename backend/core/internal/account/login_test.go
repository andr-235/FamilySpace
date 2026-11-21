package account

import "testing"

func TestNormalizeLogin(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		value     string
		want      string
		wantValid bool
	}{
		{name: "нижний регистр и пробелы", value: "  Owner.Name  ", want: "owner.name", wantValid: true},
		{name: "минимальная длина", value: "abc", want: "abc", wantValid: true},
		{name: "максимальная длина", value: "a234567890123456789012345678901234567890123456789012345678901234", want: "a234567890123456789012345678901234567890123456789012345678901234", wantValid: true},
		{name: "цифры и разделители", value: "user_1-test", want: "user_1-test", wantValid: true},
		{name: "короче минимума", value: "ab", want: "ab"},
		{name: "длиннее максимума", value: "a2345678901234567890123456789012345678901234567890123456789012345", want: "a2345678901234567890123456789012345678901234567890123456789012345"},
		{name: "кириллица", value: "владелец", want: "владелец"},
		{name: "пробел внутри", value: "user name", want: "user name"},
		{name: "собака", value: "user@example", want: "user@example"},
		{name: "пустой", value: "   ", want: ""},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			got, valid := NormalizeLogin(test.value)
			if got != test.want {
				t.Fatalf("NormalizeLogin(%q) = %q, ожидалось %q", test.value, got, test.want)
			}
			if valid != test.wantValid {
				t.Fatalf("NormalizeLogin(%q) valid = %t, ожидалось %t", test.value, valid, test.wantValid)
			}
		})
	}
}
