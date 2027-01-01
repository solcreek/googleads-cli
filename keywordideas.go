package main

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode"

	"github.com/solcreek/terraform-provider-googleads/googleads"
	"github.com/spf13/cobra"
)

type keywordIdea struct {
	Keyword   string `json:"keyword"`
	MatchType string `json:"matchType"`
}

func newKeywordIdeas() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "keyword-ideas",
		Short: "Ask Google for keywords for a Search campaign that need not exist yet",
		Long: "Ask Google for keywords for a Search campaign that need not exist yet: from a page,\n" +
			"from words, or from both. Nothing is created. The ideas come without search volumes,\n" +
			"and some will not fit: compare them with search-terms before using one.",
		Example: "  " + name + " keyword-ideas --url https://example.com\n" +
			"  " + name + " keyword-ideas --keyword \"running shoes\" --keyword sneakers --json",
		Args: usageArgs(cobra.NoArgs),
	}
	site := cmd.Flags().String("url", "", "`URL` of a page that the ads would lead to")
	words := cmd.Flags().StringArray("keyword", nil, "`WORDS` to start from; repeat the flag for more")
	limit, acct := limitFlag(cmd), accountFlags(cmd)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		seed, err := keywordSeed(*site, *words)
		if err != nil {
			return usageError{err}
		}
		request := googleads.Object{"advertisingChannelType": "SEARCH", "recommendationTypes": []string{"KEYWORD"}, "seedInfo": seed}
		return acct.with(func(s session) error {
			rows, err := s.client.GenerateRecommendations(s.ctx, s.customer, request)
			if err != nil {
				return s.cause(err)
			}
			all := make([]keywordIdea, 0, len(rows))
			for _, r := range rows {
				all = append(all, keywordIdea{r.Text("keyword_recommendation.keyword.text"), r.Text("keyword_recommendation.keyword.match_type")})
			}
			shown := capped(all, limit.n)
			if asJSON {
				return printJSON(struct {
					CustomerID string           `json:"customerId"`
					Request    googleads.Object `json:"request"`
					page[keywordIdea]
				}{s.customer, request, shown})
			}
			table := make([][]string, 0, shown.Shown)
			for _, k := range shown.Items {
				table = append(table, []string{k.MatchType, k.Keyword})
			}
			printTable(cmd.OutOrStdout(), []column{{"MATCH TYPE", false}, {"KEYWORD", false}}, table)
			return nil
		})
	}
	return cmd
}

// keywordSeed refuses what Google would answer with no ideas instead of an error.
func keywordSeed(site string, words []string) (googleads.Object, error) {
	seed := googleads.Object{}
	if site != "" {
		u, err := url.Parse(site)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
			return nil, fmt.Errorf("--url takes an address such as https://example.com, got %q", site)
		}
		seed["urlSeed"] = site
	}
	for _, w := range words {
		if strings.TrimSpace(w) == "" || strings.ContainsFunc(w, unicode.IsControl) {
			return nil, fmt.Errorf("--keyword takes words, got %q", w)
		}
	}
	if len(words) > 0 {
		seed["keywordSeeds"] = words
	}
	if len(seed) == 0 {
		return nil, errors.New("nothing to start from: pass --url, --keyword, or both")
	}
	return seed, nil
}
