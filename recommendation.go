package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/solcreek/terraform-provider-googleads/googleads"
	"github.com/spf13/cobra"
)

// recommendation keeps the details as Google sends them: every type has its own.
type recommendation struct {
	ResourceName string         `json:"resourceName"`
	Type         string         `json:"type"`
	CampaignID   *string        `json:"campaignId"`
	CampaignName *string        `json:"campaignName"`
	Dismissed    bool           `json:"dismissed"`
	Impact       *impact        `json:"impact"`
	Details      map[string]any `json:"details"`
}

// impact is Google's estimate per week, without and with the recommendation.
type impact struct {
	Base      weekly `json:"base"`
	Potential weekly `json:"potential"`
}

type weekly struct {
	Impressions *float64 `json:"impressions"`
	Clicks      *float64 `json:"clicks"`
	Cost        *float64 `json:"cost"`
	Conversions *float64 `json:"conversions"`
}

var typePattern = regexp.MustCompile(`^[A-Z_]+(,[A-Z_]+)*$`)

// recommendationDetails are the types whose details a query can select.
var recommendationDetails = strings.Fields(`
	call_asset callout_asset campaign_budget campaign_specific_app_goal custom_audience_opt_in display_expansion_opt_in
	dynamic_image_extension_opt_in enhanced_cpc_opt_in forecasting_campaign_budget forecasting_set_target_cpa
	forecasting_set_target_roas improve_demand_gen_ad_strength improve_google_tag_coverage improve_performance_max_ad_strength
	keyword keyword_match_type lead_form_asset lower_target_roas lower_target_roas_performance_bid_too_low
	marginal_roi_campaign_budget maximize_clicks_opt_in maximize_conversion_value_opt_in maximize_conversions_opt_in
	migrate_dynamic_search_ads_campaign_to_performance_max move_unused_budget optimize_ad_rotation optimize_for_new_customers
	performance_max_final_url_opt_in performance_max_opt_in raise_budget_performance_too_low raise_target_cpa
	raise_target_cpa_bid_too_low raise_target_cpa_performance_bid_too_low refresh_customer_match_list responsive_search_ad
	responsive_search_ad_asset responsive_search_ad_improve_ad_strength search_partners_opt_in set_target_cpa set_target_roas
	shopping_add_age_group shopping_add_color shopping_add_gender shopping_add_gtin shopping_add_more_identifiers
	shopping_add_products_to_campaign shopping_add_size shopping_fix_disapproved_products
	shopping_fix_merchant_center_account_suspension_warning shopping_fix_suspended_merchant_center_account
	shopping_migrate_regular_shopping_campaign_offers_to_performance_max shopping_target_all_offers sitelink_asset
	target_cpa_opt_in target_roas_opt_in text_ad upgrade_local_campaign_to_performance_max
	upgrade_smart_shopping_campaign_to_performance_max use_broad_match_keyword`)

const scoreQuery = "SELECT customer.currency_code, customer.optimization_score FROM customer"

func recommendationQuery(types string, dismissed bool) string {
	var conditions []string
	if types != "" {
		conditions = append(conditions, "recommendation.type IN ('"+strings.ReplaceAll(types, ",", "', '")+"')")
	}
	if !dismissed {
		conditions = append(conditions, "recommendation.dismissed = FALSE")
	}
	query := "SELECT recommendation.resource_name, recommendation.type, recommendation.dismissed, recommendation.campaign, " +
		"campaign.name, recommendation.impact, recommendation." +
		strings.Join(recommendationDetails, "_recommendation, recommendation.") + "_recommendation FROM recommendation"
	if len(conditions) > 0 {
		query += " WHERE " + strings.Join(conditions, " AND ")
	}
	return query
}

