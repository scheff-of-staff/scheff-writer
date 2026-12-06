package web

// Guards for the shared styles: every page loads site.css (the phone
// rules live there) after its own <style>, and every CSS variable a
// page or sheet uses is defined; an undefined one silently computes to
// nothing (--space-5 and --space-10 left the editor, preview,
// Transform and history panes with zero padding).

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

func TestEveryPageLoadsSharedStyles(t *testing.T) {
	names, _ := fs.Glob(templateFiles, "templates/*.html")
	for _, name := range names {
		b, _ := fs.ReadFile(templateFiles, name)
		s := string(b)
		if !strings.Contains(s, "<html") {
			continue
		}
		style := strings.Index(s, "</style>")
		link := strings.Index(s, `href="/static/site.css"`)
		if link < 0 {
			t.Errorf("%s doesn't load /static/site.css", name)
		} else if style >= 0 && link < style {
			t.Errorf("%s loads site.css before its own <style>; it must come after to win", name)
		}
	}
}

func TestCSSVariablesAreDefined(t *testing.T) {
	tokens, err := fs.ReadFile(staticFiles, "static/tokens.css")
	if err != nil {
		t.Fatal(err)
	}
	def := regexp.MustCompile(`(--[a-z0-9-]+)\s*:`)
	defined := map[string]bool{}
	for _, m := range def.FindAllStringSubmatch(string(tokens), -1) {
		defined[m[1]] = true
	}
	use := regexp.MustCompile(`var\((--[a-z0-9-]+)`)
	for _, c := range []struct {
		fsys    fs.FS
		pattern string
	}{{templateFiles, "templates/*.html"}, {staticFiles, "static/*.css"}} {
		names, _ := fs.Glob(c.fsys, c.pattern)
		for _, name := range names {
			b, _ := fs.ReadFile(c.fsys, name)
			local := map[string]bool{}
			for _, m := range def.FindAllStringSubmatch(string(b), -1) {
				local[m[1]] = true
			}
			for _, m := range use.FindAllStringSubmatch(string(b), -1) {
				if !defined[m[1]] && !local[m[1]] {
					t.Errorf("%s uses %s, which tokens.css doesn't define", name, m[1])
				}
			}
		}
	}
}
