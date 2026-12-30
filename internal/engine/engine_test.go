package engine

import (
	"context"
	"testing"
	"time"

	"proxstash/internal/i18n"
	"proxstash/internal/model"
)

func at(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, time.Local)
	if err != nil {
		panic(err)
	}
	return t
}

func TestDue(t *testing.T) {
	for _, c := range []struct {
		s               model.Schedule
		now, prev, next string
	}{
		{model.Schedule{Kind: "daily", Time: "02:00"}, "2026-12-29 01:59", "2026-12-28 02:00", "2026-12-29 02:00"},
		{model.Schedule{Kind: "daily", Time: "02:00"}, "2026-12-29 02:00", "2026-12-29 02:00", "2026-12-30 02:00"},
		{model.Schedule{Kind: "hourly", Time: "00:15"}, "2026-12-29 00:10", "2026-12-28 23:15", "2026-12-29 00:15"},
		{model.Schedule{Kind: "weekly", Time: "03:30", Weekday: 0}, "2026-12-29 10:00", "2026-12-27 03:30", "2027-01-03 03:30"},
		{model.Schedule{Kind: "monthly", Time: "04:00", Day: 31}, "2027-02-10 10:00", "2027-01-31 04:00", "2027-02-28 04:00"},
		{model.Schedule{Kind: "monthly", Time: "04:00", Day: 31}, "2027-03-31 10:00", "2027-03-31 04:00", "2027-04-30 04:00"},
	} {
		if got := PrevDue(c.s, at(c.now)); !got.Equal(at(c.prev)) {
			t.Errorf("%+v prev(%s) = %v", c.s, c.now, got)
		}
		if got := NextDue(c.s, at(c.now)); !got.Equal(at(c.next)) {
			t.Errorf("%+v next(%s) = %v", c.s, c.now, got)
		}
	}
	if !PrevDue(model.Schedule{Kind: "manual"}, time.Now()).IsZero() {
		t.Error("manual must never be due")
	}
}

func TestPrune(t *testing.T) {
	var times []time.Time
	for d := 0; d < 100; d++ {
		times = append(times, at("2026-12-29 02:00").AddDate(0, 0, -d), at("2026-12-29 14:00").AddDate(0, 0, -d))
	}
	if Prune(times, model.Keep{}) != nil {
		t.Fatal("an empty rule must delete nothing")
	}
	left := func(k model.Keep) int { return len(times) - len(Prune(times, k)) }
	if n := left(model.Keep{Last: 5}); n != 5 {
		t.Errorf("last 5 kept %d", n)
	}
	if n := left(model.Keep{Daily: 7}); n != 7 {
		t.Errorf("daily 7 kept %d", n)
	}
	if n := left(model.Keep{Monthly: 3}); n != 3 {
		t.Errorf("monthly 3 kept %d", n)
	}
	for _, i := range Prune(times, model.Keep{Daily: 1}) {
		if times[i].Equal(at("2026-12-29 14:00")) {
			t.Error("the newest backup was pruned")
		}
	}
}

func TestCheckPath(t *testing.T) {
	good := "pve/notte-abc/config_pve_20261229-020000.tar.gz.age"
	if CheckPath(good) != nil {
		t.Error("valid path refused")
	}
	for _, p := range []string{"", "../x/config_pve_20261229-020000.tar.gz", "a/../config_pve_20261229-020000.tar.gz", "a/b/passwd", "/a/config_pve_20261229-020000.tar.gz", `a\..\..\b/c/config_pve_20261229-020000.tar.gz`} {
		if CheckPath(p) == nil {
			t.Errorf("%q accepted", p)
		}
	}
}

func TestExplain(t *testing.T) {
	i18n.Use("en")
	got := explain("ERROR: Backup of VM 900 failed - command 'set -o pipefail && tar cpf - | zstd '--threads=1'' failed: exit code 2", "tar: /x: Cannot open: Permission denied")
	want := "Backup of VM 900 failed - vzdump internal command failed: exit code 2 (tar: /x: Cannot open: Permission denied)"
	if got != want {
		t.Fatal(got)
	}
}

func TestNext(t *testing.T) {
	loads := map[string]load{"a1": {"a", false}, "a2": {"a", false}, "b": {"b", true}, "c": {"c", true}, "d": {"d", false}}
	q := func(ids ...string) (l []*model.Run) {
		for _, id := range ids {
			l = append(l, &model.Run{ID: id})
		}
		return
	}
	on := func(ids ...string) map[string]context.CancelFunc {
		m := map[string]context.CancelFunc{}
		for _, id := range ids {
			m[id] = nil
		}
		return m
	}
	for i, c := range []struct {
		pending []*model.Run
		running map[string]context.CancelFunc
		want    int
	}{
		{q("a1", "b"), on(), 0},
		{q("a2", "b"), on("a1"), 1},         // same host
		{q("c", "a1"), on("b"), 1},          // guests already being copied
		{q("c", "a2"), on("b", "a1"), -1},   // nothing may start
		{q("d"), on("1", "2", "3", "4"), 0}, // still room
		{q("d"), on("1", "2", "3", "4", "5"), -1},
		{nil, on(), -1},
	} {
		if got := next(c.pending, loads, c.running); got != c.want {
			t.Errorf("case %d: %d, want %d", i, got, c.want)
		}
	}
}

func TestNameHosts(t *testing.T) {
	c := &model.Config{Hosts: []model.Host{{ID: "1", Name: "PVE1"}, {ID: "2", Name: "Casa Mia"}}, Jobs: []model.Job{{ID: "j", HostID: "1"}}}
	l := []Archive{{Host: "pbs", JobID: "j"}, {Host: "casa-mia", JobID: "deleted"}, {Host: "gone", JobID: "deleted"}}
	NameHosts(l, c)
	if l[0].HostName != "PVE1" || l[1].HostName != "Casa Mia" || l[2].HostName != "gone" {
		t.Fatalf("%+v", l)
	}
}
