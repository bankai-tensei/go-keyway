package jobcron

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// scheduleForms are the prefixes of the schedule expressions a cron may
// use. It must equal cronScheduleForms in infra/stack.go, which addCron
// checks (TestScheduleFormsMatchInfra parses it). at(...) is not one: a
// cron is recurring.
var scheduleForms = []string{"rate(", "cron("}

// scheduleExamples are valid expressions, at least one per form; the help
// text lists them and the tests feed them to both validators.
var scheduleExamples = []string{"rate(1 hour)", "rate(15 minutes)", "rate(2 days)", "cron(0 3 * * ? *)"}

// scheduleHelp ends every schedule error.
var scheduleHelp = "EventBridge Scheduler expressions (UTC): " + strings.Join(scheduleExamples, ", ") +
	" (cron has 6 fields: minutes hours day-of-month month day-of-week year)"

var (
	rateRE = regexp.MustCompile(`^rate\((.*)\)$`)
	cronRE = regexp.MustCompile(`^cron\((.*)\)$`)
	atRE   = regexp.MustCompile(`^at\(`)
)

// ValidateSchedule checks that expr is a syntactically valid EventBridge
// Scheduler schedule expression for a recurring cron: rate(value unit) or
// cron(6 fields). It catches the usual mistakes (a singular or
// plural unit that does not agree with the value, a 5-field Unix cron, a
// missing ?) with a message that says how to fix them. It is not a full
// validator: CloudFormation has the last word at deploy time.
func ValidateSchedule(expr string) error {
	fail := func(format string, args ...any) error {
		return fmt.Errorf("--schedule %q: %s. %s", expr, fmt.Sprintf(format, args...), scheduleHelp)
	}
	switch {
	case expr == "":
		return fmt.Errorf("--schedule is required for a cron, e.g. --schedule \"rate(1 hour)\". %s", scheduleHelp)
	case expr != strings.TrimSpace(expr):
		return fail("remove the leading/trailing spaces")
	}
	if m := rateRE.FindStringSubmatch(expr); m != nil {
		return checkRate(m[1], fail)
	}
	if m := cronRE.FindStringSubmatch(expr); m != nil {
		return checkCron(m[1], fail)
	}
	if atRE.MatchString(expr) {
		return fail("a cron is recurring, so one-off at(...) schedules are not supported. " +
			"For work that runs once, enqueue a job (go run ./tools/gen job), or invoke the cron function once by hand; " +
			"for a recurring schedule use rate(...) or cron(...)")
	}
	if f := strings.Fields(expr); len(f) == 5 || len(f) == 6 {
		return fail("a cron expression must be wrapped in cron(...) and have 6 fields, e.g. cron(%s)", sixFields(f))
	}
	return fail("must be rate(...) or cron(...)")
}

func checkRate(body string, fail func(string, ...any) error) error {
	parts := strings.Split(body, " ")
	if len(parts) != 2 {
		return fail("rate() takes a value and a unit separated by one space, e.g. rate(1 hour) or rate(5 minutes)")
	}
	n, err := strconv.Atoi(parts[0])
	if err != nil || n < 1 || parts[0] != strconv.Itoa(n) {
		return fail("the rate value must be a positive integer without sign or leading zeros, e.g. rate(5 minutes)")
	}
	unit := parts[1]
	base := strings.TrimSuffix(unit, "s")
	switch base {
	case "minute", "hour", "day":
	default:
		return fail("the rate unit must be minute(s), hour(s) or day(s) (no seconds or weeks; 1 week is rate(7 days))")
	}
	switch {
	case n == 1 && unit != base:
		return fail("with the value 1 the unit is singular: rate(1 %s)", base)
	case n > 1 && unit == base:
		return fail("with a value above 1 the unit is plural: rate(%d %ss)", n, base)
	}
	return nil
}

// cronField describes one field of an EventBridge cron expression.
type cronField struct {
	name     string
	min, max int
	chars    string // allowed characters besides digits , - * /
	names    bool   // three-letter names (JAN, MON) allowed
}

var cronFields = []cronField{
	{name: "minutes", min: 0, max: 59},
	{name: "hours", min: 0, max: 23},
	{name: "day-of-month", min: 1, max: 31, chars: "?LW"},
	{name: "month", min: 1, max: 12, names: true},
	{name: "day-of-week", min: 1, max: 7, chars: "?L#", names: true},
	{name: "year", min: 1970, max: 2199},
}

func checkCron(body string, fail func(string, ...any) error) error {
	f := strings.Fields(body)
	if strings.Join(f, " ") != body {
		return fail("separate the cron fields with single spaces")
	}
	switch {
	case len(f) == 5:
		return fail("EventBridge cron has 6 fields (minutes hours day-of-month month day-of-week year), not Unix cron's 5; e.g. cron(%s)", sixFields(f))
	case len(f) != 6:
		return fail("EventBridge cron has 6 fields (minutes hours day-of-month month day-of-week year), got %d", len(f))
	}
	var problems []string
	for i, spec := range cronFields {
		if p := checkCronField(spec, f[i]); p != "" {
			problems = append(problems, p)
		}
	}
	dom, dow := f[2] == "?", f[4] == "?"
	switch {
	case !dom && !dow:
		problems = append(problems, "one of day-of-month and day-of-week must be ? (e.g. cron(0 3 * * ? *) daily, cron(0 3 ? * MON *) on Mondays)")
	case dom && dow:
		problems = append(problems, "only one of day-of-month and day-of-week can be ?")
	}
	if len(problems) > 0 {
		return fail("%s", strings.Join(problems, "; "))
	}
	return nil
}

var cronNameRE = regexp.MustCompile(`[A-Za-z]+`)

func checkCronField(spec cronField, v string) string {
	for _, r := range v {
		ok := (r >= '0' && r <= '9') || strings.ContainsRune(",-*/", r) || strings.ContainsRune(spec.chars, r) ||
			(spec.names && ((r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z')))
		if !ok {
			return fmt.Sprintf("%s field %q: %q is not allowed there", spec.name, v, r)
		}
	}
	if spec.names {
		v = cronNameRE.ReplaceAllString(v, "1") // names stand for valid values
	}
	for item := range strings.SplitSeq(v, ",") {
		rng, step, hasStep := strings.Cut(item, "/")
		if hasStep {
			if n, err := strconv.Atoi(step); err != nil || n < 1 {
				return fmt.Sprintf("%s field: the increment after / must be a positive integer", spec.name)
			}
		}
		for bound := range strings.SplitSeq(rng, "-") {
			bound = strings.TrimRight(bound, "LW")
			if i := strings.IndexByte(bound, '#'); i >= 0 {
				bound = bound[:i]
			}
			if bound == "" || bound == "*" || bound == "?" {
				continue
			}
			n, err := strconv.Atoi(bound)
			if err != nil {
				return fmt.Sprintf("%s field %q: cannot read %q", spec.name, v, bound)
			}
			if n < spec.min || n > spec.max {
				return fmt.Sprintf("%s field: %d is outside %d-%d", spec.name, n, spec.min, spec.max)
			}
		}
	}
	return ""
}

// sixFields turns 5 or 6 Unix-style cron fields into an EventBridge
// suggestion: year * appended, and ? in day-of-week (or day-of-month).
func sixFields(f []string) string {
	g := append([]string(nil), f...)
	if len(g) == 5 {
		g = append(g, "*")
	}
	switch {
	case g[2] == "?" || g[4] == "?":
	case g[4] == "*":
		g[4] = "?"
	default:
		g[2] = "?"
	}
	return strings.Join(g, " ")
}
