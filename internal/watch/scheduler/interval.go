package scheduler

import (
	"fmt"
	"strings"
	"time"

	"github.com/tsukumogami/niwa/internal/watch"
)

// The interval bounds. Two minutes keeps a pass (a GitHub poll and up to
// three launches) from running into the next; a day is the longest a review
// request should wait.
const (
	DefaultInterval = 5 * time.Minute
	MinInterval     = 2 * time.Minute
	MaxInterval     = 24 * time.Hour
)

// cronIntervals are the intervals a crontab line can express as a steady
// beat: whole minutes dividing 60 and whole hours dividing 24, at least
// MinInterval.
var cronIntervals = func() []time.Duration {
	var out []time.Duration
	for m := 2; m < 60; m++ {
		if 60%m == 0 {
			out = append(out, time.Duration(m)*time.Minute)
		}
	}
	for h := 1; h <= 24; h++ {
		if 24%h == 0 {
			out = append(out, time.Duration(h)*time.Hour)
		}
	}
	return out
}()

// CheckInterval refuses an interval outside MinInterval to MaxInterval, one
// that isn't whole seconds, and on cron one that isn't whole minutes dividing
// 60 or whole hours dividing 24. Each refusal names the nearest valid values.
func CheckInterval(d time.Duration, driver watch.ScheduleDriver) error {
	if d < MinInterval {
		return fmt.Errorf("--every %s is shorter than %s; use %s or more", FormatInterval(d), FormatInterval(MinInterval), FormatInterval(MinInterval))
	}
	if d > MaxInterval {
		return fmt.Errorf("--every %s is longer than %s; use %s or less", FormatInterval(d), FormatInterval(MaxInterval), FormatInterval(MaxInterval))
	}
	if d%time.Second != 0 {
		lo, hi := d.Truncate(time.Second), d.Truncate(time.Second)+time.Second
		return fmt.Errorf("--every %s is not whole seconds; use %s or %s", d, FormatInterval(lo), FormatInterval(hi))
	}
	if driver != watch.DriverCron {
		return nil
	}
	for _, v := range cronIntervals {
		if v == d {
			return nil
		}
	}
	var below, above time.Duration
	for _, v := range cronIntervals {
		if v < d {
			below = v
		}
		if v > d && above == 0 {
			above = v
		}
	}
	var near []string
	if below != 0 {
		near = append(near, FormatInterval(below))
	}
	if above != 0 {
		near = append(near, FormatInterval(above))
	}
	return fmt.Errorf("--every %s can't be kept by cron, which runs at whole minutes dividing 60 or whole hours dividing 24; the nearest it can keep are %s",
		FormatInterval(d), strings.Join(near, " and "))
}

// FormatInterval writes d the way --every reads it: 5m, 2h, 90s.
func FormatInterval(d time.Duration) string {
	switch {
	case d > 0 && d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d > 0 && d%time.Minute == 0:
		return fmt.Sprintf("%dm", d/time.Minute)
	case d%time.Second == 0:
		return fmt.Sprintf("%ds", d/time.Second)
	default:
		return d.String()
	}
}

// cronTimes is the crontab time fields for an interval CheckInterval accepted
// on cron.
func cronTimes(d time.Duration) (string, error) {
	switch {
	case d%time.Hour == 0:
		h := int(d / time.Hour)
		switch h {
		case 1:
			return "0 * * * *", nil
		case 24:
			return "0 0 * * *", nil
		default:
			return fmt.Sprintf("0 */%d * * *", h), nil
		}
	case d%time.Minute == 0 && d < time.Hour:
		return fmt.Sprintf("*/%d * * * *", int(d/time.Minute)), nil
	}
	return "", CheckInterval(d, watch.DriverCron)
}
