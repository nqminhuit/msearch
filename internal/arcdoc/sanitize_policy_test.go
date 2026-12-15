package arcdoc

import (
	"regexp"
	"strings"
	"testing"
)

const policyHost = "e.example"

func TestPolicyDropsRemoteImgSrc(t *testing.T) {
	out := string(policy.SanitizeBytes([]byte(`<img src="https://` + policyHost + `/x.png" alt="x">`)))
	if strings.Contains(out, policyHost) || strings.Contains(out, "src=") {
		t.Fatalf("policy kept remote img src: %s", out)
	}
}

func TestPolicyDropsUnsafeLinkHrefs(t *testing.T) {
	cases := map[string]string{
		"javascript scheme": `<a href="javascript:alert(1)">j</a>`,
		"protocol relative": `<a href="//` + policyHost + `/">p</a>`,
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			if out := string(policy.SanitizeBytes([]byte(in))); strings.Contains(out, "href") {
				t.Fatalf("policy kept href: %s", out)
			}
		})
	}
}

func TestRelativeSrcPattern(t *testing.T) {
	checkPattern(t, relativeSrcPattern, []string{"img/a.png", "./a.png", "../a.png", "a.png?x=1", "a%20b.png", "/abs/a.png"},
		[]string{"https://x", "//x", `/\x`, "data:x", "javascript:x", `\x`, `\\x`, " //x", "\t//x"})
}

func TestHrefPattern(t *testing.T) {
	checkPattern(t, hrefPattern, []string{"https://example.org/a", "mailto:a@example.org", "guide/setup.html#install", "#frag", "/p", "x.html?q"},
		[]string{"//x", `\x`, `\\x`, `/\x`, " //x"})
}

func checkPattern(t *testing.T, re *regexp.Regexp, accept, reject []string) {
	t.Helper()
	for _, s := range accept {
		if !re.MatchString(s) {
			t.Errorf("pattern rejects %q, want accept", s)
		}
	}
	for _, s := range reject {
		if re.MatchString(s) {
			t.Errorf("pattern accepts %q, want reject", s)
		}
	}
}
