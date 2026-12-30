package desktop

import (
	"errors"
	"os"

	"golang.org/x/sys/windows/registry"

	"proxstash/internal/i18n"
)

const CanInstall = false
const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`

func Installed() bool { return false }
func Install() error  { return i18n.New("not needed on Windows") }

func Autostart() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue("ProxStash")
	return err == nil
}

func SetAutostart(on bool) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !on {
		if err := k.DeleteValue("ProxStash"); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return err
		}
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return k.SetStringValue("ProxStash", `"`+exe+`" --background`)
}

// ReplaceOldInstall has nothing to do here: the program was only ever installed on Linux.
func ReplaceOldInstall() {}
