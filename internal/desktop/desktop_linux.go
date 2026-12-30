package desktop

import (
	"os"
	"path/filepath"
	"strings"

	"proxstash/internal/i18n"
)

const CanInstall = true

func base(env, def string) string {
	if v := os.Getenv(env); filepath.IsAbs(v) {
		return v
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, def)
}

func binPath() string { h, _ := os.UserHomeDir(); return filepath.Join(h, ".local/bin/proxstash") }
func menuPath() string {
	return filepath.Join(base("XDG_DATA_HOME", ".local/share"), "applications/proxstash.desktop")
}
func autoPath() string {
	return filepath.Join(base("XDG_CONFIG_HOME", ".config"), "autostart/proxstash.desktop")
}

func entry(exe, args string) []byte {
	// Desktop Entry quoting: escape inside double quotes, then escape backslashes.
	q := strings.NewReplacer(`\`, `\\\\`, `"`, `\\"`, "`", "\\\\`", `$`, `\\$`, `%`, `%%`).Replace(exe)
	return []byte("[Desktop Entry]\nType=Application\nName=ProxStash\nGenericName=" + i18n.T("Proxmox backup") + "\n" +
		"Comment=" + i18n.T("Save Proxmox VE and PBS configuration and virtual machines to your computer") + "\n" +
		"Exec=\"" + q + "\"" + args + "\nIcon=proxstash\nTerminal=false\nCategories=System;Archiving;\nStartupWMClass=proxstash\n")
}

func write(p string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, b, 0o644)
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func Installed() bool { return exists(menuPath()) && exists(binPath()) }

func Install() error {
	if err := copySelf(binPath()); err != nil {
		return err
	}
	if err := write(filepath.Join(base("XDG_DATA_HOME", ".local/share"), "icons/hicolor/scalable/apps/proxstash.svg"), icon); err != nil {
		return err
	}
	if exists(autoPath()) {
		if err := SetAutostart(true); err != nil {
			return err
		}
	}
	return write(menuPath(), entry(binPath(), ""))
}

func Autostart() bool { return exists(autoPath()) }

func SetAutostart(on bool) error {
	if !on {
		if err := os.Remove(autoPath()); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	exe := binPath()
	if !exists(exe) {
		var err error
		if exe, err = os.Executable(); err != nil {
			return err
		}
	}
	return write(autoPath(), entry(exe, " --background"))
}

// ReplaceOldInstall turns the menu entry, the autostart and the copy of the
// program made under its previous name, ProxCustode, into the current ones.
func ReplaceOldInstall() {
	h, _ := os.UserHomeDir()
	data, conf := base("XDG_DATA_HOME", ".local/share"), base("XDG_CONFIG_HOME", ".config")
	menu, auto := filepath.Join(data, "applications/proxcustode.desktop"), filepath.Join(conf, "autostart/proxcustode.desktop")
	if exists(auto) && SetAutostart(true) == nil {
		_ = os.Remove(auto)
	}
	if exists(menu) && Install() == nil {
		_ = os.Remove(menu)
		_ = os.Remove(filepath.Join(data, "icons/hicolor/scalable/apps/proxcustode.svg"))
		_ = os.Remove(filepath.Join(h, ".local/bin/proxcustode"))
	}
}
