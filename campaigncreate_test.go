package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const fullPlan = `{
	"name": "TW | Search | 跑鞋 | O'Neil",
	"dailyBudget": 1234.56,
	"bidding": {"strategy": "MAXIMIZE_CLICKS", "maxCpc": 30},
	"countries": ["TW", "US"],
	"containsEuPoliticalAdvertising": false,
	"searchPartners": true,
	"finalUrlSuffix": "utm_source=google",
	"negativeKeywords": {"phrase": ["free"], "broad": ["used"]},
	"sitelinks": [
		{"text": "Size guide", "url": "https://example.com/sizes"},
		{"text": "Returns", "url": "https://example.com/returns", "description1": "Within 30 days", "description2": "At no cost"}
	],
	"adGroups": [
		{"name": "Running", "keywords": {"exact": ["running shoes"], "phrase": ["跑鞋"]}, "negativeKeywords": {"exact": ["shoe rack"]},
			"ads": [{"finalUrl": "https://example.com/running", "path1": "running", "path2": "new",
				"headlines": ["Running Shoes", "Free Returns", "New Season"], "descriptions": ["Light shoes.", "Order today."]}]},
		{"name": "Trail", "keywords": {"broad": ["trail shoes"]},
			"ads": [{"finalUrl": "https://example.com/trail", "headlines": ["Trail Shoes", "Grip", "New"], "descriptions": ["Hold on.", "To the trail."]}]}
	]
}`

const fullRequest = `[
	{"campaignBudgetOperation": {"create": {"resourceName": "customers/1234567890/campaignBudgets/-1",
		"amountMicros": "1234560000", "deliveryMethod": "STANDARD", "explicitlyShared": false}}},
	{"campaignOperation": {"create": {"resourceName": "customers/1234567890/campaigns/-2", "name": "TW | Search | 跑鞋 | O'Neil",
		"status": "PAUSED", "advertisingChannelType": "SEARCH", "campaignBudget": "customers/1234567890/campaignBudgets/-1",
		"networkSettings": {"targetGoogleSearch": true, "targetSearchNetwork": true, "targetContentNetwork": false},
		"geoTargetTypeSetting": {"positiveGeoTargetType": "PRESENCE"}, "finalUrlSuffix": "utm_source=google",
		"containsEuPoliticalAdvertising": "DOES_NOT_CONTAIN_EU_POLITICAL_ADVERTISING", "targetSpend": {"cpcBidCeilingMicros": "30000000"}}}},
	{"campaignCriterionOperation": {"create": {"campaign": "customers/1234567890/campaigns/-2", "location": {"geoTargetConstant": "geoTargetConstants/2158"}}}},
	{"campaignCriterionOperation": {"create": {"campaign": "customers/1234567890/campaigns/-2", "location": {"geoTargetConstant": "geoTargetConstants/2840"}}}},
	{"campaignCriterionOperation": {"create": {"campaign": "customers/1234567890/campaigns/-2", "negative": true, "keyword": {"text": "free", "matchType": "PHRASE"}}}},
	{"campaignCriterionOperation": {"create": {"campaign": "customers/1234567890/campaigns/-2", "negative": true, "keyword": {"text": "used", "matchType": "BROAD"}}}},
	{"assetOperation": {"create": {"resourceName": "customers/1234567890/assets/-3", "finalUrls": ["https://example.com/sizes"], "sitelinkAsset": {"linkText": "Size guide"}}}},
	{"campaignAssetOperation": {"create": {"campaign": "customers/1234567890/campaigns/-2", "asset": "customers/1234567890/assets/-3", "fieldType": "SITELINK"}}},
	{"assetOperation": {"create": {"resourceName": "customers/1234567890/assets/-4", "finalUrls": ["https://example.com/returns"],
		"sitelinkAsset": {"linkText": "Returns", "description1": "Within 30 days", "description2": "At no cost"}}}},
	{"campaignAssetOperation": {"create": {"campaign": "customers/1234567890/campaigns/-2", "asset": "customers/1234567890/assets/-4", "fieldType": "SITELINK"}}},
	{"adGroupOperation": {"create": {"resourceName": "customers/1234567890/adGroups/-5", "campaign": "customers/1234567890/campaigns/-2",
		"name": "Running", "status": "ENABLED", "type": "SEARCH_STANDARD"}}},
	{"adGroupCriterionOperation": {"create": {"adGroup": "customers/1234567890/adGroups/-5", "status": "ENABLED", "keyword": {"text": "running shoes", "matchType": "EXACT"}}}},
	{"adGroupCriterionOperation": {"create": {"adGroup": "customers/1234567890/adGroups/-5", "status": "ENABLED", "keyword": {"text": "跑鞋", "matchType": "PHRASE"}}}},
	{"adGroupCriterionOperation": {"create": {"adGroup": "customers/1234567890/adGroups/-5", "negative": true, "keyword": {"text": "shoe rack", "matchType": "EXACT"}}}},
	{"adGroupAdOperation": {"create": {"adGroup": "customers/1234567890/adGroups/-5", "status": "ENABLED", "ad": {"finalUrls": ["https://example.com/running"],
		"responsiveSearchAd": {"path1": "running", "path2": "new", "headlines": [{"text": "Running Shoes"}, {"text": "Free Returns"}, {"text": "New Season"}],
			"descriptions": [{"text": "Light shoes."}, {"text": "Order today."}]}}}}},
	{"adGroupOperation": {"create": {"resourceName": "customers/1234567890/adGroups/-6", "campaign": "customers/1234567890/campaigns/-2",
		"name": "Trail", "status": "ENABLED", "type": "SEARCH_STANDARD"}}},
	{"adGroupCriterionOperation": {"create": {"adGroup": "customers/1234567890/adGroups/-6", "status": "ENABLED", "keyword": {"text": "trail shoes", "matchType": "BROAD"}}}},
	{"adGroupAdOperation": {"create": {"adGroup": "customers/1234567890/adGroups/-6", "status": "ENABLED", "ad": {"finalUrls": ["https://example.com/trail"],
		"responsiveSearchAd": {"headlines": [{"text": "Trail Shoes"}, {"text": "Grip"}, {"text": "New"}], "descriptions": [{"text": "Hold on."}, {"text": "To the trail."}]}}}}}
]`

