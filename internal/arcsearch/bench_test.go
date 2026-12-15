package arcsearch

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

const benchDocs = 2000

// benchContent returns about 6 KB of invented HTML with headings, paragraphs and a code block.
func benchContent(i int) string {
	var b strings.Builder
	b.WriteString("<main>")
	for s := range 6 {
		fmt.Fprintf(&b, "<h2>Section %d of document %d</h2>", s, i)
		for p := range 8 {
			fmt.Fprintf(&b, "<p>Paragraph %d.%d describes term%04d and handler_%d with value%d and more synthetic words.</p>",
				s, p, (i+p*31)%5000, i%97, (i*s+p)%1000)
		}
		fmt.Fprintf(&b, "<pre>func run%d(arg%d int) error { return nil }</pre>", i, s)
	}
	b.WriteString("</main>")
	return b.String()
}

func BenchmarkBuild(b *testing.B) {
	docs := make([]testDoc, 0, benchDocs)
	for i := range benchDocs {
		docs = append(docs, tdoc(fmt.Sprintf("bench-doc-%d", i), fmt.Sprintf("Synthetic benchmark document %d", i), benchContent(i)))
	}
	dir := makeArchive(b, docs...)
	b.ResetTimer()
	var art Artifact
	for i := range b.N {
		var err error
		art, err = Build(b.Context(), dir, filepath.Join(dir, fmt.Sprintf("index-%d.sqlite", i)))
		if err != nil {
			b.Fatalf("Build: %v", err)
		}
	}
	if art.DocumentCount != benchDocs {
		b.Fatalf("DocumentCount = %d, want %d", art.DocumentCount, benchDocs)
	}
	b.ReportMetric(float64(art.Size), "snapshot-bytes")
	b.ReportMetric(float64(art.DocumentCount), "docs")
}
