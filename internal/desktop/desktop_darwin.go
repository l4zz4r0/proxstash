package desktop

import (
	"bytes"
	"encoding/xml"
	"os"
	"path/filepath"

	"proxstash/internal/i18n"
)

const CanInstall = false

func Installed() bool { return false }
func Install() error  { return i18n.New("not needed on macOS") }

func plist() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, "Library/LaunchAgents/local.proxstash.plist")
}
func Autostart() bool { _, err := os.Stat(plist()); return err == nil }

func SetAutostart(on bool) error {
	if !on {
		if err := os.Remove(plist()); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	var e bytes.Buffer
	if err := xml.EscapeText(&e, []byte(exe)); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(plist()), 0o755); err != nil {
		return err
	}
	return os.WriteFile(plist(), []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>Label</key><string>local.proxstash</string>
<key>ProgramArguments</key><array><string>`+e.String()+`</string><string>--background</string></array>
<key>RunAtLoad</key><true/></dict></plist>
`), 0o644)
}

// ReplaceOldInstall has nothing to do here: the program was only ever installed on Linux.
func ReplaceOldInstall() {}
