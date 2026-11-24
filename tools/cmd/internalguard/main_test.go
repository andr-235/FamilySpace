package main

import (
	"testing"
)

func TestDockerVolumePath(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "unix-путь", in: "/home/user/tools", want: "/home/user/tools"},
		{name: "windows-путь", in: `C:\repo\tools`, want: "C:/repo/tools"},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := dockerVolumePath(test.in); got != test.want {
				t.Fatalf("dockerVolumePath(%q) = %q, ожидалось %q", test.in, got, test.want)
			}
		})
	}
}

func TestIsJSON(t *testing.T) {
	t.Parallel()

	tests := []struct {
		value string
		want  bool
	}{
		{value: "application/json", want: true},
		{value: "application/json; charset=utf-8", want: true},
		{value: "application/problem+json", want: true},
		{value: "text/html; charset=utf-8", want: false},
		{value: "", want: false},
	}
	for _, test := range tests {
		if got := isJSON(test.value); got != test.want {
			t.Fatalf("isJSON(%q) = %t, ожидалось %t", test.value, got, test.want)
		}
	}
}
