package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"strings"
	"unicode"

	"github.com/solcreek/terraform-provider-googleads/googleads"
	"github.com/spf13/cobra"
)

// plan is the file that campaign create reads.
type plan struct {
	Name                           string      `json:"name"`
	DailyBudget                    float64     `json:"dailyBudget"`
	Bidding                        bidding     `json:"bidding"`
	Countries                      []string    `json:"countries"`
	ContainsEuPoliticalAdvertising *bool       `json:"containsEuPoliticalAdvertising"`
	SearchPartners                 bool        `json:"searchPartners,omitempty"`
	FinalURLSuffix                 string      `json:"finalUrlSuffix,omitempty"`
	NegativeKeywords               *keywords   `json:"negativeKeywords,omitempty"`
	Sitelinks                      []sitelink  `json:"sitelinks,omitempty"`
	AdGroups                       []planGroup `json:"adGroups"`
}

type bidding struct {
	Strategy  string   `json:"strategy"`
	MaxCpc    *float64 `json:"maxCpc,omitempty"`
	TargetCpa *float64 `json:"targetCpa,omitempty"`
}

type keywords struct {
	Exact  []string `json:"exact,omitempty"`
	Phrase []string `json:"phrase,omitempty"`
	Broad  []string `json:"broad,omitempty"`
}

type sitelink struct {
	Text         string `json:"text"`
	URL          string `json:"url"`
	Description1 string `json:"description1,omitempty"`
	Description2 string `json:"description2,omitempty"`
}

type planGroup struct {
	Name             string    `json:"name"`
	Keywords         keywords  `json:"keywords"`
	NegativeKeywords *keywords `json:"negativeKeywords,omitempty"`
	Ads              []planAd  `json:"ads"`
}

type planAd struct {
	FinalURL     string   `json:"finalUrl"`
	Path1        string   `json:"path1,omitempty"`
	Path2        string   `json:"path2,omitempty"`
	Headlines    []string `json:"headlines"`
	Descriptions []string `json:"descriptions"`
}

const planExample = `{
  "name": "US | Search | Running shoes",
  "dailyBudget": 20,
  "bidding": {"strategy": "MAXIMIZE_CLICKS", "maxCpc": 1.5},
  "countries": ["US"],
  "containsEuPoliticalAdvertising": false,
  "finalUrlSuffix": "utm_source=google&utm_medium=cpc",
  "negativeKeywords": {"phrase": ["free"]},
  "sitelinks": [{"text": "Size guide", "url": "https://example.com/sizes"}],
  "adGroups": [{
    "name": "Running shoes",
    "keywords": {"phrase": ["running shoes"], "exact": ["buy running shoes"]},
    "ads": [{
      "finalUrl": "https://example.com/running",
      "path1": "running",
      "headlines": ["Running Shoes", "Free Returns", "Shop the New Season"],
      "descriptions": ["Light shoes for long runs.", "Order today, run tomorrow."]
    }]
  }]
}`

// planError is a file that describes no campaign.
type planError struct{ error }

func newCampaignCreate() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "create FILE",
		Short: "Create a paused Search campaign from a JSON file",
		Long: "Create a Search campaign from a JSON file, with its budget, ad groups, keywords and\n" +
			"ads. Google makes all of it or nothing. The campaign is always created paused, so it\n" +
			"spends nothing until somebody enables it. FILE - reads standard input.\n\n" +
			"With --dry-run, Google checks the whole campaign, its policies included, and creates\n" +
			"nothing. A campaign of the same name is left as it is.\n\n" +
			planExample + "\n\n" +
			"Money is in units of the account's currency. bidding.strategy is MAXIMIZE_CLICKS, with\n" +
			"an optional maxCpc, or MAXIMIZE_CONVERSIONS, with an optional targetCpa. Ads show on\n" +
			"Google Search to people who are in the countries; \"searchPartners\": true adds Google's\n" +
			"search partners. Keywords are exact, phrase or broad, and an ad group can have\n" +
			"negativeKeywords too.",
		Example: "  " + name + " campaign create shoes.json --dry-run\n  " + name + " campaign create shoes.json --yes --json",
		Args:    usageArgs(cobra.ExactArgs(1)),
	}
	mutating(cmd)
	acct := accountFlags(cmd)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		dryRun, err := change(cmd)
		if err != nil {
			return err
		}
		p, err := readPlan(args[0])
		if err != nil {
			return err
		}
		acct.write = !dryRun
		return acct.with(func(s session) error {
			made, err := s.create(p, dryRun)
			if err != nil {
				return err
			}
			if !made.Changed {
				fmt.Fprintln(os.Stderr, "a campaign of this name exists; it was not compared with the file, and nothing was created")
			}
			if asJSON {
				return printJSON(made)
			}
			printCreated(cmd.OutOrStdout(), made)
			return nil
		})
	}
	return cmd
}

