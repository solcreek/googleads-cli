package main

import (
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"

	"golang.org/x/text/width"
)

// column is a column of a table for people. Numbers align to the right.
type column struct {
	title  string
	number bool
}

// printTable aligns by display width: text/tabwriter counts characters, and a
// Chinese one takes two cells.
func printTable(w io.Writer, columns []column, rows [][]string) {
	widths := make([]int, len(columns))
	lines := make([][]string, 0, len(rows)+1)
	titles := make([]string, len(columns))
	for i, c := range columns {
		titles[i] = c.title
	}
	for _, row := range append([][]string{titles}, rows...) {
		line := make([]string, len(row))
		for i, cell := range row {
			line[i] = printable(cell)
			widths[i] = max(widths[i], cells(line[i]))
		}
		lines = append(lines, line)
	}
	for _, line := range lines {
		var b strings.Builder
		for i, cell := range line {
			pad := strings.Repeat(" ", widths[i]-cells(cell))
			if i > 0 {
				b.WriteString("  ")
			}
			if columns[i].number {
				b.WriteString(pad + cell)
			} else {
				b.WriteString(cell + pad)
			}
		}
		_, _ = fmt.Fprintln(w, strings.TrimRight(b.String(), " "))
	}
}

func cells(s string) int {
	n := 0
	for _, r := range s {
		switch width.LookupRune(r).Kind() {
		case width.EastAsianWide, width.EastAsianFullwidth:
			n += 2
		default:
			n++
		}
	}
	return n
}

// grouped writes a number with a thousands separator.
func grouped(v float64, decimals int) string {
	s := strconv.FormatFloat(math.Abs(v), 'f', decimals, 64)
	whole, fraction, _ := strings.Cut(s, ".")
	for i := len(whole) - 3; i > 0; i -= 3 {
		whole = whole[:i] + "," + whole[i:]
	}
	if fraction != "" {
		whole += "." + fraction
	}
	if v < 0 && strings.Trim(s, "0.") != "" {
		whole = "-" + whole
	}
	return whole
}

func optional(v *float64, decimals int) string {
	if v == nil {
		return "-"
	}
	return grouped(*v, decimals)
}

func inCurrency(title string, currency *string) string {
	if currency == nil {
		return title
	}
	return title + " (" + *currency + ")"
}
