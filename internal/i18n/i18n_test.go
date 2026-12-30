package i18n

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestPick(t *testing.T) {
	for want, langs := range map[string][][]string{
		"it": {{"it_IT.UTF-8"}, {"it"}, {"it-CH"}, {"", "fr", "it_IT", "en"}},
		"en": {{"en_GB.UTF-8"}, {"en", "it"}, {"fr_FR.UTF-8"}, {"C.UTF-8"}, {"../it"}, {}},
	} {
		for _, l := range langs {
			if got := pick(l); got != want {
				t.Errorf("%q -> %s, want %s", l, got, want)
			}
		}
	}
}

// used collects every text of the program that goes through this package.
func used(t *testing.T) map[string]bool {
	str := `("(?:[^"\\]|\\.)*")`
	res := []*regexp.Regexp{
		regexp.MustCompile(`i18n\.(?:T|New|Errorf|Sprintf)\(` + str),
		regexp.MustCompile(`x\.log\("\w+", ` + str), regexp.MustCompile(`x\.step\(` + str),
		regexp.MustCompile(`\bL\(` + str),
	}
	out := map[string]bool{}
	err := filepath.WalkDir("..", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(p, "_test.go") || !(strings.HasSuffix(p, ".go") || strings.HasSuffix(p, ".js")) {
			return err
		}
		b, err := os.ReadFile(p)
		for _, re := range res {
			for _, m := range re.FindAllStringSubmatch(string(b), -1) {
				s, e := strconv.Unquote(m[1])
				if e != nil {
					t.Errorf("%s: %s: %v", p, m[1], e)
				}
				out[s] = true
			}
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"%v", "%s"} {
		delete(out, s)
	}
	return out
}

func TestCatalogues(t *testing.T) {
	u := used(t)
	b, err := os.ReadFile("../../main.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`i18n\.(?:T|New)\("([^"]*)"`).FindAllStringSubmatch(string(b), -1) {
		u[m[1]] = true
	}
	if len(u) < 400 {
		t.Fatalf("only %d texts found: the search no longer matches the code", len(u))
	}
	params := regexp.MustCompile(`%[a-z]|\{\d\}`)
	l, _ := files.ReadDir(".")
	for _, f := range l {
		var c map[string]string
		b, _ := files.ReadFile(f.Name())
		if err := json.Unmarshal(b, &c); err != nil {
			t.Fatal(f.Name(), err)
		}
		for s := range u {
			if c[s] == "" {
				t.Errorf("%s: missing %q", f.Name(), s)
			}
		}
		for k, v := range c {
			if !u[k] {
				t.Errorf("%s: not used %q", f.Name(), k)
			}
			a, b := params.FindAllString(k, -1), params.FindAllString(v, -1)
			// The order matters for %s, not for {0}.
			if strings.Contains(k, "{0}") {
				slices.Sort(a)
				slices.Sort(b)
			}
			if !slices.Equal(a, b) {
				t.Errorf("%s: different parameters in %q", f.Name(), k)
			}
		}
	}
}