// accountAnswers has what campaign create asks before it creates.
func accountAnswers(more map[string]answer) map[string]answer {
	all := map[string]answer{
		"customer":               {body: `{"results":[{"customer":{"currencyCode":"TWD"}}]}`},
		"geo_target_constant TW": {body: `{"results":[{"geoTargetConstant":{"resourceName":"geoTargetConstants/2158"}}]}`},
		"geo_target_constant US": {body: `{"results":[{"geoTargetConstant":{"resourceName":"geoTargetConstants/2840"}}]}`},
	}
	for from, a := range more {
		all[from] = a
	}
	return all
}

func (f *fakeAds) create(plan string, args ...string) result {
	f.t.Helper()
	return call{env: f.env(), stdin: plan}.run(f.t, append([]string{"campaign", "create", "-"}, args...)...)
}

// mutations is the body of each request that would change something.
func (f *fakeAds) mutations() (all []map[string]any) {
	for _, r := range f.asked() {
		if strings.HasSuffix(r.path, ":mutate") {
			all = append(all, decode(f.t, r.body))
		}
	}
	return all
}

func TestCampaignCreate(t *testing.T) {
	t.Parallel()
	f := newFake(t, accountAnswers(nil))
	r := f.create(fullPlan, "--yes", "--json")
	v := decode(t, r.out)
	if r.code != 0 || r.err != "" || v["dryRun"] != false || v["changed"] != true || v["currency"] != "TWD" || v["customerId"] != "1234567890" {
		t.Fatalf("exit %d, %q, %q", r.code, r.out, r.err)
	}
	if c := v["campaign"].(map[string]any); c["id"] != "101" || c["status"] != "PAUSED" || c["name"] != "TW | Search | 跑鞋 | O'Neil" {
		t.Errorf("campaign: %v", c)
	}
	groups, _ := json.Marshal(v["adGroups"])
	if string(groups) != `[{"id":"110","name":"Running"},{"id":"115","name":"Trail"}]` {
		t.Errorf("ad groups: %s", groups)
	}
	if !reflect.DeepEqual(v["plan"], any(decode(t, fullPlan))) {
		t.Errorf("plan: %v", v["plan"])
	}

	sent := f.mutations()
	if len(sent) != 1 || sent[0]["validateOnly"] != nil {
		t.Fatalf("sent %v", sent)
	}
	var want []any
	if err := json.Unmarshal([]byte(fullRequest), &want); err != nil {
		t.Fatal(err)
	}
	got := sent[0]["mutateOperations"].([]any)
	if len(got) != len(want) {
		t.Fatalf("%d operations, want %d", len(got), len(want))
	}
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Errorf("operation %d:\n%v\nwant\n%v", i, got[i], want[i])
		}
	}
	if !slices.ContainsFunc(f.asked(), func(r request) bool {
		return strings.HasSuffix(r.query, `campaign.name = 'TW | Search | 跑鞋 | O\'Neil'`)
	}) {
		t.Errorf("no query for the name: %v", f.asked())
	}
}

