package web

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"msearch/internal/index/snapshot"
	"msearch/internal/search"
)

const (
	logPathLimit = 200
	logQueryCap  = 200
	keyStatus    = "status"
	keyQ         = "q"
	keyPath      = "path"
)

var logFieldPattern = regexp.MustCompile(`(?:^| )(\w+)=("(?:[^"\\]|\\.)*"|[^ ]*)`)

func loggedHandler(buf *bytes.Buffer, find searchFunc) http.Handler {
	return logRequests(slog.New(slog.NewTextHandler(buf, nil)), newHandler(find, snapshot.Metadata{}))
}

// oneLogLine returns the only record written to buf, failing on zero or several lines.
func oneLogLine(t *testing.T, buf *bytes.Buffer) string {
	t.Helper()
	if buf.Len() == 0 {
		t.Fatal("no log line written")
	}
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("got %d log lines, want 1: %q", len(lines), buf.String())
	}
	return lines[0]
}

// logFields parses one text-handler record into unquoted values.
func logFields(t *testing.T, line string) map[string]string {
	t.Helper()
	fields := map[string]string{}
	for _, m := range logFieldPattern.FindAllStringSubmatch(line, -1) {
		v := m[2]
		if strings.HasPrefix(v, `"`) {
			u, err := strconv.Unquote(v)
			if err != nil {
				t.Fatalf("field %s=%s is not a quoted string: %v", m[1], v, err)
			}
			v = u
		}
		fields[m[1]] = v
	}
	return fields
}

func TestRequestLogSearchJSON(t *testing.T) {
	var buf bytes.Buffer
	h := loggedHandler(&buf, func(context.Context, search.Query) (search.Page, error) {
		return search.Page{Page: 2, Results: make([]search.Result, 3)}, nil
	})
	wantStatus(t, get(h, "/search?q="+url.QueryEscape("Đức Mẹ")+"&format=json&categories=images&pageno=2"), http.StatusOK)
	line := oneLogLine(t, &buf)
	for _, want := range []string{
		"msg=request method=GET path=/search status=200",
		"duration_ms=",
		"format=json categories=images pageno=2 results=3",
		`q="Đức Mẹ"`,
	} {
		if !strings.Contains(line, want) {
			t.Errorf("log line %q missing %q", line, want)
		}
	}
}

func TestRequestLogEscapesLineInjection(t *testing.T) {
	var buf bytes.Buffer
	h := loggedHandler(&buf, func(context.Context, search.Query) (search.Page, error) {
		return search.Page{}, nil
	})
	const raw = "a\nlevel=ERROR msg=forged\r\u2028 b c"
	get(h, "/search?q="+url.QueryEscape(raw)+"&format=json")
	line := oneLogLine(t, &buf)
	if strings.ContainsAny(buf.String(), "\r\u2028") {
		t.Fatalf("raw control separator in output: %q", buf.String())
	}
	if got := logFields(t, line)[keyQ]; got != raw {
		t.Errorf("logged q = %q, want %q", got, raw)
	}
}

func TestRequestLogCapsQueryAndPath(t *testing.T) {
	var buf bytes.Buffer
	h := loggedHandler(&buf, func(context.Context, search.Query) (search.Page, error) {
		t.Fatal("backend called for over-long query")
		return search.Page{}, nil
	})
	long := strings.Repeat("é", 300)
	wantStatus(t, get(h, "/search?q="+url.QueryEscape(long)+"&format=json"), http.StatusBadRequest)
	q := logFields(t, oneLogLine(t, &buf))[keyQ]
	if n := utf8.RuneCountInString(q); n != logQueryCap || !utf8.ValidString(q) {
		t.Errorf("logged q has %d runes (valid UTF-8: %v), want %d", n, utf8.ValidString(q), logQueryCap)
	}

	buf.Reset()
	wantStatus(t, get(h, "/"+strings.Repeat("a", 300)), http.StatusNotFound)
	if p := logFields(t, oneLogLine(t, &buf))[keyPath]; len(p) != logPathLimit {
		t.Errorf("logged path has %d bytes, want %d", len(p), logPathLimit)
	}
}

func TestRequestLogHealth(t *testing.T) {
	var buf bytes.Buffer
	h := loggedHandler(&buf, func(context.Context, search.Query) (search.Page, error) {
		return search.Page{}, nil
	})
	wantStatus(t, get(h, "/healthz"), http.StatusOK)
	wantStatus(t, get(h, "/readyz"), http.StatusOK)
	if buf.Len() != 0 {
		t.Fatalf("healthy probes logged: %q", buf.String())
	}

	buf.Reset()
	wantStatus(t, get(loggedHandler(&buf, nil), "/readyz"), http.StatusServiceUnavailable)
	line := oneLogLine(t, &buf)
	if !strings.Contains(line, "level=WARN") || logFields(t, line)[keyStatus] != "503" {
		t.Errorf("readyz failure line = %q, want WARN with status=503", line)
	}
}

