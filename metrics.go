package main

import (
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/solcreek/terraform-provider-googleads/googleads"
	"github.com/spf13/cobra"
)

// number reads a number of a row, whether Google wrote it as a number or, for
// 64-bit integers, as a string. It is nil when the row has none.
func number(row googleads.Row, path string) *float64 {
	v := row.Value(path)
	if v == nil {
		return nil
	}
	n, err := strconv.ParseFloat(fmt.Sprint(v), 64)
	if err != nil {
		return nil
	}
	return &n
}

// metric is a number that Google leaves out when it is zero.
func metric(row googleads.Row, path string) float64 {
	if n := number(row, path); n != nil {
		return *n
	}
	return 0
}

// money turns an amount in millionths, as Google writes it, into units of the
// account's currency.
func money(micros *float64) *float64 {
	if micros == nil {
		return nil
	}
	v := *micros / 1e6
	return &v
}

// per divides, rounded to a millionth, or is nil where there is nothing to
// divide by.
func per(amount, by float64) *float64 {
	if by == 0 {
		return nil
	}
	v := math.Round(amount/by*1e6) / 1e6
	return &v
}

func text(row googleads.Row, path string) *string {
	if s := row.Text(path); s != "" {
		return &s
	}
	return nil
}

// dateRange is the period that a command reads, in the account's time zone.
type dateRange struct {
	During string `json:"during,omitempty"`
	Since  string `json:"since,omitempty"`
	Until  string `json:"until,omitempty"`
}

type dateFlags struct {
	during       choices
	since, until string
}

func periodFlags(cmd *cobra.Command) *dateFlags {
	d := &dateFlags{during: choices{one: true, values: []string{"LAST_30_DAYS"}, allowed: []string{
		"TODAY", "YESTERDAY", "LAST_7_DAYS", "LAST_14_DAYS", "LAST_30_DAYS", "THIS_WEEK_MON_TODAY", "THIS_WEEK_SUN_TODAY",
		"LAST_WEEK_MON_SUN", "LAST_WEEK_SUN_SAT", "LAST_BUSINESS_WEEK", "THIS_MONTH", "LAST_MONTH",
	}}}
	f := cmd.Flags()
	f.Var(&d.during, "during", "`PERIOD`, as GAQL names it: TODAY, YESTERDAY, LAST_7_DAYS,\nLAST_14_DAYS, LAST_30_DAYS, LAST_BUSINESS_WEEK, LAST_WEEK_MON_SUN,\nLAST_WEEK_SUN_SAT, THIS_WEEK_MON_TODAY, THIS_WEEK_SUN_TODAY,\nTHIS_MONTH, LAST_MONTH; the LAST_ ones leave today out\n")
	f.StringVar(&d.since, "since", "", "first `DATE`, YYYY-MM-DD; with --until, in place of --during")
	f.StringVar(&d.until, "until", "", "last `DATE`, YYYY-MM-DD; with --since")
	return d
}

func (d *dateFlags) parse(cmd *cobra.Command) (dateRange, error) {
	if d.since == "" && d.until == "" {
		return dateRange{During: d.during.String()}, nil
	}
	switch {
	case cmd.Flags().Changed("during"):
		return dateRange{}, usageError{fmt.Errorf("pass either --during, or --since and --until")}
	case d.since == "" || d.until == "":
		return dateRange{}, usageError{fmt.Errorf("--since and --until go together")}
	}
	for flag, v := range map[string]string{"--since": d.since, "--until": d.until} {
		if _, err := time.Parse(time.DateOnly, v); err != nil {
			return dateRange{}, usageError{fmt.Errorf("%s takes a date such as 2026-01-31, got %q", flag, v)}
		}
	}
	if d.since > d.until {
		return dateRange{}, usageError{fmt.Errorf("--since %s is after --until %s", d.since, d.until)}
	}
	return dateRange{Since: d.since, Until: d.until}, nil
}

// where is the condition of a query for the period.
func (d dateRange) where() string {
	if d.During != "" {
		return "segments.date DURING " + d.During
	}
	return "segments.date BETWEEN '" + d.Since + "' AND '" + d.Until + "'"
}
