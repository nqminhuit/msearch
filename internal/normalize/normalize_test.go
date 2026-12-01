package normalize_test

import (
	"testing"

	"msearch/internal/normalize"
)

func TestText(t *testing.T) {
	for _, tt := range []struct {
		name, input, want string
	}{
		{"composed Duc Me", "Đức Mẹ", "duc me"},
		{"decomposed Duc Me", "Đu\u031b\u0301c Me\u0323", "duc me"},
		{"unaccented Duc Me", "duc me", "duc me"},
		{"composed Thanh Ca", "Thánh Ca", "thanh ca"},
		{"decomposed Thanh Ca", "Tha\u0301nh Ca", "thanh ca"},
		{"unaccented Thanh Ca", "thanh ca", "thanh ca"},
		{"mixed case", "ĐỨc mẸ tHáNh cA", "duc me thanh ca"},
		{"mixed punctuation", "(Thánh-Ca) 'Đức-Mẹ'—L’amour: Đức_Mẹ!", "thanh ca duc me l amour duc me"},
		{"whitespace", " \tĐức\r\n\u00a0\u2003Mẹ  ", "duc me"},
		{"letters and numbers", "Chương 2+３/Ⅳ♪漢字", "chuong 2 ３ ⅳ 漢字"},
		{"standalone marks", "\u0301A\u20ddB\u0903", "ab"},
		{"empty", "", ""},
		{"only whitespace", " \t\r\n\u00a0\u2003", ""},
		{"only non-tokens", " —♪'\u0301 ", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := normalize.Text(tt.input)
			if got != tt.want {
				t.Fatalf("Text(%q) = %q; want %q", tt.input, got, tt.want)
			}
			if again := normalize.Text(got); again != got {
				t.Errorf("Text(%q) = %q; want unchanged text", got, again)
			}
		})
	}
}
