package jobcron

import (
	"strings"
	"testing"
)

func TestValidateSchedule(t *testing.T) {
	valid := []string{
		"rate(1 minute)", "rate(15 minutes)", "rate(1 hour)", "rate(2 hours)", "rate(1 day)", "rate(7 days)",
		"cron(0 3 * * ? *)", "cron(0/15 * * * ? *)", "cron(0 9 ? * MON-FRI *)", "cron(0 18 L * ? *)",
		"cron(30 2 ? * 6#3 *)", "cron(0 0 1 JAN,JUL ? 2027)", "cron(0 12 15W * ? *)", "cron(5,35 14 * * ? *)",
	}
	valid = append(valid, scheduleExamples...)
	for _, s := range valid {
		if err := ValidateSchedule(s); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
	invalid := []struct{ expr, want string }{
		{"", "--schedule is required"},
		{"rate(1 hours)", "singular: rate(1 hour)"},
		{"rate(5 minute)", "plural: rate(5 minutes)"},
		{"rate(0 minutes)", "positive integer"},
		{"rate(01 hour)", "positive integer"},
		{"rate(30 seconds)", "minute(s), hour(s) or day(s)"},
		{"rate(1 week)", "rate(7 days)"},
		{"rate(1  hour)", "one space"},
		{"rate(hour)", "value and a unit"},
		{"cron(0 3 * * *)", "not Unix cron's 5; e.g. cron(0 3 * * ? *)"},
		{"cron(0 3 * * 1)", "e.g. cron(0 3 ? * 1 *)"},
		{"0 3 * * *", "must be wrapped in cron(...)"},
		{"cron(0 3 * * * *)", "one of day-of-month and day-of-week must be ?"},
		{"cron(0 3 ? * ? *)", "only one of day-of-month and day-of-week can be ?"},
		{"cron(60 3 * * ? *)", "minutes field: 60 is outside 0-59"},
		{"cron(0 24 * * ? *)", "hours field: 24 is outside 0-23"},
		{"cron(0 3 * 13 ? *)", "month field: 13 is outside 1-12"},
		{"cron(0 3 ? * 0 *)", "day-of-week field: 0 is outside 1-7"},
		{"cron(0 ? * * ? *)", `hours field "?"`},
		{"cron(0 3 * * ? * *)", "got 7"},
		{"at(2027-01-01T00:00:00)", "a cron is recurring"},
		{"at(2027-01-01 00:00:00)", "a cron is recurring"},
		{"@hourly", "must be rate(...) or cron(...)"},
		{" rate(1 hour)", "leading/trailing spaces"},
		{`rate(1 hour")`, "minute(s), hour(s) or day(s)"},
	}
	for _, c := range invalid {
		err := ValidateSchedule(c.expr)
		if err == nil {
			t.Errorf("%q: accepted", c.expr)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: error %q does not mention %q", c.expr, err, c.want)
		}
	}
}
