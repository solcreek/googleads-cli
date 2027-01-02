package main

import (
	"strings"

	"github.com/solcreek/terraform-provider-googleads/googleads"
	"github.com/spf13/cobra"
)

type campaign struct {
	ID                     string   `json:"id"`
	Name                   string   `json:"name"`
	Status                 string   `json:"status"`
	PrimaryStatus          *string  `json:"primaryStatus"`
	AdvertisingChannelType *string  `json:"advertisingChannelType"`
	BiddingStrategyType    *string  `json:"biddingStrategyType"`
	DailyBudget            *float64 `json:"dailyBudget"`
	TotalBudget            *float64 `json:"totalBudget"`
	BudgetShared           bool     `json:"budgetShared"`
	StartDateTime          *string  `json:"startDateTime"`
	EndDateTime            *string  `json:"endDateTime"`
}

func campaignQuery(statuses []string) string {
	return "SELECT customer.currency_code, campaign.id, campaign.name, campaign.status, campaign.primary_status, " +
		"campaign.advertising_channel_type, campaign.bidding_strategy_type, campaign_budget.amount_micros, " +
		"campaign_budget.total_amount_micros, campaign_budget.explicitly_shared, campaign.start_date_time, campaign.end_date_time " +
		"FROM campaign WHERE campaign.status IN ('" + strings.ToUpper(strings.Join(statuses, "', '")) + "') " +
		"ORDER BY campaign.name, campaign.id"
}

func newCampaign() *cobra.Command {
	group := &cobra.Command{
		Use:     "campaign",
		Short:   "Read and create campaigns",
		Example: "  " + name + " campaign list",
		Args:    usageArgs(cobra.NoArgs),
		RunE:    func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	list := &cobra.Command{
		Use:     "list",
		Short:   "List campaigns with their status, type and budget",
		Long:    "List campaigns with their status, type and budget, by name.\nRemoved campaigns are left out unless --status names them.",
		Example: "  " + name + " campaign list\n  " + name + " campaign list --status enabled --json",
		Args:    usageArgs(cobra.NoArgs),
	}
	status := &choices{allowed: []string{"enabled", "paused", "removed"}, values: []string{"enabled", "paused"}}
	list.Flags().Var(status, "status", "only these `STATUSES`: enabled, paused, removed\n")
	limit, acct := limitFlag(list), accountFlags(list)
	list.RunE = func(cmd *cobra.Command, _ []string) error {
		return acct.with(func(s session) error {
			query := campaignQuery(status.values)
			rows, err := s.search(query)
			if err != nil {
				return err
			}
			var currency *string
			all := make([]campaign, 0, len(rows))
			for _, r := range rows {
				currency = text(r, "customer.currency_code")
				all = append(all, readCampaign(r))
			}
			shown := capped(all, limit.n)
			if asJSON {
				return printJSON(struct {
					CustomerID string   `json:"customerId"`
					Currency   *string  `json:"currency"`
					Queries    []string `json:"queries"`
					page[campaign]
				}{s.customer, currency, []string{query}, shown})
			}
			table := make([][]string, 0, shown.Shown)
			for _, c := range shown.Items {
				table = append(table, []string{
					c.ID, c.Status, dash(c.PrimaryStatus), dash(c.AdvertisingChannelType), dash(c.BiddingStrategyType),
					optional(c.DailyBudget, 2), optional(c.TotalBudget, 2), c.Name,
				})
			}
			printTable(cmd.OutOrStdout(), []column{
				{"ID", false}, {"STATUS", false}, {"PRIMARY STATUS", false}, {"TYPE", false}, {"BIDDING", false},
				{inCurrency("DAILY BUDGET", currency), true}, {inCurrency("TOTAL BUDGET", currency), true}, {"NAME", false},
			}, table)
			return nil
		})
	}
	group.AddCommand(list, newCampaignCreate())
	return group
}

func readCampaign(r googleads.Row) campaign {
	shared, _ := r.Value("campaign_budget.explicitly_shared").(bool)
	return campaign{
		ID: r.Text("campaign.id"), Name: r.Text("campaign.name"), Status: r.Text("campaign.status"),
		PrimaryStatus:          text(r, "campaign.primary_status"),
		AdvertisingChannelType: text(r, "campaign.advertising_channel_type"),
		BiddingStrategyType:    text(r, "campaign.bidding_strategy_type"),
		DailyBudget:            money(number(r, "campaign_budget.amount_micros")),
		TotalBudget:            money(number(r, "campaign_budget.total_amount_micros")),
		BudgetShared:           shared,
		StartDateTime:          text(r, "campaign.start_date_time"),
		EndDateTime:            text(r, "campaign.end_date_time"),
	}
}

func dash(s *string) string {
	if s == nil {
		return "-"
	}
	return *s
}
