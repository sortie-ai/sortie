package auth

import (
	"strings"
	"testing"
)

func TestParseHost(t *testing.T) {
	t.Parallel()

	longest := strings.Repeat("a.", 126) + "a"

	tests := []struct {
		input    string
		wantName string
		wantOK   bool
	}{
		{"LocalHost.:7678", "localhost", true},
		{"127.0.0.1", "", true},
		{"[::1]:80", "", true},
		{"[::ffff:192.168.1.5]", "", true},
		{"0.0.0.0:7678", "", true},
		{"sortie.example.com", "sortie.example.com", true},
		{"my_service:7678", "my_service", true},
		{"127.1", "127.1", true},
		{longest, longest, true},
		{longest + "a", "", false},
		{"", "", false},
		{"localhost:abc", "", false},
		{"[localhost]:80", "", false},
		{"[127.0.0.1]", "", false},
		{"::1", "", false},
		{"[::1]80", "", false},
		{"[fe80::1%eth0]", "", false},
		{"sortie..example.com", "", false},
		{"sortie.example.com/x", "", false},
		{"\u212A.example.com", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			t.Parallel()

			name, ok := ParseHost(tt.input)

			if name != tt.wantName || ok != tt.wantOK {
				t.Errorf("ParseHost(%q) = %q, %t, want %q, %t", tt.input, name, ok, tt.wantName, tt.wantOK)
			}
		})
	}
}
