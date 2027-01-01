package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"unicode"

	"github.com/solcreek/terraform-provider-googleads/googleads"
	"github.com/spf13/cobra"
)

var selectPattern = regexp.MustCompile(`(?is)^\s*SELECT\s+(.+?)\s+FROM\s`)

func newQuery() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "query GAQL",
		Short: "Run a query in the Google Ads Query Language",
		Long: "Run a query in the Google Ads Query Language. GAQL is the query, or - to read it\n" +
			"from stdin. Under --json the rows are as Google sends them: 64-bit integers are\n" +
			"strings, and money is in millionths (costMicros).\n" +
			"Fields: https://developers.google.com/google-ads/api/fields/v26/overview",
		Example: "  " + name + " query \"SELECT campaign.id, campaign.name FROM campaign\"\n" +
			"  " + name + " query - --json < query.gaql",
		Args: usageArgs(cobra.ExactArgs(1)),
	}
	limit, acct := limitFlag(cmd), accountFlags(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		query := args[0]
		if query == "-" {
			if isTerminal(os.Stdin) {
				return usageError{errors.New("- reads the query from stdin: pipe one in")}
			}
			b, err := io.ReadAll(os.Stdin)
			if err != nil {
				return fmt.Errorf("cannot read stdin: %w", err)
			}
			query = string(b)
		}
		query = strings.TrimSpace(query)
		if strings.IndexFunc(query, func(r rune) bool { return unicode.IsControl(r) && !strings.ContainsRune("\n\r\t", r) }) >= 0 {
			return usageError{errors.New("the query contains a control character")}
		}
		m := selectPattern.FindStringSubmatch(query)
		if m == nil {
			return usageError{errors.New("a query is SELECT fields FROM resource")}
		}
		var fields []string
		for f := range strings.SplitSeq(m[1], ",") {
			if f = strings.TrimSpace(f); f != "" {
				fields = append(fields, f)
			}
		}
		return acct.with(func(s session) error {
			rows, err := s.search(query)
			if err != nil {
				return err
			}
			shown := capped(rows, limit.n)
			if asJSON {
				return printJSON(struct {
					CustomerID string `json:"customerId"`
					page[googleads.Row]
				}{s.customer, shown})
			}
			columns := make([]column, len(fields))
			for i, f := range fields {
				columns[i].title = f
			}
			table := make([][]string, 0, shown.Shown)
			for _, r := range shown.Items {
				line := make([]string, len(fields))
				for i, f := range fields {
					line[i] = plainValue(r.Value(f))
				}
				table = append(table, line)
			}
			printTable(cmd.OutOrStdout(), columns, table)
			return nil
		})
	}
	return cmd
}

func plainValue(v any) string {
	switch v := v.(type) {
	case nil:
		return "-"
	case string:
		return v
	case map[string]any, []any:
		b, _ := json.Marshal(v)
		return string(b)
	default:
		return fmt.Sprint(v)
	}
}
