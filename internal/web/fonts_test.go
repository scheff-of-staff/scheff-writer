package web

// Every file the stylesheets load (url('/static/...')) must ship in the
// embedded static folder, or each page gets a 404; and fonts must ship
// with their license (the SIL OFL requires its text and copyright
// notice to travel with the font files).

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

func TestStylesheetAssetsShip(t *testing.T) {
	names, _ := fs.Glob(staticFiles, "static/*.css")
	ref := regexp.MustCompile(`url\(['"]?/static/([^'")]+)['"]?\)`)
	for _, name := range names {
		b, _ := fs.ReadFile(staticFiles, name)
		for _, m := range ref.FindAllStringSubmatch(string(b), -1) {
			if _, err := fs.Stat(staticFiles, "static/"+m[1]); err != nil {
				t.Errorf("%s loads /static/%s, which isn't shipped", name, m[1])
			}
		}
	}
}

func TestFontsShipWithTheirLicense(t *testing.T) {
	fonts, _ := fs.Glob(staticFiles, "static/fonts/*.woff2")
	if len(fonts) == 0 {
		return
	}
	b, err := fs.ReadFile(staticFiles, "static/fonts/OFL.txt")
	if err != nil {
		t.Fatalf("fonts ship without static/fonts/OFL.txt")
	}
	if !strings.Contains(string(b), "SIL OPEN FONT LICENSE Version 1.1") || !strings.Contains(string(b), "Vollkorn Project Authors") {
		t.Errorf("OFL.txt lacks the license text or the copyright notice")
	}
}
