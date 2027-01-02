package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/solcreek/terraform-provider-googleads/googleads"
	"github.com/spf13/cobra"
)

// keyword is one that Google suggests or was asked about. Google's keyword
// planner writes Chinese, Japanese and Thai with spaces between the words.
type keyword struct {
	Keyword            string   `json:"keyword"`
	MatchType          *string  `json:"matchType"`
	AvgMonthlySearches *float64 `json:"avgMonthlySearches"`
	Competition        *string  `json:"competition"`
	LowTopOfPageBid    *float64 `json:"lowTopOfPageBid"`
	HighTopOfPageBid   *float64 `json:"highTopOfPageBid"`
	CloseVariants      []string `json:"closeVariants"`
}

var (
	countryPattern  = regexp.MustCompile(`^[A-Z]{2}$`)
	languagePattern = regexp.MustCompile(`^[a-z]{2,3}(_[A-Z]{2})?$`)
)

// market is where and in which language people search.
type market struct{ country, language string }

func marketFlags(cmd *cobra.Command) *market {
	m := &market{}
	cmd.Flags().StringVar(&m.country, "country", "", "two-letter `CODE` of the country to count searches in, such as US;\nwithout it: everywhere")
	cmd.Flags().StringVar(&m.language, "language", "", "`CODE` of the language of the searches, as Google writes it, such as en\nor zh_TW; without it: every language")
	return m
}

func (m *market) check() error {
	if m.country != "" && !countryPattern.MatchString(m.country) {
		return fmt.Errorf("--country takes a code such as US, got %q", m.country)
	}
	if m.language != "" && !languagePattern.MatchString(m.language) {
		return fmt.Errorf("--language takes a code such as en or zh_TW, got %q", m.language)
	}
	return nil
}

func countryQuery(code string) string {
	return "SELECT geo_target_constant.resource_name FROM geo_target_constant WHERE geo_target_constant.country_code = '" + code +
		"' AND geo_target_constant.parent_geo_target IS NULL AND geo_target_constant.status = 'ENABLED'"
}

// country is the resource name of the country with a code, or "" when Google
// knows none.
func (s session) country(code string) (string, error) {
	rows, err := s.search(countryQuery(code))
	if err != nil || len(rows) == 0 {
		return "", err
	}
	return rows[0].Text("geo_target_constant.resource_name"), nil
}

func languageQuery(code string) string {
	return "SELECT language_constant.resource_name FROM language_constant WHERE language_constant.code = '" + code +
		"' AND language_constant.targetable = TRUE"
}

// request is the part of a planner's request that every one shares, and the
// account's currency, in which Google answers.
func (m *market) request(s session) (googleads.Object, *string, error) {
	in := googleads.Object{"keywordPlanNetwork": "GOOGLE_SEARCH"}
	if m.country != "" {
		country, err := s.country(m.country)
		if err != nil {
			return nil, nil, err
		}
		if country == "" {
			return nil, nil, usageError{fmt.Errorf("no country has the code %s", m.country)}
		}
		in["geoTargetConstants"] = []string{country}
	}
	if m.language != "" {
		rows, err := s.search(languageQuery(m.language))
		if err != nil {
			return nil, nil, err
		}
		if len(rows) == 0 {
			return nil, nil, usageError{fmt.Errorf("no language has the code %s", m.language)}
		}
		in["language"] = rows[0].Text("language_constant.resource_name")
	}
	rows, err := s.search(currencyQuery)
	if err != nil || len(rows) == 0 {
		return in, nil, err
	}
	return in, text(rows[0], "customer.currency_code"), nil
}

const currencyQuery = "SELECT customer.currency_code FROM customer"

