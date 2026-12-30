//go:build !windows

package i18n

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
)

func system() []string {
	var l []string
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(k); v != "" {
			// As in gettext, LANGUAGE refines the locale but does not replace "C".
			if v != "C" && !strings.HasPrefix(v, "C.") && v != "POSIX" {
				l = append(strings.Split(os.Getenv("LANGUAGE"), ":"), v)
			}
			break
		}
	}
	// Programs opened from the Dock do not receive LANG.
	if len(l) == 0 && runtime.GOOS == "darwin" {
		if b, err := exec.Command("defaults", "read", "-g", "AppleLanguages").Output(); err == nil {
			for _, f := range strings.FieldsFunc(string(b), func(r rune) bool { return strings.ContainsRune("()\", \n", r) }) {
				l = append(l, f)
			}
		}
	}
	return l
}
