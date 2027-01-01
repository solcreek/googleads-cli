package main

import (
	"cmp"
	"slices"
	"strings"

	"github.com/solcreek/terraform-provider-googleads/googleads"
	"github.com/spf13/cobra"
)

var dimensions = []string{"campaign", "ad-group", "network", "device", "date"}

var reportMetrics = []string{
	"metrics.impressions", "metrics.clicks", "metrics.cost_micros", "metrics.conversions", "metrics.conversions_value",
	"metrics.all_conversions", "metrics.all_conversions_value",
}

type performance struct {
	Impressions           float64  `json:"impressions"`
	Clicks                float64  `json:"clicks"`
	Cost                  float64  `json:"cost"`
	AverageCPC            *float64 `json:"averageCpc"`
	Conversions           float64  `json:"conversions"`
	ConversionsValue      float64  `json:"conversionsValue"`
	CostPerConversion     *float64 `json:"costPerConversion"`
	AllConversions        float64  `json:"allConversions"`
	AllConversionsValue   float64  `json:"allConversionsValue"`
	CostPerAllConversions *float64 `json:"costPerAllConversions"`
}

type reportRow struct {
	Date         *string `json:"date,omitempty"`
	CampaignID   *string `json:"campaignId,omitempty"`
	CampaignName *string `json:"campaignName,omitempty"`
	AdGroupID    *string `json:"adGroupId,omitempty"`
	AdGroupName  *string `json:"adGroupName,omitempty"`
	Network      *string `json:"network,omitempty"`
	Device       *string `json:"device,omitempty"`
	performance
}

// reportQuery reads the metrics from the smallest thing that the report names,
// so that Google adds up everything below it.
func reportQuery(by []string, period dateRange) string {
	from := "customer"
	fields := []string{"customer.currency_code", "customer.time_zone"}
	if slices.Contains(by, "campaign") {
		from = "campaign"
		fields = append(fields, "campaign.id", "campaign.name")
	}
	if slices.Contains(by, "ad-group") {
		from = "ad_group"
		fields = append(fields, "ad_group.id", "ad_group.name")
	}
	for dimension, field := range map[string]string{
		"network": "segments.ad_network_type", "device": "segments.device", "date": "segments.date",
	} {
		if slices.Contains(by, dimension) {
			fields = append(fields, field)
		}
	}
	slices.Sort(fields)
	return "SELECT " + strings.Join(append(fields, reportMetrics...), ", ") + " FROM " + from + " WHERE " + period.where()
}

func newReport() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "report",
		Short: "Report cost, clicks and conversions by campaign, ad group, network, device or date",
		Long: "Report cost, clicks and conversions, the most expensive first, or by date.\n" +
			"conversions counts the actions that bidding aims for; allConversions counts every\n" +
			"action. Performance Max and Smart campaigns report no ad groups, so --by ad-group\nleaves them out.",
		Example: "  " + name + " report\n  " + name + " report --by network --during LAST_7_DAYS\n  " +
			name + " report --by campaign,date --since 2026-01-01 --until 2026-01-31 --limit 0 --json",
		Args: usageArgs(cobra.NoArgs),
	}
	by := &choices{allowed: dimensions, values: []string{"campaign"}}
	cmd.Flags().Var(by, "by", "what a row stands for, one or more `DIMENSIONS`: campaign,\nad-group, network, device, date")
	dates, limit, acct := periodFlags(cmd), limitFlag(cmd), accountFlags(cmd)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		period, err := dates.parse(cmd)
		if err != nil {
			return err
		}
		return acct.with(func(s session) error {
			query := reportQuery(by.values, period)
			rows, err := s.search(query)
			if err != nil {
				return err
			}
			var currency, zone *string
			all := make([]reportRow, 0, len(rows))
			for _, r := range rows {
				currency, zone = text(r, "customer.currency_code"), text(r, "customer.time_zone")
				all = append(all, readReport(r))
			}
			slices.SortFunc(all, compareReport)
			totals := sum(all)
			shown := capped(all, limit.n)
			if asJSON {
				return printJSON(struct {
					CustomerID string      `json:"customerId"`
					Currency   *string     `json:"currency"`
					TimeZone   *string     `json:"timeZone"`
					DateRange  dateRange   `json:"dateRange"`
					By         []string    `json:"by"`
					Totals     performance `json:"totals"`
					Queries    []string    `json:"queries"`
					page[reportRow]
				}{s.customer, currency, zone, period, by.values, totals, []string{query}, shown})
			}
			printReport(cmd, by.values, currency, shown.Items, totals)
			return nil
		})
	}
	return cmd
}