func readPlan(path string) (*plan, error) {
	if path == "" {
		return nil, usageError{errors.New("FILE is empty")}
	}
	var b []byte
	var err error
	if path == "-" {
		if isTerminal(os.Stdin) {
			return nil, usageError{errors.New("FILE - reads a campaign from standard input, which is a terminal")}
		}
		b, err = io.ReadAll(os.Stdin)
	} else {
		b, err = os.ReadFile(path)
	}
	var failed *fs.PathError
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, fmt.Errorf("no such file: %s", path)
	case errors.As(err, &failed):
		return nil, fmt.Errorf("cannot read %s: %w", path, failed.Err)
	case err != nil:
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	p := &plan{}
	if err := dec.Decode(p); err != nil {
		return nil, planError{fmt.Errorf("%s: %s", path, strings.TrimPrefix(err.Error(), "json: "))}
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, planError{fmt.Errorf("%s: more than one JSON document", path)}
	}
	if err := p.check(); err != nil {
		return nil, planError{fmt.Errorf("%s:\n%w", path, err)}
	}
	return p, nil
}

// check finds what Google would accept in silence, and what it needs to be asked
// at all. Google checks the rest.
func (p *plan) check() error {
	var errs []error
	wrong := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if strings.TrimSpace(p.Name) == "" || strings.ContainsFunc(p.Name, unicode.IsControl) {
		wrong("name: a campaign needs one, without control characters")
	}
	if p.DailyBudget <= 0 {
		wrong("dailyBudget: takes an amount above 0")
	}
	switch b := p.Bidding; {
	case b.Strategy != "MAXIMIZE_CLICKS" && b.Strategy != "MAXIMIZE_CONVERSIONS":
		wrong("bidding.strategy: takes MAXIMIZE_CLICKS or MAXIMIZE_CONVERSIONS, got %q", b.Strategy)
	case b.Strategy == "MAXIMIZE_CLICKS" && b.TargetCpa != nil:
		wrong("bidding.targetCpa: goes with MAXIMIZE_CONVERSIONS")
	case b.Strategy == "MAXIMIZE_CONVERSIONS" && b.MaxCpc != nil:
		wrong("bidding.maxCpc: goes with MAXIMIZE_CLICKS")
	case b.MaxCpc != nil && *b.MaxCpc <= 0, b.TargetCpa != nil && *b.TargetCpa <= 0:
		wrong("bidding: takes an amount above 0, or none")
	}
	if len(p.Countries) == 0 {
		wrong("countries: without any, the ads would show in the whole world")
	}
	for i, code := range p.Countries {
		if !countryPattern.MatchString(code) {
			wrong("countries[%d]: takes a code such as US, got %q", i, code)
		}
	}
	if p.ContainsEuPoliticalAdvertising == nil {
		wrong("containsEuPoliticalAdvertising: Google asks every advertiser to declare true or false")
	}
	if len(p.AdGroups) == 0 {
		wrong("adGroups: a campaign without any shows nothing")
	}
	for i, g := range p.AdGroups {
		if len(g.Keywords.all()) == 0 {
			wrong("adGroups[%d].keywords: an ad group without any shows nothing", i)
		}
		if len(g.Ads) == 0 {
			wrong("adGroups[%d].ads: an ad group without any shows nothing", i)
		}
	}
	return errors.Join(errs...)
}

// part is one object to create, and where the file describes it.
type part struct {
	from      string
	operation googleads.Object
}

type term struct{ match, text, from string }

