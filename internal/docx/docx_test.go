package docx

import (
	"archive/zip"
	"bytes"
	"errors"
	"strconv"
	"strings"
	"testing"
)

const wordNS = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"`

// build makes a .docx-shaped zip from name → contents.
func build(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func doc(body string) string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?><w:document ` + wordNS + `><w:body>` + body + `</w:body></w:document>`
}

func TestTextParagraphsHeadingsListsBreaks(t *testing.T) {
	data := build(t, map[string]string{
		"[Content_Types].xml": `<Types/>`,
		"word/document.xml": doc(
			`<w:p><w:pPr><w:pStyle w:val="Title"/></w:pPr><w:r><w:t>On Pager Fatigue</w:t></w:r></w:p>` +
				`<w:p><w:pPr><w:pStyle w:val="Heading2"/></w:pPr><w:r><w:t>Why it matters</w:t></w:r></w:p>` +
				`<w:p><w:r><w:t xml:space="preserve">First line, </w:t></w:r><w:r><w:t>same paragraph.</w:t></w:r></w:p>` +
				`<w:p><w:r><w:t>Before</w:t><w:br/><w:t>after a break</w:t><w:tab/><w:t>tabbed</w:t></w:r></w:p>` +
				`<w:p><w:pPr><w:numPr><w:ilvl w:val="0"/><w:numId w:val="1"/></w:numPr></w:pPr><w:r><w:t>A list item</w:t></w:r></w:p>` +
				`<w:p></w:p>` +
				`<w:p><w:r><w:t>Fish &amp; chips &lt;3</w:t></w:r></w:p>`),
	})
	got, err := Text(data)
	if err != nil {
		t.Fatal(err)
	}
	want := "# On Pager Fatigue\n\n## Why it matters\n\nFirst line, same paragraph.\n\nBefore\nafter a break\ttabbed\n\n- A list item\n\nFish & chips <3"
	if got != want {
		t.Fatalf("got:\n%q\nwant:\n%q", got, want)
	}
}

func TestTextIgnoresOtherParts(t *testing.T) {
	inner := build(t, map[string]string{"word/document.xml": doc(`<w:p><w:r><w:t>hidden inner text</w:t></w:r></w:p>`)})
	data := build(t, map[string]string{
		"word/document.xml":          doc(`<w:p><w:r><w:t>Visible.</w:t></w:r></w:p>`),
		"word/embeddings/inner.docx": string(inner),
		"word/footnotes.xml":         doc(`<w:p><w:r><w:t>footnote text</w:t></w:r></w:p>`),
	})
	got, err := Text(data)
	if err != nil {
		t.Fatal(err)
	}
	if got != "Visible." {
		t.Fatalf("got %q", got)
	}
}

func TestTextRejectsNonDocx(t *testing.T) {
	cases := map[string][]byte{
		"empty":           nil,
		"plain text":      []byte("just some text pretending to be a docx file"),
		"pdf renamed":     []byte("%PDF-1.7\n%âãÏÓ\n1 0 obj"),
		"zip without doc": build(t, map[string]string{"hello.txt": "hi"}),
	}
	for name, data := range cases {
		if _, err := Text(data); !errors.Is(err, ErrNotDocx) {
			t.Errorf("%s: err = %v, want ErrNotDocx", name, err)
		}
	}
}

func TestTextRejectsOversizeFile(t *testing.T) {
	data := append([]byte("PK\x03\x04"), make([]byte, MaxFile)...)
	if _, err := Text(data); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
}

func TestTextRejectsTooManyEntries(t *testing.T) {
	files := map[string]string{"word/document.xml": doc(`<w:p><w:r><w:t>x</w:t></w:r></w:p>`)}
	for i := 0; i < MaxEntries; i++ {
		files["junk/"+strconv.Itoa(i)] = ""
	}
	if _, err := Text(build(t, files)); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
}

func TestTextRejectsZipBomb(t *testing.T) {
	// 40 MB of one character compresses to a few tens of KB.
	big := doc(`<w:p><w:r><w:t>` + strings.Repeat("a", 40<<20) + `</w:t></w:r></w:p>`)
	data := build(t, map[string]string{"word/document.xml": big})
	if len(data) > MaxFile {
		t.Fatalf("fixture too large to test the bomb path: %d", len(data))
	}
	if _, err := Text(data); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
}

func TestTextRejectsLyingSizeHeader(t *testing.T) {
	// A header that claims a tiny uncompressed size must not let a
	// large stream through.
	body := []byte(doc(`<w:p><w:r><w:t>` + strings.Repeat("b", 30<<20) + `</w:t></w:r></w:p>`))
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.CreateRaw(&zip.FileHeader{
		Name:               "word/document.xml",
		Method:             zip.Store,
		CompressedSize64:   uint64(len(body)),
		UncompressedSize64: 100,
		CRC32:              0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Text(buf.Bytes()); err == nil {
		t.Fatal("a lying size header was accepted")
	}
}

func TestTextRejectsTextOverLimit(t *testing.T) {
	// Under the XML cap, over the text cap.
	para := `<w:p><w:r><w:t>` + strings.Repeat("c", 1000) + `</w:t></w:r></w:p>`
	data := build(t, map[string]string{"word/document.xml": doc(strings.Repeat(para, (MaxText/1000)+10))})
	if _, err := Text(data); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
}

func TestTextEmptyDocument(t *testing.T) {
	data := build(t, map[string]string{"word/document.xml": doc(`<w:p></w:p>`)})
	if _, err := Text(data); !errors.Is(err, ErrNoText) {
		t.Fatalf("err = %v, want ErrNoText", err)
	}
}
