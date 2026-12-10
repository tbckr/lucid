package caldav

import (
	"regexp"
	"strings"
	"testing"
)

func TestItemColor(t *testing.T) {
	t.Parallel()
	tests := []struct{ in, want string }{
		// Names, case-insensitive and trimmed.
		{"DarkTurquoise", "#00ced1"},
		{" teal ", "#008080"},
		{"GREY", "#808080"},
		{"SteelBlue", "#4682b4"},
		{"rebeccapurple", "#663399"},
		// Six-digit hex, any case.
		{"#FF6600", "#ff6600"},
		{"#ff6600", "#ff6600"},
		{" #09AFaf ", "#09afaf"},
		// Everything else counts as absent.
		{"#abc", ""},
		{"#ff660080", ""},
		{"#00ff6600", ""}, // fits in 24 bits: only its length rules it out
		{"ff6600", ""},
		{"#ff66zz", ""},
		{"#+12345", ""},
		{"#", ""},
		{"rgb(1,2,3)", ""},
		{"transparent", ""},
		{"currentcolor", ""},
		{"", ""},
		{"   ", ""},
	}
	for _, tt := range tests {
		in, want := tt.in, tt.want
		t.Run(in, func(t *testing.T) {
			t.Parallel()
			if got := itemColor(in); got != want {
				t.Fatalf("itemColor(%q) = %q; want %q", in, got, want)
			}
		})
	}
}

func TestCSSColorNames(t *testing.T) {
	t.Parallel()
	if got := len(cssColorNames); got != 148 {
		t.Errorf("len(cssColorNames) = %d; want 148 (147 CSS3 names + rebeccapurple)", got)
	}
	hex := regexp.MustCompile(`^#[0-9a-f]{6}$`)
	for name, value := range cssColorNames {
		if name != strings.ToLower(name) {
			t.Errorf("name %q is not lower-case", name)
		}
		if !hex.MatchString(value) {
			t.Errorf("%s = %q; want #rrggbb in lower-case", name, value)
		}
		if got := itemColor(strings.ToUpper(name)); got != value {
			t.Errorf("itemColor(%q) = %q; want %q", strings.ToUpper(name), got, value)
		}
	}
}
