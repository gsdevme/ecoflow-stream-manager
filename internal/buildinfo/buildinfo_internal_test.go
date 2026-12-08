package buildinfo

import "testing"

func TestOrDev(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty stamp falls back to dev", in: "", want: "dev"},
		{name: "release tag is kept", in: "v1.2.3", want: "v1.2.3"},
		{name: "dev is kept", in: "dev", want: "dev"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := orDev(tt.in); got != tt.want {
				t.Errorf("orDev(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