func (k *keywords) all() []term {
	if k == nil {
		return nil
	}
	var all []term
	for _, kind := range []struct {
		match string
		texts []string
	}{{"exact", k.Exact}, {"phrase", k.Phrase}, {"broad", k.Broad}} {
		for i, text := range kind.texts {
			all = append(all, term{strings.ToUpper(kind.match), text, fmt.Sprintf("%s[%d]", kind.match, i)})
		}
	}
	return all
}

func (t term) keyword() googleads.Object {
	return googleads.Object{"text": t.text, "matchType": t.match}
}

// parts is the campaign as Google takes it. Objects of one request refer to each
// other by negative IDs.
func (p *plan) parts(customer string, countries []string) []part {
	id := 0
	temporary := func(collection string) string {
		id--
		return fmt.Sprintf("customers/%s/%s/%d", customer, collection, id)
	}
	var all []part
	add := func(from, kind string, object googleads.Object) {
		all = append(all, part{from, googleads.Object{kind + "Operation": googleads.Object{"create": object}}})
	}

	budget, campaign := temporary("campaignBudgets"), temporary("campaigns")
	add("dailyBudget", "campaignBudget", googleads.Object{
		"resourceName": budget, "amountMicros": micros(p.DailyBudget), "deliveryMethod": "STANDARD", "explicitlyShared": false,
	})
	political := "DOES_NOT_CONTAIN_EU_POLITICAL_ADVERTISING"
	if *p.ContainsEuPoliticalAdvertising {
		political = "CONTAINS_EU_POLITICAL_ADVERTISING"
	}
	object := googleads.Object{
		"resourceName": campaign, "name": p.Name, "status": "PAUSED", "advertisingChannelType": "SEARCH", "campaignBudget": budget,
		"networkSettings": googleads.Object{
			"targetGoogleSearch": true, "targetSearchNetwork": p.SearchPartners, "targetContentNetwork": false,
		},
		"geoTargetTypeSetting":           googleads.Object{"positiveGeoTargetType": "PRESENCE"},
		"containsEuPoliticalAdvertising": political,
	}
	if p.FinalURLSuffix != "" {
		object["finalUrlSuffix"] = p.FinalURLSuffix
	}
	strategy, limit, amount := "targetSpend", "cpcBidCeilingMicros", p.Bidding.MaxCpc
	if p.Bidding.Strategy == "MAXIMIZE_CONVERSIONS" {
		strategy, limit, amount = "maximizeConversions", "targetCpaMicros", p.Bidding.TargetCpa
	}
	bids := googleads.Object{}
	if amount != nil {
		bids[limit] = micros(*amount)
	}
	object[strategy] = bids
	add("campaign", "campaign", object)

	for i, country := range countries {
		add(fmt.Sprintf("countries[%d]", i), "campaignCriterion", googleads.Object{
			"campaign": campaign, "location": googleads.Object{"geoTargetConstant": country},
		})
	}
	for _, t := range p.NegativeKeywords.all() {
		add("negativeKeywords."+t.from, "campaignCriterion", googleads.Object{
			"campaign": campaign, "negative": true, "keyword": t.keyword(),
		})
	}
	for i, l := range p.Sitelinks {
		from, asset := fmt.Sprintf("sitelinks[%d]", i), temporary("assets")
		link := googleads.Object{"linkText": l.Text}
		if l.Description1 != "" || l.Description2 != "" {
			link["description1"], link["description2"] = l.Description1, l.Description2
		}
		add(from, "asset", googleads.Object{"resourceName": asset, "finalUrls": []string{l.URL}, "sitelinkAsset": link})
		add(from, "campaignAsset", googleads.Object{"campaign": campaign, "asset": asset, "fieldType": "SITELINK"})
	}
	for i, g := range p.AdGroups {
		from, group := fmt.Sprintf("adGroups[%d]", i), temporary("adGroups")
		add(from, "adGroup", googleads.Object{
			"resourceName": group, "campaign": campaign, "name": g.Name, "status": "ENABLED", "type": "SEARCH_STANDARD",
		})
		for _, t := range g.Keywords.all() {
			add(from+".keywords."+t.from, "adGroupCriterion", googleads.Object{"adGroup": group, "status": "ENABLED", "keyword": t.keyword()})
		}
		for _, t := range g.NegativeKeywords.all() {
			add(from+".negativeKeywords."+t.from, "adGroupCriterion", googleads.Object{"adGroup": group, "negative": true, "keyword": t.keyword()})
		}
		for j, ad := range g.Ads {
			text := googleads.Object{"headlines": texts(ad.Headlines), "descriptions": texts(ad.Descriptions)}
			if ad.Path1 != "" {
				text["path1"] = ad.Path1
			}
			if ad.Path2 != "" {
				text["path2"] = ad.Path2
			}
			add(fmt.Sprintf("%s.ads[%d]", from, j), "adGroupAd", googleads.Object{
				"adGroup": group, "status": "ENABLED", "ad": googleads.Object{"finalUrls": []string{ad.FinalURL}, "responsiveSearchAd": text},
			})
		}
	}
	return all
}

