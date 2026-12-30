// Package vault stores the configuration, credentials included, encrypted on disk.
//
// The configuration is sealed with a random data key. The data key is wrapped
// either by a master password (Argon2id) or by a key file readable only by the
// current user, for people who want unattended starts.
package vault

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"

	"proxstash/internal/i18n"
	"proxstash/internal/model"
)

var (
	ErrLocked        = i18n.New("the program is locked: enter the master password")
	ErrWrongPassword = i18n.New("wrong master password")
)

type file struct {
	Version int    `json:"version"`
	Mode    string `json:"mode"` // password, keyfile
	Salt    []byte `json:"salt,omitempty"`
	Time    uint32 `json:"time,omitempty"`
	Memory  uint32 `json:"memory,omitempty"`
	Threads uint8  `json:"threads,omitempty"`
	Wrapped []byte `json:"wrapped"`
	Data    []byte `json:"data"`
}

type Vault struct {
	mu   sync.Mutex
	dir  string
	f    *file
	key  []byte
	conf model.Config
}

func Open(dir string) (*Vault, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	v := &Vault{dir: dir}
	b, err := os.ReadFile(v.path())
	if errors.Is(err, os.ErrNotExist) {
		return v, nil
	}
	if err != nil {
		return nil, err
	}
	var f file
	if err := json.Unmarshal(b, &f); err != nil || f.Version != 1 {
		return nil, i18n.Errorf("the configuration file %s cannot be read", v.path())
	}
	v.f = &f
	if f.Mode == "keyfile" {
		kek, err := os.ReadFile(v.keyPath())
		if err != nil {
			return nil, i18n.Errorf("the key file %s is missing: %w", v.keyPath(), err)
		}
		if err := v.unlockWith(kek); err != nil {
			return nil, err
		}
	}
	return v, nil
}

func (v *Vault) path() string    { return filepath.Join(v.dir, "config.vault") }
func (v *Vault) keyPath() string { return filepath.Join(v.dir, "vault.key") }

// State is one of: new, locked, open.
func (v *Vault) State() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	switch {
	case v.f == nil:
		return "new"
	case v.key == nil:
		return "locked"
	}
	return "open"
}

func (v *Vault) Mode() string {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.f == nil {
		return ""
	}
	return v.f.Mode
}

// Protect creates the vault, or changes how an open one is protected.
// An empty password selects the key file.
func (v *Vault) Protect(password string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.f != nil && v.key == nil {
		return ErrLocked
	}
	key := v.key
	if key == nil {
		key = random(32)
	}
	f := &file{Version: 1}
	var kek []byte
	if password != "" {
		f.Mode, f.Salt, f.Time, f.Memory, f.Threads = "password", random(16), 3, 64*1024, 4
		kek = argon2.IDKey([]byte(password), f.Salt, f.Time, f.Memory, f.Threads, 32)
	} else {
		f.Mode = "keyfile"
		kek = random(32)
		if err := WriteFile(v.keyPath(), kek); err != nil {
			return err
		}
	}
	f.Wrapped = seal(kek, key)
	oldF, oldKey := v.f, v.key
	v.f, v.key = f, key
	if err := v.save(v.conf); err != nil {
		v.f, v.key = oldF, oldKey
		return err
	}
	if password != "" {
		_ = os.Remove(v.keyPath())
	}
	return nil
}

func (v *Vault) Unlock(password string) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.f == nil || v.f.Mode != "password" {
		return i18n.New("no master password is set")
	}
	return v.unlockWith(argon2.IDKey([]byte(password), v.f.Salt, v.f.Time, v.f.Memory, v.f.Threads, 32))
}

func (v *Vault) unlockWith(kek []byte) error {
	key, err := unseal(kek, v.f.Wrapped)
	if err != nil {
		return ErrWrongPassword
	}
	raw, err := unseal(key, v.f.Data)
	if err != nil {
		return i18n.New("the configuration is damaged")
	}
	var c model.Config
	if err := json.Unmarshal(raw, &c); err != nil {
		return err
	}
	v.key, v.conf = key, c
	return nil
}

// Get returns an independent copy of the configuration.
func (v *Vault) Get() (model.Config, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.key == nil {
		return model.Config{}, ErrLocked
	}
	return clone(v.conf), nil
}

// Update applies fn to a copy and stores it only if fn and the write succeed.
func (v *Vault) Update(fn func(*model.Config) error) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.key == nil {
		return ErrLocked
	}
	c := clone(v.conf)
	if err := fn(&c); err != nil {
		return err
	}
	if err := v.save(c); err != nil {
		return err
	}
	v.conf = c
	return nil
}

func (v *Vault) save(c model.Config) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	v.f.Data = seal(v.key, raw)
	b, err := json.Marshal(v.f)
	if err != nil {
		return err
	}
	return WriteFile(v.path(), b)
}

func clone(c model.Config) model.Config {
	b, _ := json.Marshal(c)
	var out model.Config
	_ = json.Unmarshal(b, &out)
	return out
}

func random(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

func seal(key, plain []byte) []byte {
	a, err := chacha20poly1305.NewX(key)
	if err != nil {
		panic(err)
	}
	nonce := random(a.NonceSize())
	return a.Seal(nonce, nonce, plain, nil)
}

func unseal(key, box []byte) ([]byte, error) {
	a, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	if len(box) < a.NonceSize() {
		return nil, i18n.New("truncated data")
	}
	return a.Open(nil, box[:a.NonceSize()], box[a.NonceSize():], nil)
}

// WriteFile replaces path atomically with owner-only permissions.
func WriteFile(path string, b []byte) error {
	t, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(t.Name())
	if _, err = t.Write(b); err == nil {
		err = t.Sync()
	}
	if e := t.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(t.Name(), path)
}
