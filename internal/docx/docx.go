// Package docx extracts the text of a Word (.docx) document as light
// Markdown: paragraphs, headings and list items, nothing else. It is
// used to gather an author's own writing for the voice builder, so the
// text is kept as written; formatting, comments, footnotes, headers,
// embedded objects and every other part of the package are ignored.
//
// The input is untrusted. Only the standard library is used
// (archive/zip, encoding/xml, which does not expand external or custom
// entities), and every size is capped: the file, the number of zip
// entries, the bytes decompressed from the main part (read through a
// limit, so a header that understates its size can't get past it) and
// the text produced.
package docx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"strings"
)

const (
	// MaxFile caps the uploaded .docx.
	MaxFile = 5 << 20
	// MaxEntries caps the number of parts in the zip.
	MaxEntries = 2000
	// MaxText caps the extracted text.
	MaxText = 2 << 20
	// maxXML caps the decompressed word/document.xml.
	maxXML = 20 << 20
)

var (
	// ErrNotDocx means the data isn't a Word document.
	ErrNotDocx = errors.New("not a Word (.docx) document")
	// ErrTooLarge means a size limit was hit.
	ErrTooLarge = errors.New("document too large")
	// ErrNoText means the document has no text.
	ErrNoText = errors.New("document has no text")
)

const mainPart = "word/document.xml"

// Text returns the document's text as Markdown paragraphs separated by
// a blank line.
func Text(data []byte) (string, error) {
	if len(data) > MaxFile {
		return "", ErrTooLarge
	}
	if !bytes.HasPrefix(data, []byte("PK\x03\x04")) {
		return "", ErrNotDocx
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", ErrNotDocx
	}
	if len(zr.File) > MaxEntries {
		return "", ErrTooLarge
	}
	var part *zip.File
	for _, f := range zr.File {
		if f.Name == mainPart {
			part = f
			break
		}
	}
	if part == nil {
		return "", ErrNotDocx
	}
	if part.UncompressedSize64 > maxXML {
		return "", ErrTooLarge
	}
	rc, err := part.Open()
	if err != nil {
		return "", ErrNotDocx
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, maxXML+1))
	if err != nil {
		// Includes a checksum or size mismatch from a forged header.
		return "", ErrNotDocx
	}
	if len(raw) > maxXML {
		return "", ErrTooLarge
	}
	return parse(raw)
}

// parse walks document.xml. Element names are matched on their local
// part; Word always uses the wordprocessingml namespace for these.
func parse(raw []byte) (string, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	var (
		paras   []string
		total   int
		cur     strings.Builder
		prefix  string
		inPara  bool
		inText  bool
		inProps bool
	)
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", ErrNotDocx
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "p":
				inPara, prefix = true, ""
				cur.Reset()
			case "pPr":
				inProps = true
			case "pStyle":
				if inProps {
					prefix = headingPrefix(attr(t, "val"))
				}
			case "numPr":
				if inProps && prefix == "" {
					prefix = "- "
				}
			case "t":
				inText = inPara
			case "tab":
				if inPara && !inProps {
					cur.WriteByte('\t')
				}
			case "br", "cr":
				if inPara && !inProps {
					cur.WriteByte('\n')
				}
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "p":
				if text := strings.TrimSpace(cur.String()); text != "" {
					total += len(prefix) + len(text) + 2
					if total > MaxText {
						return "", ErrTooLarge
					}
					paras = append(paras, prefix+text)
				}
				inPara = false
			case "pPr":
				inProps = false
			case "t":
				inText = false
			}
		case xml.CharData:
			if inText {
				cur.Write(t)
				if cur.Len() > MaxText {
					return "", ErrTooLarge
				}
			}
		}
	}
	if len(paras) == 0 {
		return "", ErrNoText
	}
	return strings.Join(paras, "\n\n"), nil
}

func attr(e xml.StartElement, local string) string {
	for _, a := range e.Attr {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

// headingPrefix maps Word's built-in styles to Markdown headings:
// Title → "# ", Heading1..Heading6 → "# ".."###### ".
func headingPrefix(style string) string {
	switch {
	case style == "Title":
		return "# "
	case strings.HasPrefix(style, "Heading") && len(style) == len("Heading")+1:
		n := int(style[len(style)-1] - '0')
		if n >= 1 && n <= 6 {
			return strings.Repeat("#", n) + " "
		}
	}
	return ""
}