func newRecommendation() *cobra.Command {
	group := &cobra.Command{
		Use:     "recommendation",
		Short:   "Read what Google recommends for the account",
		Example: "  " + name + " recommendation list",
		Args:    usageArgs(cobra.NoArgs),
		RunE:    func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	list := &cobra.Command{
		Use:   "list",
		Short: "List Google's recommendations and what Google expects of them",
		Long: "List Google's recommendations and what Google expects of them, per week.\n" +
			"They are Google's estimates and often mean spending more: compare them with your\n" +
			"own results. Google may have none, and no score, for an account with only Smart\n" +
			"campaigns.",
		Example: "  " + name + " recommendation list\n  " + name + " recommendation list --type KEYWORD,CAMPAIGN_BUDGET --json",
		Args:    usageArgs(cobra.NoArgs),
	}
	types := list.Flags().String("type", "", "only these `TYPES`, as Google names them, such as KEYWORD")
	dismissed := list.Flags().Bool("dismissed", false, "also those that somebody dismissed")
	limit, acct := limitFlag(list), accountFlags(list)
	list.RunE = func(cmd *cobra.Command, _ []string) error {
		only := strings.ToUpper(*types)
		if cmd.Flags().Changed("type") && !typePattern.MatchString(only) {
			return usageError{fmt.Errorf("--type takes names such as KEYWORD,CAMPAIGN_BUDGET, got %q", *types)}
		}
		return acct.with(func(s session) error {
			queries := []string{recommendationQuery(only, *dismissed), scoreQuery}
			results, errs := make([][]googleads.Row, len(queries)), make([]error, len(queries))
			var wg sync.WaitGroup
			for i, q := range queries {
				wg.Go(func() { results[i], errs[i] = s.search(q) })
			}
			wg.Wait()
			for _, err := range errs {
				if err != nil {
					return err
				}
			}
			var currency *string
			var score *float64
			for _, r := range results[1] {
				currency, score = text(r, "customer.currency_code"), number(r, "customer.optimization_score")
			}
			all := make([]recommendation, 0, len(results[0]))
			for _, r := range results[0] {
				all = append(all, readRecommendation(r))
			}
			slices.SortStableFunc(all, func(a, b recommendation) int { return strings.Compare(a.Type, b.Type) })
			shown := capped(all, limit.n)
			if asJSON {
				return printJSON(struct {
					CustomerID        string   `json:"customerId"`
					Currency          *string  `json:"currency"`
					OptimizationScore *float64 `json:"optimizationScore"`
					Queries           []string `json:"queries"`
					page[recommendation]
				}{s.customer, currency, score, queries, shown})
			}
			table := make([][]string, 0, shown.Shown)
			for _, r := range shown.Items {
				table = append(table, append([]string{r.Type}, append(r.Impact.changes(), dash(r.CampaignName))...))
			}
			printTable(cmd.OutOrStdout(), []column{
				{"TYPE", false}, {"CLICKS / WEEK", true}, {inCurrency("COST", currency) + " / WEEK", true},
				{"CONVERSIONS / WEEK", true}, {"CAMPAIGN", false},
			}, table)
			return nil
		})
	}
	group.AddCommand(list)
	return group
}

func readRecommendation(r googleads.Row) recommendation {
	out := recommendation{
		ResourceName: r.Text("recommendation.resource_name"), Type: r.Text("recommendation.type"),
		CampaignName: text(r, "campaign.name"),
	}
	out.Dismissed, _ = r.Value("recommendation.dismissed").(bool)
	if _, _, id, err := googleads.SplitName(r.Text("recommendation.campaign")); err == nil {
		out.CampaignID = &id
	}
	if r.Value("recommendation.impact") != nil {
		out.Impact = &impact{readWeekly(r, "base_metrics"), readWeekly(r, "potential_metrics")}
	}
	out.Details, _ = r.Value("recommendation." + strings.ToLower(out.Type) + "_recommendation").(map[string]any)
	return out
}

func readWeekly(r googleads.Row, which string) weekly {
	path := "recommendation.impact." + which
	return weekly{
		Impressions: number(r, path+".impressions"), Clicks: number(r, path+".clicks"),
		Cost: money(number(r, path+".cost_micros")), Conversions: number(r, path+".conversions"),
	}
}

// changes are the differences in clicks, cost and conversions. Google leaves out
// a number that it does not estimate.
func (i *impact) changes() []string {
	if i == nil {
		return []string{"-", "-", "-"}
	}
	change := func(from, to *float64, decimals int) string {
		if from == nil || to == nil {
			return "-"
		}
		sign := ""
		if *to > *from {
			sign = "+"
		}
		return sign + grouped(*to-*from, decimals)
	}
	return []string{
		change(i.Base.Clicks, i.Potential.Clicks, 0), change(i.Base.Cost, i.Potential.Cost, 2),
		change(i.Base.Conversions, i.Potential.Conversions, 1),
	}
}
