package engine

import (
	"fmt"
	"sort"
	"time"

	"proxstash/internal/model"
)

func clock(s string) (h, m int) {
	if _, err := fmt.Sscanf(s, "%d:%d", &h, &m); err != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 2, 0
	}
	return h, m
}

// slot returns the scheduled time of the period containing t, moved by n periods.
func slot(s model.Schedule, t time.Time, n int) time.Time {
	h, m := clock(s.Time)
	y, mo, d := t.Date()
	switch s.Kind {
	case "hourly":
		return time.Date(y, mo, d, t.Hour(), m, 0, 0, t.Location()).Add(time.Duration(n) * time.Hour)
	case "daily":
		return time.Date(y, mo, d+n, h, m, 0, 0, t.Location())
	case "weekly":
		return time.Date(y, mo, d+(s.Weekday-int(t.Weekday()))+7*n, h, m, 0, 0, t.Location())
	case "monthly":
		first := time.Date(y, mo+time.Month(n), 1, h, m, 0, 0, t.Location())
		last := time.Date(first.Year(), first.Month()+1, 0, 0, 0, 0, 0, t.Location()).Day()
		return time.Date(first.Year(), first.Month(), max(1, min(s.Day, last)), h, m, 0, 0, t.Location())
	}
	return time.Time{}
}

// PrevDue is the latest scheduled time not after now.
func PrevDue(s model.Schedule, now time.Time) time.Time {
	for n := 1; n >= -2; n-- {
		if t := slot(s, now, n); !t.IsZero() && !t.After(now) {
			return t
		}
	}
	return time.Time{}
}

// NextDue is the first scheduled time after now.
func NextDue(s model.Schedule, now time.Time) time.Time {
	for n := -1; n <= 2; n++ {
		if t := slot(s, now, n); t.After(now) {
			return t
		}
	}
	return time.Time{}
}

// Prune returns the indexes of times to delete. An empty rule keeps everything.
func Prune(times []time.Time, k model.Keep) []int {
	if k.Zero() {
		return nil
	}
	order := make([]int, len(times))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return times[order[a]].After(times[order[b]]) })
	keep := map[int]bool{}
	for i := 0; i < len(order) && i < k.Last; i++ {
		keep[order[i]] = true
	}
	period := func(n int, key func(time.Time) string) {
		seen := map[string]bool{}
		for _, i := range order {
			p := key(times[i])
			if seen[p] {
				continue
			}
			if len(seen) >= n {
				return
			}
			seen[p] = true
			keep[i] = true
		}
	}
	period(k.Daily, func(t time.Time) string { return t.Format("2006-01-02") })
	period(k.Weekly, func(t time.Time) string { y, w := t.ISOWeek(); return fmt.Sprint(y, "-", w) })
	period(k.Monthly, func(t time.Time) string { return t.Format("2006-01") })
	var del []int
	for _, i := range order {
		if !keep[i] {
			del = append(del, i)
		}
	}
	return del
}