func TestCampaignCreateForPeople(t *testing.T) {
	t.Parallel()
	f := newFake(t, accountAnswers(nil))
	want := `Would create  TW | Search | 跑鞋 | O'Neil, paused
Budget        1,234.56 TWD a day, at most 37,530.62 in a month
Bids for      as many clicks as the budget allows, at most 30.00 TWD a click
Shown on      Google Search and its search partners, to people in TW, US
URL suffix    utm_source=google
Declared      no political advertising in the EU
Never for     phrase  free
              broad   used
Sitelink      Size guide | https://example.com/sizes
Sitelink      Returns | https://example.com/returns | Within 30 days | At no cost

Ad group      Running
  Keywords    exact   running shoes
              phrase  跑鞋
  Never for   exact   shoe rack
  Ad          https://example.com/running
    Path      running/new
    Headline  Running Shoes
    Headline  Free Returns
    Headline  New Season
    Text      Light shoes.
    Text      Order today.

Ad group      Trail
  Keywords    broad   trail shoes
  Ad          https://example.com/trail
    Headline  Trail Shoes
    Headline  Grip
    Headline  New
    Text      Hold on.
    Text      To the trail.
`
	if r := f.create(fullPlan, "--dry-run"); r.out != want || r.code != 0 || r.err != "" {
		t.Errorf("exit %d, %q, got:\n%s\nwant:\n%s", r.code, r.err, r.out, want)
	}
	want = strings.NewReplacer("Would create  TW | Search | 跑鞋 | O'Neil, paused", "Created       TW | Search | 跑鞋 | O'Neil, paused (ID 101)",
		"Ad group      Running", "Ad group      Running (ID 110)", "Ad group      Trail", "Ad group      Trail (ID 115)").Replace(want)
	if r := f.create(fullPlan, "--yes"); r.out != want || r.code != 0 || r.err != "" {
		t.Errorf("exit %d, %q, got:\n%s\nwant:\n%s", r.code, r.err, r.out, want)
	}
	if sent := f.mutations(); len(sent) != 2 || sent[0]["validateOnly"] != true || sent[1]["validateOnly"] != nil ||
		!reflect.DeepEqual(sent[0]["mutateOperations"], sent[1]["mutateOperations"]) {
		t.Errorf("the dry run checked something else than what was created: %v", sent)
	}
}

// TestCampaignCreateExample: the file that --help shows, read from disk, with
// the other bidding strategy.
func TestCampaignCreateExample(t *testing.T) {
	t.Parallel()
	f := newFake(t, accountAnswers(nil))
	file := filepath.Join(t.TempDir(), "shoes.json")
	plan := strings.NewReplacer(`"MAXIMIZE_CLICKS", "maxCpc": 1.5`, `"MAXIMIZE_CONVERSIONS", "targetCpa": 12.5`,
		`"containsEuPoliticalAdvertising": false`, `"containsEuPoliticalAdvertising": true`).Replace(planExample)
	if err := os.WriteFile(file, []byte(plan), 0o600); err != nil {
		t.Fatal(err)
	}
	r := f.run("campaign", "create", file, "--dry-run")
	if r.code != 0 || !strings.Contains(r.out, "as many conversions as the budget allows, about 12.50 TWD a conversion") ||
		!strings.Contains(r.out, "Shown on      Google Search, to people in US\n") || !strings.Contains(r.out, "Declared      political advertising in the EU\n") {
		t.Errorf("exit %d, %q, %q", r.code, r.out, r.err)
	}
	campaign, _ := json.Marshal(f.mutations()[0]["mutateOperations"].([]any)[1])
	for _, want := range []string{`"maximizeConversions":{"targetCpaMicros":"12500000"}`, `"containsEuPoliticalAdvertising":"CONTAINS_EU_POLITICAL_ADVERTISING"`, `"targetSearchNetwork":false`} {
		if !strings.Contains(string(campaign), want) {
			t.Errorf("no %s in %s", want, campaign)
		}
	}
	if r := f.create(planExample, "--dry-run", "--json"); r.code != 0 || decode(t, r.out)["dryRun"] != true || decode(t, r.out)["campaign"].(map[string]any)["id"] != nil {
		t.Errorf("exit %d, %q, %q", r.code, r.out, r.err)
	}
}