func TestRequestLogFailuresOmitDetails(t *testing.T) {
	t.Run("invalid page", func(t *testing.T) {
		var buf bytes.Buffer
		h := loggedHandler(&buf, func(context.Context, search.Query) (search.Page, error) {
			t.Fatal("backend called for invalid page")
			return search.Page{}, nil
		})
		wantStatus(t, get(h, "/search?q=x&format=json&pageno=0"), http.StatusBadRequest)
		fields := logFields(t, oneLogLine(t, &buf))
		if fields[keyQ] != "x" {
			t.Errorf("logged q = %q, want x", fields[keyQ])
		}
		for _, key := range []string{"pageno", "error"} {
			if _, ok := fields[key]; ok {
				t.Errorf("unexpected %s key in %v", key, fields)
			}
		}
	})
	t.Run("backend error hides text", func(t *testing.T) {
		var buf bytes.Buffer
		h := loggedHandler(&buf, func(context.Context, search.Query) (search.Page, error) {
			return search.Page{}, errors.New("SELECT private_field FROM private_table: /private/path")
		})
		wantStatus(t, get(h, searchXJSON), http.StatusServiceUnavailable)
		line := oneLogLine(t, &buf)
		if strings.Contains(line, "private") || !strings.Contains(line, "level=WARN") {
			t.Errorf("backend failure line = %q", line)
		}
	})
	t.Run("timeout", func(t *testing.T) {
		var buf bytes.Buffer
		h := loggedHandler(&buf, func(ctx context.Context, _ search.Query) (search.Page, error) {
			<-ctx.Done()
			return search.Page{}, ctx.Err()
		})
		wantStatus(t, get(h, searchXJSON), http.StatusGatewayTimeout)
		if got := logFields(t, oneLogLine(t, &buf))[keyStatus]; got != "504" {
			t.Errorf("logged status = %q, want 504", got)
		}
	})
}

func TestRequestLogOmitsClientData(t *testing.T) {
	var buf bytes.Buffer
	h := loggedHandler(&buf, func(context.Context, search.Query) (search.Page, error) {
		return search.Page{}, nil
	})
	r := httptest.NewRequest(http.MethodGet, searchXJSON, nil)
	r.RemoteAddr = "203.0.113.7:1234"
	r.Header.Set("User-Agent", "secret-agent")
	h.ServeHTTP(httptest.NewRecorder(), r)
	line := oneLogLine(t, &buf)
	for _, secret := range []string{"203.0.113.7", "secret-agent"} {
		if strings.Contains(line, secret) {
			t.Errorf("log line %q contains %q", line, secret)
		}
	}
}

func TestRequestLogHTMLRouteHasBaseFieldsOnly(t *testing.T) {
	var buf bytes.Buffer
	h := loggedHandler(&buf, func(context.Context, search.Query) (search.Page, error) {
		return search.Page{}, nil
	})
	wantStatus(t, get(h, "/?q=hello"), http.StatusOK)
	fields := logFields(t, oneLogLine(t, &buf))
	if fields[keyPath] != "/" || fields[keyStatus] != "200" {
		t.Errorf("fields = %v, want path=/ and status=200", fields)
	}
	for _, key := range []string{keyQ, "format", "results"} {
		if _, ok := fields[key]; ok {
			t.Errorf("unexpected %s key in HTML route record %v", key, fields)
		}
	}
}

func TestRequestLogPOSTForm(t *testing.T) {
	var buf bytes.Buffer
	h := loggedHandler(&buf, func(context.Context, search.Query) (search.Page, error) {
		return search.Page{}, nil
	})
	wantStatus(t, postSearch(h, "/search", "q=tu+body&format=json", formMediaType), http.StatusOK)
	fields := logFields(t, oneLogLine(t, &buf))
	if fields["method"] != http.MethodPost || fields[keyQ] != "tu body" {
		t.Errorf("fields = %v, want method=POST and q=\"tu body\"", fields)
	}
}

func TestRequestLogNilLoggerServesHealth(t *testing.T) {
	wantStatus(t, get(New(nil, nil), "/healthz"), http.StatusOK)
}

func TestRequestLogCanceledSearch(t *testing.T) {
	var buf bytes.Buffer
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h := loggedHandler(&buf, func(context.Context, search.Query) (search.Page, error) {
		cancel()
		<-ctx.Done()
		return search.Page{}, context.Canceled
	})
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(ctx, http.MethodGet, searchXJSON, nil))
	fields := logFields(t, oneLogLine(t, &buf))
	if fields["canceled"] != "true" || fields[keyStatus] != "0" {
		t.Errorf("fields = %v, want canceled=true and status=0", fields)
	}
}

func TestClip(t *testing.T) {
	for _, tt := range []struct {
		in   string
		n    int
		want string
	}{
		{"", 5, ""},
		{"abc", 0, ""},
		{"ééé", 2, "éé"},
		{"abc", 10, "abc"},
	} {
		if got := clip(tt.in, tt.n); got != tt.want {
			t.Errorf("clip(%q, %d) = %q, want %q", tt.in, tt.n, got, tt.want)
		}
	}
}
