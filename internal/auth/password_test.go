package auth

import "testing"

const (
	composedPassword = "caf\u00e9 au lait at noon"
	libargon2Hash    = "$argon2id$v=19$m=19456,t=2,p=1$c29ydGllLXRlc3Qtc2FsdA$euOC+7funya3vR7vf85F+e/4snZv505GtDaU3hJu+nU"
)

func TestPasswordStoredForm(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		encoded  string
		password string
		want     bool
		wantErr  bool
	}{
		{name: "composed password", encoded: libargon2Hash, password: composedPassword, want: true},
		{name: "decomposed password", encoded: libargon2Hash, password: "cafe\u0301 au lait at noon", want: true},
		{name: "truncated hash", encoded: libargon2Hash[:len(libargon2Hash)-3], password: composedPassword, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := verifyPassword(tt.encoded, tt.password)

			if got != tt.want || (err != nil) != tt.wantErr {
				t.Errorf("verifyPassword(%q, %+q) = %t, %v, want %t, error %t", tt.encoded, tt.password, got, err, tt.want, tt.wantErr)
			}
		})
	}
}
