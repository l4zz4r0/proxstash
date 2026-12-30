// Package i18n shows the program in the language of the computer. Texts are
// written in English in the code; each other language is a catalogue here.
package i18n

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

//go:embed *.json
var files embed.FS

var (
	Lang     = "en"
	Messages = map[string]string{}
)

func init() { Use(pick(preferred())) }

// preferred lists the user's languages, best first. PROXSTASH_LANG overrides them.
func preferred() []string {
	if l := os.Getenv("PROXSTASH_LANG"); l != "" {
		return []string{l}
	}
	return system()
}

// pick returns the first language that has a catalogue. English needs none.
func pick(langs []string) string {
	for _, l := range langs {
		l, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(l)), ".")
		l, _, _ = strings.Cut(strings.ReplaceAll(l, "_", "-"), "-")
		if l == "en" {
			return l
		}
		if _, err := files.Open(l + ".json"); l != "" && err == nil {
			return l
		}
	}
	return "en"
}

func Use(lang string) {
	Lang, Messages = "en", map[string]string{}
	if b, err := files.ReadFile(lang + ".json"); err == nil && json.Unmarshal(b, &Messages) == nil {
		Lang = lang
	}
}

// T translates a text, or returns it unchanged if there is no translation.
func T(s string) string {
	if m := Messages[s]; m != "" {
		return m
	}
	return s
}

func New(s string) error                   { return errors.New(T(s)) }
func Errorf(format string, a ...any) error { return fmt.Errorf(T(format), a...) }
func Sprintf(format string, a ...any) string {
	return fmt.Sprintf(T(format), a...)
}