// micros is an amount in millionths, which JSON of the API writes as a string.
func micros(amount float64) string { return fmt.Sprintf("%.0f", math.Round(amount*1e6)) }

func texts(all []string) []googleads.Object {
	out := make([]googleads.Object, 0, len(all))
	for _, s := range all {
		out = append(out, googleads.Object{"text": s})
	}
	return out
}

type created struct {
	CustomerID string       `json:"customerId"`
	Currency   *string      `json:"currency"`
	DryRun     bool         `json:"dryRun"`
	Changed    bool         `json:"changed"`
	Campaign   createdPart  `json:"campaign"`
	AdGroups   []createdAds `json:"adGroups"`
	Plan       *plan        `json:"plan"`
}

type createdPart struct {
	ID     *string `json:"id"`
	Name   string  `json:"name"`
	Status string  `json:"status"`
}

type createdAds struct {
	ID   *string `json:"id"`
	Name string  `json:"name"`
}

func namedQuery(campaign string) string {
	return "SELECT campaign.id, campaign.name, campaign.status FROM campaign WHERE campaign.status != 'REMOVED' AND campaign.name = '" +
		strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(campaign) + "'"
}

func (s session) create(p *plan, dryRun bool) (*created, error) {
	made := &created{CustomerID: s.customer, DryRun: dryRun, Campaign: createdPart{Name: p.Name, Status: "PAUSED"}, AdGroups: []createdAds{}, Plan: p}
	rows, err := s.search(currencyQuery)
	if err != nil {
		return nil, err
	}
	if len(rows) > 0 {
		made.Currency = text(rows[0], "customer.currency_code")
	}
	if rows, err = s.search(namedQuery(p.Name)); err != nil {
		return nil, err
	}
	if len(rows) > 0 {
		made.Campaign = createdPart{text(rows[0], "campaign.id"), rows[0].Text("campaign.name"), rows[0].Text("campaign.status")}
		return made, nil
	}
	countries := make([]string, 0, len(p.Countries))
	for i, code := range p.Countries {
		country, err := s.country(code)
		if err != nil {
			return nil, err
		}
		if country == "" {
			return nil, planError{fmt.Errorf("countries[%d]: no country has the code %s", i, code)}
		}
		countries = append(countries, country)
	}

	parts := p.parts(s.customer, countries)
	operations := make([]googleads.Object, 0, len(parts))
	for _, part := range parts {
		operations = append(operations, part.operation)
	}
	names, err := s.client.MutateTogether(s.ctx, s.customer, operations, dryRun)
	if err != nil {
		if s.ctx.Err() != nil && !dryRun {
			return nil, timeoutError{fmt.Errorf("%w. The campaign may have been created anyway: see campaign list before trying again", s.cause(err))}
		}
		return nil, s.cause(locate(err, parts))
	}
	made.Changed = true
	for i, part := range parts {
		var id *string
		if !dryRun {
			_, _, last, err := googleads.SplitName(names[i])
			if err != nil {
				return nil, err
			}
			id = &last
		}
		if part.operation["campaignOperation"] != nil {
			made.Campaign.ID = id
		}
		if part.operation["adGroupOperation"] != nil {
			made.AdGroups = append(made.AdGroups, createdAds{id, p.AdGroups[len(made.AdGroups)].Name})
		}
	}
	return made, nil
}