func newKeywordIdeas() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "keyword-ideas",
		Short: "Ask Google for keywords for a Search campaign that need not exist yet",
		Long: "Ask Google for keywords for a Search campaign that need not exist yet: from a page,\n" +
			"from words, or from both. Nothing is created, and some ideas will not fit: compare\n" +
			"them with search-terms before using one.\n\n" +
			"The ideas come from Google's keyword planner, with search volumes. That takes Basic\n" +
			"access; with Explorer access they come from its recommendations, without volumes.",
		Example: "  " + name + " keyword-ideas --url https://example.com --country US --language en\n" +
			"  " + name + " keyword-ideas --keyword \"running shoes\" --keyword sneakers --json",
		Args: usageArgs(cobra.NoArgs),
	}
	site := cmd.Flags().String("url", "", "`URL` of a page that the ads would lead to")
	words := cmd.Flags().StringArray("keyword", nil, "`WORDS` to start from; repeat the flag for more")
	where, limit, acct := marketFlags(cmd), limitFlag(cmd), accountFlags(cmd)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if *site == "" && len(*words) == 0 {
			return usageError{errors.New("nothing to start from: pass --url, --keyword, or both")}
		}
		if err := errors.Join(checkSite(*site), checkWords(*words), where.check()); err != nil {
			return usageError{err}
		}
		return acct.with(func(s session) error {
			request, currency, err := where.request(s)
			if err != nil {
				return err
			}
			switch {
			case len(*words) == 0:
				request["urlSeed"] = googleads.Object{"url": *site}
			case *site == "":
				request["keywordSeed"] = googleads.Object{"keywords": *words}
			default:
				request["keywordAndUrlSeed"] = googleads.Object{"url": *site, "keywords": *words}
			}
			rows, err := s.client.GenerateKeywordIdeas(s.ctx, s.customer, request)
			if refusedWith(err, explorerAccessOnly) {
				fmt.Fprintln(os.Stderr, name+": no search volumes: they take Basic access, and the Google Cloud project has Explorer access")
				return recommendedKeywords(cmd, s, where, *site, *words, limit.n)
			}
			if err != nil {
				return s.cause(err)
			}
			return printKeywords(cmd, s, "KEYWORD_PLANNER", currency, request, planned(rows, "keyword_idea_metrics"), limit.n)
		})
	}
	return cmd
}

// recommendedKeywords asks for the ideas that Explorer access covers.
func recommendedKeywords(cmd *cobra.Command, s session, where *market, site string, words []string, limit int) error {
	seed := googleads.Object{}
	if site != "" {
		seed["urlSeed"] = site
	}
	if len(words) > 0 {
		seed["keywordSeeds"] = words
	}
	request := googleads.Object{"advertisingChannelType": "SEARCH", "recommendationTypes": []string{"KEYWORD"}, "seedInfo": seed}
	if where.country != "" {
		request["countryCodes"] = []string{where.country}
	}
	if where.language != "" {
		request["languageCodes"] = []string{where.language}
	}
	rows, err := s.client.GenerateRecommendations(s.ctx, s.customer, request)
	if err != nil {
		return s.cause(err)
	}
	all := make([]keyword, 0, len(rows))
	for _, r := range rows {
		all = append(all, keyword{Keyword: r.Text("keyword_recommendation.keyword.text"),
			MatchType: text(r, "keyword_recommendation.keyword.match_type"), CloseVariants: []string{}})
	}
	return printKeywords(cmd, s, "RECOMMENDATIONS", nil, request, all, limit)
}

