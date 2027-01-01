package main

import (
	"cmp"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/solcreek/terraform-provider-googleads/googleads"
	"github.com/spf13/cobra"
)

// searchTerm leaves conversions null where Google does not report them, which
// is not the same as none.
type searchTerm struct {
	Term           string   `json:"term"`
	CampaignID     string   `json:"campaignId"`
	CampaignName   *string  `json:"campaignName"`
	Impressions    float64  `json:"impressions"`
	Clicks         float64  `json:"clicks"`
	Cost           float64  `json:"cost"`
	AverageCPC     *float64 `json:"averageCpc"`
	Conversions    *float64 `json:"conversions"`
	AllConversions *float64 `json:"allConversions"`
}

type problem struct {
	Input string `json:"input"`
	Error string `json:"error"`
}

const (
	termView      = "campaign_search_term_view"
	smartTermView = "smart_campaign_search_term_view"
)

// termQueries reads Smart campaigns apart: they have a view of their own, which
// carries neither the campaign's name nor the account's currency.
func termQueries(period dateRange) []string {
	return []string{
		"SELECT campaign_search_term_view.search_term, campaign.id, metrics.impressions, metrics.clicks, metrics.cost_micros, " +
			"metrics.conversions, metrics.all_conversions FROM " + termView + " WHERE " + period.where(),
		"SELECT smart_campaign_search_term_view.search_term, smart_campaign_search_term_view.campaign, metrics.impressions, " +
			"metrics.clicks, metrics.cost_micros FROM " + smartTermView + " WHERE " + period.where(),
		"SELECT customer.currency_code, customer.time_zone, campaign.id, campaign.name FROM campaign",
	}
}

func newSearchTerms() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "search-terms",
		Short: "List what people searched for when an ad showed",
		Long: "List what people searched for when an ad showed, the most expensive first.\n" +
			"Google leaves out terms that few people searched for, so their cost is less than\n" +
			"the cost of the campaigns. It reports no conversions for Smart campaigns.",
		Example: "  " + name + " search-terms\n  " + name + " search-terms --during LAST_7_DAYS --limit 0 --json",
		Args:    usageArgs(cobra.NoArgs),
	}
	dates, limit, acct := periodFlags(cmd), limitFlag(cmd), accountFlags(cmd)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		period, err := dates.parse(cmd)
		if err != nil {
			return err
		}
		return acct.with(func(s session) error {
			queries := termQueries(period)
			results, errs := make([][]googleads.Row, len(queries)), make([]error, len(queries))
			var wg sync.WaitGroup
			for i, q := range queries {
				wg.Go(func() { results[i], errs[i] = s.search(q) })
			}
			wg.Wait()
			// Without any search terms there is no result, whatever else was read.
			if errs[0] != nil && errs[1] != nil {
				return errs[0]
			}
			problems := []problem{}
			for i, input := range []string{termView, smartTermView, "campaign"} {
				if errs[i] != nil {
					problems = append(problems, problem{input, errs[i].Error()})
				}
			}
			all, currency, zone := readTerms(results)
			shown := capped(all, limit.n)
			if asJSON {
				err = printJSON(struct {
					CustomerID string    `json:"customerId"`
					Currency   *string   `json:"currency"`
					TimeZone   *string   `json:"timeZone"`
					DateRange  dateRange `json:"dateRange"`
					Queries    []string  `json:"queries"`
					Problems   []problem `json:"problems,omitempty"`
					page[searchTerm]
				}{s.customer, currency, zone, period, queries, problems, shown})
				if err != nil {
					return err
				}
			} else {
				printTerms(cmd, currency, shown.Items)
			}
			for _, p := range problems {
				fmt.Fprintf(os.Stderr, "%s: cannot read %s: %s\n", name, p.Input, printable(p.Error))
			}
			if len(problems) > 0 {
				return partialError{fmt.Errorf("%d queries failed", len(problems))}
			}
			return nil
		})
	}
	return cmd
}

func readTerms(results [][]googleads.Row) (all []searchTerm, currency, zone *string) {
	names := map[string]*string{}
	for _, r := range results[2] {
		currency, zone = text(r, "customer.currency_code"), text(r, "customer.time_zone")
		names[r.Text("campaign.id")] = text(r, "campaign.name")
	}
	add := func(r googleads.Row, term, campaignID string, conversions, allConversions *float64) {
		cost, clicks := metric(r, "metrics.cost_micros")/1e6, metric(r, "metrics.clicks")
		all = append(all, searchTerm{
			Term: term, CampaignID: campaignID, CampaignName: names[campaignID],
			Impressions: metric(r, "metrics.impressions"), Clicks: clicks, Cost: cost, AverageCPC: per(cost, clicks),
			Conversions: conversions, AllConversions: allConversions,
		})
	}
	for _, r := range results[0] {
		conversions, allConversions := metric(r, "metrics.conversions"), metric(r, "metrics.all_conversions")
		add(r, r.Text(termView+".search_term"), r.Text("campaign.id"), &conversions, &allConversions)
	}
	for _, r := range results[1] {
		_, _, id, _ := googleads.SplitName(r.Text(smartTermView + ".campaign"))
		add(r, r.Text(smartTermView+".search_term"), id, nil, nil)
	}
	slices.SortFunc(all, func(a, b searchTerm) int {
		return cmp.Or(
			cmp.Compare(b.Cost, a.Cost), cmp.Compare(b.Clicks, a.Clicks), cmp.Compare(b.Impressions, a.Impressions),
			strings.Compare(a.Term, b.Term), strings.Compare(a.CampaignID, b.CampaignID),
		)
	})
	return all, currency, zone
}

func printTerms(cmd *cobra.Command, currency *string, terms []searchTerm) {
	table := make([][]string, 0, len(terms))
	for _, t := range terms {
		where := t.CampaignID
		if t.CampaignName != nil {
			where = *t.CampaignName
		}
		table = append(table, []string{
			grouped(t.Impressions, 0), grouped(t.Clicks, 0), grouped(t.Cost, 2), optional(t.AverageCPC, 2),
			optional(t.AllConversions, 2), t.Term, where,
		})
	}
	printTable(cmd.OutOrStdout(), []column{
		{"IMPRESSIONS", true}, {"CLICKS", true}, {inCurrency("COST", currency), true}, {"CPC", true},
		{"ALL CONVERSIONS", true}, {"SEARCH TERM", false}, {"CAMPAIGN", false},
	}, table)
}
