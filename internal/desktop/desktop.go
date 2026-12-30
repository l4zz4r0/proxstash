// Package desktop opens the program's window and adds it to the user's session.
package desktop

import (
	_ "embed"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
)

//go:embed icon.svg
var icon []byte

func start(name string, args ...string) error {
	c := exec.Command(name, args...)
	if err := c.Start(); err != nil {
		return err
	}
	go c.Wait()
	return nil
}

// OpenWindow shows url in a window of its own when a Chromium-family browser is
// installed, otherwise in the default browser.
func OpenWindow(url, dataDir string) error {
	args := []string{"--app=" + url, "--user-data-dir=" + filepath.Join(dataDir, "window"), "--class=proxstash",
		"--no-first-run", "--no-default-browser-check", "--window-size=1240,820"}
	for _, b := range browsers() {
		p, err := exec.LookPath(b)
		if err != nil {
			continue
		}
		if start(p, args...) == nil {
			return nil
		}
	}
	return OpenURL(url)
}

// OpenURL shows url in the default browser.
func OpenURL(url string) error {
	switch runtime.GOOS {
	case "windows":
		return start("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		return start("open", url)
	}
	return start("xdg-open", url)
}

func browsers() []string {
	switch runtime.GOOS {
	case "windows":
		var l []string
		for _, r := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles"), os.Getenv("LocalAppData")} {
			if r != "" {
				l = append(l, filepath.Join(r, `Microsoft\Edge\Application\msedge.exe`), filepath.Join(r, `Google\Chrome\Application\chrome.exe`))
			}
		}
		return l
	case "darwin":
		return []string{"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome", "/Applications/Chromium.app/Contents/MacOS/Chromium",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge", "/Applications/Brave Browser.app/Contents/MacOS/Brave Browser"}
	}
	return []string{"chromium", "google-chrome-stable", "google-chrome", "brave", "brave-browser", "microsoft-edge-stable", "vivaldi-stable", "vivaldi"}
}

func Notify(title, text string) {
	if runtime.GOOS == "linux" {
		_ = start("notify-send", "--app-name=ProxStash", "--icon=proxstash", "--", title, text)
	}
}

// Roots lists handy starting points for the folder chooser.
func Roots() []string {
	home, _ := os.UserHomeDir()
	l := []string{home}
	if runtime.GOOS == "windows" {
		for c := 'A'; c <= 'Z'; c++ {
			if _, err := os.Stat(string(c) + `:\`); err == nil {
				l = append(l, string(c)+`:\`)
			}
		}
		return l
	}
	l = append(l, "/")
	for _, g := range []string{"/run/media/" + os.Getenv("USER") + "/*", "/media/" + os.Getenv("USER") + "/*", "/mnt/*", "/Volumes/*"} {
		m, _ := filepath.Glob(g)
		l = append(l, m...)
	}
	return l
}

// copySelf installs the running program at dst, replacing an older copy even if
// it is in use.
func copySelf(dst string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if a, err := os.Stat(self); err == nil {
		if b, err := os.Stat(dst); err == nil && os.SameFile(a, b) {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(self)
	if err != nil {
		return err
	}
	defer in.Close()
	t, err := os.CreateTemp(filepath.Dir(dst), ".proxstash-*")
	if err != nil {
		return err
	}
	defer os.Remove(t.Name())
	_, err = io.Copy(t, in)
	err = errors.Join(err, t.Chmod(0o755), t.Close())
	if err != nil {
		return err
	}
	return os.Rename(t.Name(), dst)
}
