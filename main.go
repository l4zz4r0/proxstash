// ProxStash backs up Proxmox VE and Proxmox Backup Server hosts from this
// computer, over SSH, without installing anything on them.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"proxstash/internal/desktop"
	"proxstash/internal/engine"
	"proxstash/internal/i18n"
	"proxstash/internal/vault"
	"proxstash/internal/web"
)

var version = "sviluppo"

type instance struct {
	Addr   string `json:"addr"`
	Secret string `json:"secret"`
}

func main() {
	background := flag.Bool("background", false, "start without opening the window")
	printURL := flag.Bool("print-url", false, "print the address instead of opening the window")
	dir := flag.String("dir", "", "program data folder")
	ver := flag.Bool("version", false, "show the version")
	flag.Parse()
	if *ver {
		fmt.Println("ProxStash", version)
		return
	}
	if err := run(*dir, *background, *printURL); err != nil {
		desktop.Notify(i18n.T("ProxStash does not start"), err.Error())
		log.Fatal(err)
	}
}

func run(dir string, background, printURL bool) error {
	if dir == "" {
		c, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		dir = filepath.Join(c, "proxstash")
		if err := adoptOldData(filepath.Join(c, "proxcustode"), dir); err != nil {
			return err
		}
		desktop.ReplaceOldInstall()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	show := func(url string) {
		if printURL {
			fmt.Println(url)
		} else if err := desktop.OpenWindow(url, dir); err != nil {
			log.Printf("open this address in the browser: %s", url)
		}
	}
	inst := filepath.Join(dir, "instance.json")
	if url, ok := existing(inst); ok {
		if !background {
			show(url)
		}
		return nil
	}

	v, err := vault.Open(dir)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	ctx, quit := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer quit()
	e := engine.New(dir, v)
	e.Notify = desktop.Notify
	s := web.New(v, e, ln.Addr().String(), version, quit)
	b, _ := json.Marshal(instance{s.Addr, s.Secret})
	if err := vault.WriteFile(inst, b); err != nil {
		return err
	}
	defer func() {
		// Another copy may have started meanwhile: leave its file alone.
		if now, err := os.ReadFile(inst); err == nil && bytes.Equal(now, b) {
			os.Remove(inst)
		}
	}()
	hs := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second}
	fail := make(chan error, 1)
	go func() { fail <- hs.Serve(ln) }()
	e.Start()
	if !background {
		show(s.LaunchURL())
	}
	go quitWithWindow(ctx, s, e, quit)
	select {
	case <-ctx.Done():
	case err = <-fail:
	}
	s.Close()
	e.Shutdown()
	c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = hs.Shutdown(c)
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return err
}

// quitWithWindow ends the program when its window is closed, like any other
// application. It stays only if the person turned on background backups, or for
// the time needed to finish a backup that is already running.
func quitWithWindow(ctx context.Context, s *web.Server, e *engine.Engine, quit func()) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	told := false
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			switch {
			case !s.Closed(now) || desktop.Autostart():
				told = false
			case e.Busy():
				if !told {
					told = true
					desktop.Notify(i18n.T("ProxStash is finishing the running backup"), i18n.T("Then it closes by itself."))
				}
			default:
				quit()
				return
			}
		}
	}
}

// adoptOldData takes over the data of ProxCustode, the previous name of this
// program, the first time it runs under the new one.
func adoptOldData(old, dir string) error {
	if _, err := os.Stat(filepath.Join(old, "config.vault")); err != nil {
		return nil
	}
	if _, err := os.Stat(dir); err == nil {
		return nil
	}
	if b, err := os.ReadFile(filepath.Join(old, "istanza.json")); err == nil {
		var i instance
		if json.Unmarshal(b, &i) == nil {
			if c, err := net.DialTimeout("tcp", i.Addr, 2*time.Second); err == nil {
				c.Close()
				return i18n.New("ProxCustode, the previous version, is still running: close it and try again")
			}
		}
	}
	if err := os.Rename(old, dir); err != nil {
		return err
	}
	// The names of these files changed too. All but the history can be recreated.
	_ = os.Remove(filepath.Join(dir, "istanza.json"))
	_ = os.Rename(filepath.Join(dir, "finestra"), filepath.Join(dir, "window"))
	err := os.Rename(filepath.Join(dir, "cronologia.json"), filepath.Join(dir, "history.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// existing asks an already running copy for a window address.
func existing(path string) (string, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	var i instance
	if json.Unmarshal(b, &i) != nil {
		return "", false
	}
	r, err := http.NewRequest("POST", "http://"+i.Addr+"/window", nil)
	if err != nil {
		return "", false
	}
	r.Header.Set("X-Secret", i.Secret)
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(r)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	u, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	return string(u), err == nil && resp.StatusCode == 200
}
