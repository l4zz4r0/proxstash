// Package model holds the data shared by every part of the program.
package model

import (
	"crypto/rand"
	"encoding/hex"
	"regexp"
	"strings"
	"time"
)

type Host struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Address       string   `json:"address"`
	Port          int      `json:"port"`
	User          string   `json:"user"`
	Auth          string   `json:"auth"` // password, key, agent
	Password      string   `json:"password,omitempty"`
	KeyPath       string   `json:"keyPath"`
	KeyPassphrase string   `json:"keyPassphrase,omitempty"`
	Sudo          bool     `json:"sudo"`
	HostKey       string   `json:"hostKey"` // pinned, authorized_keys format
	Roles         []string `json:"roles"`   // pve, pbs
	Version       string   `json:"version"`
}

type Dest struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Type          string `json:"type"` // folder, smb, sftp, s3
	Path          string `json:"path"` // folder: local path; sftp, smb: remote path; s3: prefix
	Address       string `json:"address"`
	Port          int    `json:"port"`
	User          string `json:"user"`
	Auth          string `json:"auth"`
	Password      string `json:"password,omitempty"`
	KeyPath       string `json:"keyPath"`
	KeyPassphrase string `json:"keyPassphrase,omitempty"`
	HostKey       string `json:"hostKey"`
	Share         string `json:"share"`  // smb
	Domain        string `json:"domain"` // smb
	Endpoint      string `json:"endpoint"`
	Region        string `json:"region"`
	Bucket        string `json:"bucket"`
	AccessKey     string `json:"accessKey"`
	SecretKey     string `json:"secretKey,omitempty"`
}

type Schedule struct {
	Kind    string `json:"kind"` // manual, hourly, daily, weekly, monthly
	Time    string `json:"time"` // HH:MM
	Weekday int    `json:"weekday"`
	Day     int    `json:"day"`
}

type Keep struct {
	Last    int `json:"last"`
	Daily   int `json:"daily"`
	Weekly  int `json:"weekly"`
	Monthly int `json:"monthly"`
}

func (k Keep) Zero() bool { return k.Last <= 0 && k.Daily <= 0 && k.Weekly <= 0 && k.Monthly <= 0 }

type Job struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	HostID     string    `json:"hostId"`
	Config     bool      `json:"config"`
	RootHome   bool      `json:"rootHome"`
	ExtraPaths []string  `json:"extraPaths"`
	Excludes   []string  `json:"excludes"`
	AllGuests  bool      `json:"allGuests"`
	Guests     []int     `json:"guests"`
	GuestMode  string    `json:"guestMode"` // snapshot, stop
	DestIDs    []string  `json:"destIds"`
	Encrypt    bool      `json:"encrypt"`
	Passphrase string    `json:"passphrase,omitempty"`
	Schedule   Schedule  `json:"schedule"`
	Keep       Keep      `json:"keep"`
	Enabled    bool      `json:"enabled"`
	Since      time.Time `json:"since"` // scheduled times before this are ignored
}

type Config struct {
	Hosts   []Host `json:"hosts"`
	Dests   []Dest `json:"dests"`
	Jobs    []Job  `json:"jobs"`
	WorkDir string `json:"workDir"`
}

func (c *Config) Host(id string) *Host {
	for i := range c.Hosts {
		if c.Hosts[i].ID == id {
			return &c.Hosts[i]
		}
	}
	return nil
}
func (c *Config) Dest(id string) *Dest {
	for i := range c.Dests {
		if c.Dests[i].ID == id {
			return &c.Dests[i]
		}
	}
	return nil
}
func (c *Config) Job(id string) *Job {
	for i := range c.Jobs {
		if c.Jobs[i].ID == id {
			return &c.Jobs[i]
		}
	}
	return nil
}

const (
	StatusQueued    = "queued"
	StatusRunning   = "running"
	StatusOK        = "ok"
	StatusWarning   = "warning"
	StatusError     = "error"
	StatusCancelled = "cancelled"
)

type LogLine struct {
	Time  time.Time `json:"time"`
	Level string    `json:"level"` // info, warn, error
	Text  string    `json:"text"`
}

type Artifact struct {
	Name   string   `json:"name"`
	Size   int64    `json:"size"`
	SHA256 string   `json:"sha256"`
	Dests  []string `json:"dests"`
}

type Run struct {
	ID        string     `json:"id"`
	JobID     string     `json:"jobId"`
	JobName   string     `json:"jobName"`
	HostName  string     `json:"hostName"`
	Trigger   string     `json:"trigger"` // manual, schedule
	Start     time.Time  `json:"start"`
	End       time.Time  `json:"end"`
	Status    string     `json:"status"`
	Step      string     `json:"step"`
	Bytes     int64      `json:"bytes"`
	Artifacts []Artifact `json:"artifacts"`
	Log       []LogLine  `json:"log"`
	Kind      string     `json:"kind,omitempty"`    // empty for a backup, restore, undo
	HostID    string     `json:"hostId,omitempty"`  // restore and undo only
	CanUndo   bool       `json:"canUndo,omitempty"` // a restore whose previous files can be put back
}

func NewID() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

var notSlug = regexp.MustCompile(`[^a-z0-9]+`)

// Slug turns a display name into a safe path component.
func Slug(s string) string {
	s = strings.Trim(notSlug.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > 40 {
		s = strings.Trim(s[:40], "-")
	}
	if s == "" {
		s = "senza-nome"
	}
	return s
}

// JobDir is the folder, relative to a destination, holding one job's archives.
// It depends on the job ID only for uniqueness, so renames are looked up by suffix.
func JobDir(h *Host, j *Job) string {
	return Slug(h.Name) + "/" + Slug(j.Name) + "-" + j.ID
}
