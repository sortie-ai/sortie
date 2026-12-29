package storage

import (
	"errors"
	"strings"
	"testing"
)

func TestPrincipalNameKey(t *testing.T) {
	t.Parallel()

	longest := "a" + strings.Repeat("b", 253)
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{name: "one letter", input: "a", want: "a"},
		{name: "starts with a digit", input: "7x", want: "7x"},
		{name: "every allowed character", input: "Alice.Smith+ops@example-1_x", want: "alice.smith+ops@example-1_x"},
		{name: "contains a reserved name", input: "localhost", want: "localhost"},
		{name: "254 characters", input: longest, want: longest},
		{name: "empty", input: "", wantErr: true},
		{name: "255 characters", input: longest + "b", wantErr: true},
		{name: "starts with a dot", input: ".alice", wantErr: true},
		{name: "starts with an underscore", input: "_x", wantErr: true},
		{name: "space", input: "al ice", wantErr: true},
		{name: "slash", input: "a/b", wantErr: true},
		{name: "non-ASCII letter", input: "zoé", wantErr: true},
		{name: "reserved local", input: "local", wantErr: true},
		{name: "reserved host in mixed case", input: "Host", wantErr: true},
		{name: "reserved network in upper case", input: "NETWORK", wantErr: true},
		{name: "reserved sortie", input: "Sortie", wantErr: true},
		{name: "reserved system", input: "system", wantErr: true},
		{name: "admin is not reserved", input: "admin", want: "admin"},
		{name: "Kelvin sign that lower-cases to k", input: "\u212Aelvin", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := PrincipalNameKey(tt.input)

			if got != tt.want {
				t.Errorf("PrincipalNameKey(%q) = %q, want %q", tt.input, got, tt.want)
			}
			if !tt.wantErr {
				if err != nil {
					t.Errorf("PrincipalNameKey(%q) error = %v, want nil", tt.input, err)
				}
				return
			}
			if !errors.Is(err, ErrPrincipalName) {
				t.Fatalf("PrincipalNameKey(%q) error = %v, want %v", tt.input, err, ErrPrincipalName)
			}
			if tt.input != "" && strings.Contains(err.Error(), tt.input) {
				t.Errorf("PrincipalNameKey(%q) error = %q, want one without the name", tt.input, err)
			}
		})
	}
}