func TestCampaignCreateAgain(t *testing.T) {
	t.Parallel()
	f := newFake(t, accountAnswers(map[string]answer{"campaign": {body: `{"results":[{"campaign":{"id":"7","name":"US | Search | Running shoes","status":"ENABLED"}}]}`}}))
	for _, how := range []string{"--yes", "--dry-run"} {
		r := f.create(planExample, how, "--json")
		v := decode(t, r.out)
		if c := v["campaign"].(map[string]any); r.code != 0 || v["changed"] != false || c["id"] != "7" || c["status"] != "ENABLED" || !strings.Contains(r.err, "nothing was created") {
			t.Errorf("%s: exit %d, %q, %q", how, r.code, r.out, r.err)
		}
	}
	if r := f.create(planExample, "--yes"); r.out != "Exists        US | Search | Running shoes (ID 7, ENABLED)\n" {
		t.Errorf("%q", r.out)
	}
	if sent := f.mutations(); len(sent) != 0 {
		t.Errorf("sent %v", sent)
	}
}

func TestCampaignCreateRefusesAFile(t *testing.T) {
	t.Parallel()
	f := newFake(t, nil)
	refused := func(why string, r result, text string) {
		t.Helper()
		v := decode(t, r.out)
		if r.code != exitFailed || v["code"] != "INVALID_FILE" || v["usage"] != false || !strings.Contains(v["error"].(string), text) {
			t.Errorf("%s: exit %d, %q", why, r.code, r.out)
		}
	}
	for _, c := range []struct{ old, new, text string }{
		{`"dailyBudget": 20`, `"dailyBudgte": 20`, `unknown field "dailyBudgte"`},
		{`"dailyBudget": 20`, `"dailyBudget": "20"`, "dailyBudget"},
		{`"dailyBudget": 20`, `"dailyBudget": 0`, "dailyBudget: takes an amount above 0"},
		{`"US | Search | Running shoes"`, `" "`, "name: a campaign needs one"},
		{`"US | Search | Running shoes"`, `"a\u0007"`, "name: a campaign needs one"},
		{`"MAXIMIZE_CLICKS"`, `"MANUAL_CPC"`, `bidding.strategy: takes MAXIMIZE_CLICKS or MAXIMIZE_CONVERSIONS, got "MANUAL_CPC"`},
		{`"MAXIMIZE_CLICKS"`, `"MAXIMIZE_CONVERSIONS"`, "bidding.maxCpc: goes with MAXIMIZE_CLICKS"},
		{`"maxCpc"`, `"targetCpa"`, "bidding.targetCpa: goes with MAXIMIZE_CONVERSIONS"},
		{`"maxCpc": 1.5`, `"maxCpc": 0`, "bidding: takes an amount above 0"},
		{`"MAXIMIZE_CLICKS", "maxCpc": 1.5`, `"MAXIMIZE_CONVERSIONS", "targetCpa": -1`, "bidding: takes an amount above 0"},
		{`["US"]`, `[]`, "countries: without any"},
		{`["US"]`, `["US", "usa"]`, `countries[1]: takes a code such as US, got "usa"`},
		{`"containsEuPoliticalAdvertising": false,`, ``, "containsEuPoliticalAdvertising: Google asks"},
		{`{"phrase": ["running shoes"], "exact": ["buy running shoes"]}`, `{}`, "adGroups[0].keywords"},
	} {
		plan := strings.Replace(planExample, c.old, c.new, 1)
		if plan == planExample {
			t.Fatalf("the example has no %s", c.old)
		}
		refused(c.new, f.create(plan, "--yes", "--json"), c.text)
	}
	refused("no ads", f.create(`{"adGroups":[{"keywords":{"exact":["a"]}}]}`, "--yes", "--json"), "adGroups[0].ads")
	refused("no ad groups", f.create(`{}`, "--yes", "--json"), "adGroups: a campaign without any")
	refused("nothing", f.create("", "--yes", "--json"), "EOF")
	refused("two documents", f.create(planExample+"{}", "--yes", "--json"), "more than one JSON document")
	if n := len(f.asked()); n != 0 {
		t.Errorf("sent %d requests", n)
	}

	dir := t.TempDir()
	for path, text := range map[string]string{filepath.Join(dir, "none.json"): "no such file: ", dir: "is a directory"} {
		if r := f.run("campaign", "create", path, "--yes", "--json"); r.code != exitFailed || decode(t, r.out)["code"] != "FAILED" || !strings.Contains(r.err, text) {
			t.Errorf("%s: exit %d, %q", path, r.code, r.err)
		}
	}
	nowhere := newFake(t, accountAnswers(map[string]answer{"geo_target_constant US": {body: `{}`}}))
	refused("no such country", nowhere.create(planExample, "--yes", "--json"), "countries[0]: no country has the code US")
	if sent := nowhere.mutations(); len(sent) != 0 {
		t.Errorf("sent %v", sent)
	}
}

