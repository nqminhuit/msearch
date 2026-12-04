package search

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestParseSnippet(t *testing.T) {
	for _, tt := range []struct {
		name, raw string
		want      []SnippetPart
	}{
		{"empty", "", nil},
		{"whitespace only", "  \n ", nil},
		{"highlight", "a \x01b\x02 c", []SnippetPart{{"a ", false}, {"b", true}, {" c", false}}},
		{"repeated highlights", "…xin \x01Mẹ\x02 hong, \x01Đức\x02 \x01Mẹ\x02…", []SnippetPart{
			{"…xin ", false}, {"Mẹ", true}, {" hong, ", false}, {"Đức", true}, {" ", false}, {"Mẹ", true}, {"…", false},
		}},
		{"whitespace collapses across lines", "Khổ 1\nCon \x01treo\x02\n\nmảnh", []SnippetPart{
			{"Khổ 1 Con ", false}, {"treo", true}, {" mảnh", false},
		}},
		{"trimmed edges", " \x01a\x02 ", []SnippetPart{{"a", true}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseSnippet(tt.raw); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("parseSnippet(%q) = %#v, want %#v", tt.raw, got, tt.want)
			}
		})
	}
}

func TestParseSnippetToleratesStrayMarkers(t *testing.T) {
	if got := (Result{Snippet: parseSnippet("a\x02b\x01c")}).SnippetText(); got != "abc" {
		t.Fatalf("SnippetText() = %q, want %q", got, "abc")
	}
}

func TestSnippetText(t *testing.T) {
	if got := (Result{Snippet: parseSnippet("x \x01y\x02 z")}).SnippetText(); got != "x y z" {
		t.Fatalf("SnippetText() = %q, want %q", got, "x y z")
	}
	if got := (Result{}).SnippetText(); got != "" {
		t.Fatalf("empty SnippetText() = %q, want empty", got)
	}
}

func TestMatchExpression(t *testing.T) {
	if got, want := matchExpression([]string{`alpha`, `b"eta`, `OR`}), `"alpha" AND "b""eta" AND "OR"`; got != want {
		t.Fatalf("MATCH expression = %s, want %s", got, want)
	}
}

func TestImmutablePoolAppliesPragmasToEveryConnection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.sqlite")
	writer, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	_, execErr := writer.ExecContext(t.Context(), "CREATE TABLE dummy (id INTEGER)")
	if err := errors.Join(execErr, writer.Close()); err != nil {
		t.Fatal(err)
	}
	db, err := openDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if got := db.Stats().MaxOpenConnections; got != 2 {
		t.Fatalf("max connections = %d, want 2", got)
	}
	for n := range 2 {
		conn, err := db.Conn(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close() // Keep both in use while verifying the pool limit.
		for pragma, want := range map[string]int{"cache_size": -4096, "mmap_size": 0, "query_only": 1} {
			var got int
			if err := conn.QueryRowContext(t.Context(), "PRAGMA "+pragma).Scan(&got); err != nil || got != want {
				t.Errorf("connection %d: %s = %d, %v; want %d", n+1, pragma, got, err, want)
			}
		}
		if _, err := conn.ExecContext(t.Context(), "PRAGMA query_only=OFF"); err != nil {
			t.Fatal(err)
		}
		// Even if query_only is disabled, the file itself was opened read-only.
		if _, err := conn.ExecContext(t.Context(), "INSERT INTO dummy VALUES (1)"); err == nil {
			t.Fatal("reader connection wrote to the file")
		}
	}
	i := &Index{db: db}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Millisecond)
	defer cancel()
	if _, err := i.Search(ctx, Query{Text: "Đức Mẹ"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("search waiting for a pooled connection: %v", err)
	}
	if stats := db.Stats(); stats.InUse != 2 || stats.WaitCount != 1 {
		t.Fatalf("unexpected pool stats: %+v", stats)
	}
}

const testAssetOrigin = "https://synthetic.invalid"

func TestDropFillers(t *testing.T) {
	for _, tt := range []struct {
		name    string
		in, out []string
	}{
		{"drops fillers", []string{"x", "sheet", "nhac", "pdf"}, []string{"x"}},
		{"keeps all-filler input", []string{"sheet", "nhac"}, []string{"sheet", "nhac"}},
		{"keeps plain word", []string{"x"}, []string{"x"}},
		{"keeps word order", []string{"nhac", "x"}, []string{"x"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := dropFillers(tt.in); !reflect.DeepEqual(got, tt.out) {
				t.Fatalf("dropFillers(%v) = %v, want %v", tt.in, got, tt.out)
			}
		})
	}
}

func TestAssetKindsTypes(t *testing.T) {
	for _, tt := range []struct {
		name string
		kind AssetKinds
		want []string
	}{
		{"image", AssetImage, []string{assetTypeImage}},
		{"pdf", AssetPDF, []string{assetTypePDF}},
		{"both", AssetImage | AssetPDF, []string{assetTypeImage, assetTypePDF}},
		{"page mode", 0, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.kind.types(); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("types() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestValidAssetRequiresSameOrigin(t *testing.T) {
	for _, tt := range []struct {
		name, url string
		want      bool
	}{
		{"same origin", testAssetOrigin + "/sheets/a.pdf", true},
		{"other origin", "https://evil.example/x.pdf", false},
		{"http on https origin", "http://synthetic.invalid/sheets/a.pdf", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := validAsset(Asset{URL: tt.url, Type: assetTypePDF}, testAssetOrigin); got != tt.want {
				t.Fatalf("validAsset(%q) = %v, want %v", tt.url, got, tt.want)
			}
		})
	}
}