func newKeywordVolumes() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "keyword-volumes",
		Short: "Read how often people search for given keywords, and what the ads cost",
		Long: "Read how often people search for given keywords, and what the ads cost: the average\n" +
			"of the last 12 months, and the range of bids that reach the top of the page. Google\n" +
			"rounds the numbers, and merges keywords that it takes for the same. It takes Basic\n" +
			"access.",
		Example: "  " + name + " keyword-volumes --keyword \"running shoes\" --keyword sneakers --country US\n" +
			"  " + name + " keyword-volumes --keyword 跑鞋 --country TW --language zh_TW --json",
		Args: usageArgs(cobra.NoArgs),
	}
	words := cmd.Flags().StringArray("keyword", nil, "`WORDS` to look up; repeat the flag for more")
	where, limit, acct := marketFlags(cmd), limitFlag(cmd), accountFlags(cmd)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if len(*words) == 0 {
			return usageError{errors.New("nothing to look up: pass --keyword")}
		}
		if err := errors.Join(checkWords(*words), where.check()); err != nil {
			return usageError{err}
		}
		return acct.with(func(s session) error {
			request, currency, err := where.request(s)
			if err != nil {
				return err
			}
			request["keywords"] = *words
			rows, err := s.client.GenerateKeywordHistoricalMetrics(s.ctx, s.customer, request)
			if err != nil {
				return s.cause(err)
			}
			return printKeywords(cmd, s, "KEYWORD_PLANNER", currency, request, planned(rows, "keyword_metrics"), limit.n)
		})
	}
	return cmd
}

// planned reads an answer of the keyword planner, the most searched first.
func planned(rows []googleads.Row, metrics string) []keyword {
	all := make([]keyword, 0, len(rows))
	for _, r := range rows {
		k := keyword{
			Keyword:            r.Text("text"),
			AvgMonthlySearches: number(r, metrics+".avg_monthly_searches"),
			Competition:        text(r, metrics+".competition"),
			LowTopOfPageBid:    money(number(r, metrics+".low_top_of_page_bid_micros")),
			HighTopOfPageBid:   money(number(r, metrics+".high_top_of_page_bid_micros")),
			CloseVariants:      []string{},
		}
		variants, _ := r.Value("close_variants").([]any)
		for _, v := range variants {
			k.CloseVariants = append(k.CloseVariants, fmt.Sprint(v))
		}
		all = append(all, k)
	}
	searches := func(k keyword) float64 {
		if k.AvgMonthlySearches == nil {
			return -1
		}
		return *k.AvgMonthlySearches
	}
	slices.SortStableFunc(all, func(a, b keyword) int { return int(searches(b) - searches(a)) })
	return all
}

func printKeywords(cmd *cobra.Command, s session, source string, currency *string, request googleads.Object, all []keyword, limit int) error {
	shown := capped(all, limit)
	if asJSON {
		return printJSON(struct {
			CustomerID string           `json:"customerId"`
			Source     string           `json:"source"`
			Currency   *string          `json:"currency"`
			Request    googleads.Object `json:"request"`
			page[keyword]
		}{s.customer, source, currency, request, shown})
	}
	table := make([][]string, 0, shown.Shown)
	columns := []column{{"MATCH TYPE", false}, {"KEYWORD", false}}
	if source == "KEYWORD_PLANNER" {
		columns = []column{{"SEARCHES A MONTH", true}, {"COMPETITION", false}, {inCurrency("LOW BID", currency), true}, {inCurrency("HIGH BID", currency), true}, {"KEYWORD", false}}
	}
	for _, k := range shown.Items {
		if source == "KEYWORD_PLANNER" {
			table = append(table, []string{optional(k.AvgMonthlySearches, 0), dash(k.Competition), optional(k.LowTopOfPageBid, 2), optional(k.HighTopOfPageBid, 2), k.Keyword})
		} else {
			table = append(table, []string{dash(k.MatchType), k.Keyword})
		}
	}
	printTable(cmd.OutOrStdout(), columns, table)
	return nil
}

func checkSite(site string) error {
	if site == "" {
		return nil
	}
	u, err := url.Parse(site)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
		return fmt.Errorf("--url takes an address such as https://example.com, got %q", site)
	}
	return nil
}

func checkWords(words []string) error {
	for _, w := range words {
		if strings.TrimSpace(w) == "" || strings.ContainsFunc(w, unicode.IsControl) {
			return fmt.Errorf("--keyword takes words, got %q", w)
		}
	}
	return nil
}