func TestCampaignCreateRefusedByGoogle(t *testing.T) {
	t.Parallel()
	complaint := func(operation int, kind, field string) string {
		return `{"errorCode":{"stringLengthError":"TOO_LONG"},"message":"Too long.","location":{"fieldPathElements":[{"fieldName":"mutate_operations","index":` +
			string(mustJSON(operation)) + `},{"fieldName":"` + kind + `"},{"fieldName":"create"}` + field + `]}}`
	}
	f := newFake(t, accountAnswers(map[string]answer{"mutate": {status: 400, body: `{"error":{"status":"INVALID_ARGUMENT","details":[{"requestId":"abc","errors":[` +
		strings.Join([]string{
			complaint(14, "ad_group_ad_operation", `,{"fieldName":"ad"},{"fieldName":"responsive_search_ad"},{"fieldName":"headlines","index":1},{"fieldName":"text"}`),
			complaint(1, "campaign_operation", `,{"fieldName":"name"}`),
			complaint(12, "ad_group_criterion_operation", ""),
			complaint(99, "campaign_operation", ""),
			`{"errorCode":{"internalError":"INTERNAL_ERROR"},"message":"No place."}`,
		}, ",") + `]}]}}`}}))
	r := f.create(fullPlan, "--dry-run", "--json")
	v := decode(t, r.out)
	if r.code != exitFailed || v["code"] != "GOOGLE_ADS_ERROR" || v["requestId"] != "abc" {
		t.Errorf("exit %d, %q", r.code, r.out)
	}
	for _, want := range []string{
		"`adGroups[0].ads[0]: ad.responsive_search_ad.headlines[1].text`: Too long.", "`campaign: name`: Too long.",
		"`adGroups[0].keywords.phrase[0]`: Too long.", "`mutate_operations[99].campaign_operation`: Too long.", "- No place.",
	} {
		if !strings.Contains(v["error"].(string), want) {
			t.Errorf("no %s in %s", want, v["error"])
		}
	}
}

func TestCampaignCreateFailsOnTheWay(t *testing.T) {
	t.Parallel()
	refused := answer{status: 403, body: adsError("authorizationError.ACTION_NOT_PERMITTED")}
	for _, from := range []string{"customer", "campaign", "geo_target_constant US", "mutate"} {
		f := newFake(t, accountAnswers(map[string]answer{from: refused}))
		if r := f.create(planExample, "--yes", "--json"); r.code != exitAuth || decode(t, r.out)["code"] != "AUTH" {
			t.Errorf("%s: exit %d, %q", from, r.code, r.out)
		}
	}
	// After an answer that leaves it open, sending the campaign again could make
	// a second one.
	f := newFake(t, accountAnswers(map[string]answer{"mutate": {status: 500, body: `{}`}}))
	if r := f.create(planExample, "--yes", "--json"); r.code != exitFailed || !strings.Contains(r.err, "may have made the changes anyway") || len(f.mutations()) != 1 {
		t.Errorf("exit %d, %d requests, %q", r.code, len(f.mutations()), r.err)
	}
	f = newFake(t, accountAnswers(map[string]answer{"mutate": {status: stalled}}))
	for how, open := range map[string]bool{"--yes": true, "--dry-run": false} {
		r := f.create(planExample, how, "--timeout", "2", "--json")
		if r.code != exitFailed || decode(t, r.out)["code"] != "TIMEOUT" || strings.Contains(r.err, "may have been created") != open {
			t.Errorf("%s: exit %d, %q", how, r.code, r.err)
		}
	}
	f = newFake(t, accountAnswers(map[string]answer{"mutate": {body: `{"mutateOperationResponses":[]}`}}))
	if r := f.create(planExample, "--yes", "--json"); r.code != exitFailed {
		t.Errorf("an answer without names: exit %d, %q", r.code, r.out)
	}
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
