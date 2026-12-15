package arcdoc

import (
	"slices"
	"strings"
	"testing"
)

func TestPlainTextKeepsHeadingsCodeAndTableCells(t *testing.T) {
	doc, err := FromHTML(readFixture(t, htmlFixtures+fixtureIndex), Rules{Content: mustSelectors(t, selectorMain), Fallback: nameIndex})
	if err != nil {
		t.Fatalf("FromHTML: %v", err)
	}
	text, err := PlainText(doc.HTML)
	if err != nil {
		t.Fatalf("PlainText: %v", err)
	}
	if want := []string{indexTitle, "Usage", "Limits"}; !slices.Equal(text.Headings, want) {
		t.Fatalf("Headings = %q, want %q", text.Headings, want)
	}
	if len(text.Code) != 2 {
		t.Fatalf("Code = %q, want the block and the inline code", text.Code)
	}
	const block = "func Hello() string {\n\tif true {\n\t\treturn \"hi\"\n\t}\n}"
	if !strings.HasPrefix(text.Code[0], block) {
		t.Fatalf("code block = %q, want it to start with indentation intact", text.Code[0])
	}
	if text.Code[1] != "go test ./..." {
		t.Fatalf("inline code = %q", text.Code[1])
	}
	for _, want := range []string{indexTitle, "Usage", "go test ./...", block, "Name\tValue", "alpha\t1\t2"} {
		if !strings.Contains(text.Body, want) {
			t.Errorf("Body lacks %q:\n%s", want, text.Body)
		}
	}
	if strings.Contains(text.Body, "<") || strings.Contains(text.Body, "&") {
		t.Errorf("Body keeps markup or entities:\n%s", text.Body)
	}
}