// locate names the place in the file in each of Google's complaints, instead of
// the place in the request.
func locate(err error, parts []part) error {
	var api *googleads.APIError
	if !errors.As(err, &api) {
		return err
	}
	for i := range api.Details {
		d := &api.Details[i]
		for n, part := range parts {
			rest, found := strings.CutPrefix(d.Field, fmt.Sprintf("mutate_operations[%d]", n))
			if !found {
				continue
			}
			_, field, _ := strings.Cut(strings.TrimPrefix(rest, "."), ".")
			d.Field = strings.TrimSuffix(part.from+": "+field, ": ")
			break
		}
	}
	return err
}

func printCreated(w io.Writer, made *created) {
	p := made.Plan
	line := func(indent, label, format string, args ...any) {
		_, _ = fmt.Fprintf(w, "%s%-*s%s\n", indent, 14-len(indent), label, printable(fmt.Sprintf(format, args...)))
	}
	if !made.Changed {
		line("", "Exists", "%s (ID %s, %s)", made.Campaign.Name, dash(made.Campaign.ID), made.Campaign.Status)
		return
	}
	if made.DryRun {
		line("", "Would create", "%s, paused", p.Name)
	} else {
		line("", "Created", "%s, paused (ID %s)", p.Name, dash(made.Campaign.ID))
	}
	currency := ""
	if made.Currency != nil {
		currency = " " + *made.Currency
	}
	line("", "Budget", "%s%s a day, at most %s in a month", grouped(p.DailyBudget, 2), currency, grouped(p.DailyBudget*30.4, 2))
	bids := "as many clicks as the budget allows"
	if p.Bidding.Strategy == "MAXIMIZE_CONVERSIONS" {
		bids = "as many conversions as the budget allows"
	}
	if p.Bidding.MaxCpc != nil {
		bids += fmt.Sprintf(", at most %s%s a click", grouped(*p.Bidding.MaxCpc, 2), currency)
	}
	if p.Bidding.TargetCpa != nil {
		bids += fmt.Sprintf(", about %s%s a conversion", grouped(*p.Bidding.TargetCpa, 2), currency)
	}
	line("", "Bids for", "%s", bids)
	networks := "Google Search"
	if p.SearchPartners {
		networks += " and its search partners"
	}
	line("", "Shown on", "%s, to people in %s", networks, strings.Join(p.Countries, ", "))
	if p.FinalURLSuffix != "" {
		line("", "URL suffix", "%s", p.FinalURLSuffix)
	}
	if *p.ContainsEuPoliticalAdvertising {
		line("", "Declared", "political advertising in the EU")
	} else {
		line("", "Declared", "no political advertising in the EU")
	}
	printTerms := func(indent, label string, k *keywords) {
		for _, t := range k.all() {
			line(indent, label, "%-7s %s", strings.ToLower(t.match), t.text)
			label = ""
		}
	}
	printTerms("", "Never for", p.NegativeKeywords)
	for _, l := range p.Sitelinks {
		line("", "Sitelink", "%s", strings.Join(nonEmpty(l.Text, l.URL, l.Description1, l.Description2), " | "))
	}
	for i, g := range p.AdGroups {
		_, _ = fmt.Fprintln(w)
		id := ""
		if made.AdGroups[i].ID != nil {
			id = " (ID " + *made.AdGroups[i].ID + ")"
		}
		line("", "Ad group", "%s%s", g.Name, id)
		printTerms("  ", "Keywords", &g.Keywords)
		printTerms("  ", "Never for", g.NegativeKeywords)
		for _, ad := range g.Ads {
			line("  ", "Ad", "%s", ad.FinalURL)
			if ad.Path1 != "" || ad.Path2 != "" {
				line("    ", "Path", "%s", strings.Join(nonEmpty(ad.Path1, ad.Path2), "/"))
			}
			for _, h := range ad.Headlines {
				line("    ", "Headline", "%s", h)
			}
			for _, d := range ad.Descriptions {
				line("    ", "Text", "%s", d)
			}
		}
	}
}

func nonEmpty(all ...string) []string {
	var out []string
	for _, s := range all {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}
