package validator

import (
	"regexp"
	"strconv"
	"strings"
)

// Detail is the machine-readable form of a validation message: a stable
// code and the figures in the message, so a client can word it in its own
// language. The English message stays the reference text.
type Detail struct {
	Code   string         `json:"code"`
	Params map[string]any `json:"params,omitempty"`
}

// rule maps one message shape to a code. Named groups become params;
// numeric ones are sent as numbers. A leading "<field> " subject, as in
// "recorded_at must be provided", is captured as the "subject" param.
type rule struct {
	rx   *regexp.Regexp
	code string
}

func r(pattern, code string) rule {
	return rule{regexp.MustCompile(`^(?:(?P<subject>[a-z0-9_]+) )?` + pattern + `$`), code}
}

func exact(message, code string) rule {
	return rule{regexp.MustCompile(`^` + regexp.QuoteMeta(message) + `$`), code}
}

// rules is every validation message the API sends. TestEveryMessageHasACode
// fails when a Check or AddError message in the code matches none of them.
var rules = []rule{
	r(`must be provided(?: \(an empty list removes the groups\))?`, "required"),
	r(`must be a valid email form`, "invalid_email"),
	r(`must not be more than (?P<max>\d+) (?P<unit>characters|bytes) long`, "too_long"),
	r(`must be at least (?P<min>\d+) (?P<unit>characters|bytes) long`, "too_short"),
	r(`must be (?P<length>\d+) bytes long`, "token_format"),
	r(`must be greater than zero`, "must_be_positive"),
	r(`must not be negative`, "not_negative"),
	r(`must be a positive integer`, "positive_integer"),
	r(`must be a scheme with rates`, "scheme_without_rates"),
	r(`must be an integer value`, "integer"),
	r(`must be an http or https URL`, "invalid_url"),
	r(`must be (?:a number )?between (?P<min>-?[\d.]+) and (?P<max>-?[\d.]+)`, "between"),
	r(`must be below (?P<max>[\d.]+)`, "below"),
	r(`must be a maximum of (?P<max>\d+)(?P<million> million)?`, "at_most"),
	r(`to_kwh must be greater than from_kwh and below (?P<max>\d+)`, "band_range"),
	r(`does not exist`, "not_found"),
	r(`must be an IANA time zone such as Africa/Cairo`, "invalid_timezone"),
	r(`latitude and longitude must be given together`, "coordinates_together"),
	r(`must be one of: (?P<values>[a-z0-9_, ]+)`, "one_of"),
	r(`must be (?P<values>5min or hour)`, "one_of"),
	r(`must be a date in YYYY-MM-DD format`, "invalid_date"),
	r(`must be a month in YYYY-MM format`, "invalid_month"),
	r(`must be an RFC 3339 time, e\.g\. (?P<example>\S+)`, "invalid_time"),
	r(`must be before to`, "before_end"),
	r(`must not be after to`, "not_after_end"),
	r(`the range must not exceed (?P<max>\d+) months`, "range_too_long"),
	r(`the range is too long for this resolution`, "range_too_long_for_resolution"),
	r(`must contain at least one (?P<item>[a-z]+)`, "min_items"),
	r(`must not contain more than (?P<max>\d+) (?P<item>[a-z]+)`, "max_items"),
	r(`must not contain duplicate values`, "duplicates"),
	r(`must not be more than (?P<max>\d+) days old`, "too_old"),
	r(`must not be in the future`, "in_future"),
	r(`must be finite numbers`, "not_finite"),
	r(`must be unique within the request`, "duplicates"),
	r(`invalid sort value`, "invalid_sort"),
	r(`(?P<item>tier|group)_no must run 1, 2, 3\.\.\. in order`, "band_numbering"),
	r(`the first (?P<item>tier|group) must start at 0 kWh`, "band_first_start"),
	r(`each (?P<item>tier|group) must start where the previous one ends`, "band_gap"),
	r(`only the last (?P<item>tier|group) may have no upper bound \(to_kwh null\)`, "band_open_middle"),
	r(`the last (?P<item>tier|group) must have no upper bound \(to_kwh null\)`, "band_closed_last"),
	r(`group (?P<group>\d+): .+`, "group_invalid"),
	exact("invalid or expired activation token", "expired_activation_token"),
	exact("invalid or expired password reset token", "expired_reset_token"),
	exact("either a tariff scheme or a flat electricity rate must be provided", "tariff_required"),
	exact("a user with this email already exists", "email_taken"),
	exact("a device with this uid is already registered", "device_uid_taken"),
	exact("you can't remove admin:access from yourself", "self_admin_access"),
	exact("you can't deactivate your own account", "self_deactivate"),
}

// Describe returns the code and figures of a validation message, or the
// code "invalid" for a message no rule knows (such as PVGIS's own text).
func Describe(message string) Detail {
	for _, ru := range rules {
		m := ru.rx.FindStringSubmatch(message)
		if m == nil {
			continue
		}
		d := Detail{Code: ru.code}
		for i, name := range ru.rx.SubexpNames() {
			if name == "" || m[i] == "" {
				continue
			}
			if d.Params == nil {
				d.Params = map[string]any{}
			}
			d.Params[name] = param(name, m[i])
		}
		return d
	}
	return Detail{Code: "invalid"}
}

func param(name, value string) any {
	switch name {
	case "values":
		parts := strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ' ' })
		out := make([]string, 0, len(parts))
		for _, p := range parts {
			if p != "or" {
				out = append(out, p)
			}
		}
		return out
	case "million":
		return true
	case "subject", "unit", "item", "example":
		return value
	}
	if n, err := strconv.ParseFloat(value, 64); err == nil {
		return n
	}
	return value
}

// Details describes every message of a validation failure.
func Details(errors map[string]string) map[string]Detail {
	out := make(map[string]Detail, len(errors))
	for k, m := range errors {
		out[k] = Describe(m)
	}
	return out
}