func readReport(r googleads.Row) reportRow {
	return reportRow{
		Date:       text(r, "segments.date"),
		CampaignID: text(r, "campaign.id"), CampaignName: text(r, "campaign.name"),
		AdGroupID: text(r, "ad_group.id"), AdGroupName: text(r, "ad_group.name"),
		Network: text(r, "segments.ad_network_type"), Device: text(r, "segments.device"),
		performance: performance{
			Impressions: metric(r, "metrics.impressions"), Clicks: metric(r, "metrics.clicks"),
			Cost:        metric(r, "metrics.cost_micros") / 1e6,
			Conversions: metric(r, "metrics.conversions"), ConversionsValue: metric(r, "metrics.conversions_value"),
			AllConversions: metric(r, "metrics.all_conversions"), AllConversionsValue: metric(r, "metrics.all_conversions_value"),
		}.withRates(),
	}
}

func (p performance) withRates() performance {
	p.AverageCPC = per(p.Cost, p.Clicks)
	p.CostPerConversion = per(p.Cost, p.Conversions)
	p.CostPerAllConversions = per(p.Cost, p.AllConversions)
	return p
}

// compareReport puts dates in order, then the highest cost first. The names
// settle a tie, so that a rerun prints the same.
func compareReport(a, b reportRow) int {
	key := func(r reportRow) string {
		return strings.Join([]string{dash(r.CampaignID), dash(r.AdGroupID), dash(r.Network), dash(r.Device)}, "\x00")
	}
	return cmp.Or(
		cmp.Compare(dash(a.Date), dash(b.Date)),
		cmp.Compare(b.Cost, a.Cost), cmp.Compare(b.Clicks, a.Clicks), cmp.Compare(b.Impressions, a.Impressions),
		cmp.Compare(key(a), key(b)),
	)
}

func sum(rows []reportRow) performance {
	var t performance
	for _, r := range rows {
		t.Impressions += r.Impressions
		t.Clicks += r.Clicks
		t.Cost += r.Cost
		t.Conversions += r.Conversions
		t.ConversionsValue += r.ConversionsValue
		t.AllConversions += r.AllConversions
		t.AllConversionsValue += r.AllConversionsValue
	}
	// Adding fractions leaves dust in the last digits.
	for _, v := range []*float64{&t.Cost, &t.Conversions, &t.ConversionsValue, &t.AllConversions, &t.AllConversionsValue} {
		*v = *per(*v, 1)
	}
	return t.withRates()
}

func printReport(cmd *cobra.Command, by []string, currency *string, rows []reportRow, totals performance) {
	columns := []column{
		{"IMPRESSIONS", true}, {"CLICKS", true}, {inCurrency("COST", currency), true}, {"CPC", true},
		{"CONVERSIONS", true}, {"ALL CONVERSIONS", true}, {"COST / ALL CONV.", true},
	}
	numbers := func(p performance) []string {
		return []string{
			grouped(p.Impressions, 0), grouped(p.Clicks, 0), grouped(p.Cost, 2), optional(p.AverageCPC, 2),
			grouped(p.Conversions, 2), grouped(p.AllConversions, 2), optional(p.CostPerAllConversions, 2),
		}
	}
	for _, d := range by {
		columns = append(columns, column{strings.ToUpper(strings.ReplaceAll(d, "-", " ")), false})
	}
	table := make([][]string, 0, len(rows)+1)
	for _, r := range rows {
		line := numbers(r.performance)
		for _, d := range by {
			line = append(line, dash(map[string]*string{
				"campaign": r.CampaignName, "ad-group": r.AdGroupName, "network": r.Network, "device": r.Device, "date": r.Date,
			}[d]))
		}
		table = append(table, line)
	}
	total := append(numbers(totals), make([]string, len(by))...)
	total[len(total)-len(by)] = "TOTAL"
	printTable(cmd.OutOrStdout(), columns, append(table, total))
}
