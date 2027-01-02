package main

// Builds the binary once and runs it, against a server that stands in for
// Google. Tests run in parallel.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

var bin, releaseBin string

// coverDir collects what the runs of the binary cover; make cover sets it.
var coverDir = os.Getenv("CLI_COVER_DIR")

func TestMain(m *testing.M) {
	dir, _ := os.MkdirTemp("", name)
	bin, releaseBin = filepath.Join(dir, "test"), filepath.Join(dir, "release")
	for out, flags := range map[string]string{bin: "-X main.testBuild=yes", releaseBin: ""} {
		args := []string{"build", "-ldflags", flags, "-o", out}
		if coverDir != "" {
			args = append(args, "-cover")
		}
		if out, err := exec.Command("go", append(args, ".")...).CombinedOutput(); err != nil {
			panic(string(out))
		}
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

type result struct {
	out, err string
	code     int
}

type call struct {
	binary, stdin string
	env           []string
}

// run has stdin at its end and a time limit, so a command that prompts fails
// instead of hanging, and none of the caller's GOOGLE_* variables.
func (c call) run(t *testing.T, args ...string) result {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	binary := bin
	if c.binary != "" {
		binary = c.binary
	}
	var o, e bytes.Buffer
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Dir = t.TempDir()
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, "GOOGLE") }), c.env...)
	if coverDir != "" {
		cmd.Env = append(cmd.Env, "GOCOVERDIR="+coverDir)
	}
	cmd.Stdin = strings.NewReader(c.stdin)
	cmd.Stdout, cmd.Stderr = &o, &e
	_ = cmd.Run()
	return result{o.String(), e.String(), cmd.ProcessState.ExitCode()}
}

func (f *fakeAds) run(args ...string) result {
	f.t.Helper()
	return call{env: f.env()}.run(f.t, args...)
}

func (f *fakeAds) env() []string {
	return []string{"GOOGLEADS_CLI_TEST_ENDPOINT=" + f.url, "GOOGLE_ADS_CUSTOMER_ID=123-456-7890"}
}

// decode also fails on a second document.
func decode(t *testing.T, s string) map[string]any {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatalf("not one JSON document: %q", s)
	}
	return v
}

func items(t *testing.T, r result) []map[string]any {
	t.Helper()
	all := []map[string]any{}
	for _, it := range decode(t, r.out)["items"].([]any) {
		all = append(all, it.(map[string]any))
	}
	return all
}

var commands = [][]string{{"campaign", "list"}, {"report"}, {"search-terms"}, {"query", "SELECT customer.id FROM customer"},
	{"recommendation", "list"}, {"keyword-ideas", "--url", "https://example.com"}, {"keyword-volumes", "--keyword", "shoes"}}

func TestHelp(t *testing.T) {
	t.Parallel()
	cases := [][]string{{}, {"--help"}, {"-h"}, {"help", "report"}, {"campaign"}, {"describe", "-h"}, {"campaign", "create", "--help"}}
	for _, c := range commands {
		cases = append(cases, append(slices.Clone(c), "--help"))
	}
	for _, args := range cases {
		r := call{}.run(t, args...)
		if r.code != 0 || !strings.Contains(r.out, "Usage") || !strings.Contains(r.out, "3 partial") || r.err != "" {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, r.code, r.out, r.err)
		}
		for line := range strings.Lines(r.out) {
			if len(line) > 101 {
				t.Errorf("%v: wider than 100 columns: %q", args, line)
			}
		}
	}
	if r := (call{}).run(t, "--version"); r.out != name+" "+version+"\n" {
		t.Errorf("version: %q", r.out)
	}
}

func TestUsageErrors(t *testing.T) {
	t.Parallel()
	f := newFake(t, nil)
	cases := [][]string{
		{"--zz"}, {"nope"}, {"-v"}, {"describe", "zz"}, {"campaign", "nope"},
		{"campaign", "list", "--status", "active"}, {"campaign", "list", "--status", "paused,paused"},
		{"report", "--by", "keyword"}, {"report", "--by", ""}, {"report", "--during", "LAST_90_DAYS"}, {"report", "--during", "TODAY,YESTERDAY"},
		{"report", "--since", "2026-01-01"}, {"report", "--until", "2026-01-01"}, {"report", "--since", "2026-01-31", "--until", "2026-01-01"},
		{"report", "--since", "2026-02-30", "--until", "2026-03-01"}, {"report", "--since", "2026-01-01' OR", "--until", "2026-03-01"},
		{"report", "--since", "2026-01-01", "--until", "2026-01-31", "--during", "TODAY"},
		{"query"}, {"query", ""}, {"query", "DELETE"}, {"query", "SELECT a\x07 FROM b"}, {"query", "-"},
		{"report", "--customer-id", "123"}, {"report", "--customer-id", "1234567890/x"}, {"report", "--login-customer-id", "12-34567890"},
		{"report", "--impersonate", "a/b@example.com"}, {"report", "--timeout", "1.5"}, {"search-terms", "--since", "x"}, {"report", "--limit", "99999999999999999999"},
		{"recommendation", "list", "--type", "KEYWORD') OR"}, {"recommendation", "list", "--type", ""}, {"recommendation", "nope"},
		{"keyword-ideas"}, {"keyword-ideas", "--url", "example.com"}, {"keyword-ideas", "--url", "ftp://example.com"}, {"keyword-ideas", "--url", "https://"}, {"keyword-ideas", "--url", "https://:443"},
		{"keyword-ideas", "--keyword", " "}, {"keyword-ideas", "--keyword", "shoes", "--keyword", "a\x07"},
		{"keyword-volumes"}, {"keyword-volumes", "--keyword", ""}, {"keyword-volumes", "--keyword", "shoes", "--country", "usa"},
		{"keyword-volumes", "--keyword", "shoes", "--country", "U' "}, {"keyword-volumes", "--keyword", "shoes", "--language", "en' OR"},
		{"keyword-ideas", "--keyword", "shoes", "--language", "zh-TW"}, {"access", "extra"}, {"access", "--zz"},
		{"campaign", "create", "x.json"}, {"campaign", "create", "x.json", "--dry-run", "--yes"}, {"campaign", "create", "--dry-run"},
		{"campaign", "create", "x.json", "y.json", "--dry-run"}, {"campaign", "create", "", "--dry-run"}, {"campaign", "create", "x.json", "--dry-run", "--zz"},
	}
	for _, c := range commands {
		cases = append(cases, append(slices.Clone(c), "--zz"), append(slices.Clone(c), "extra"),
			append(slices.Clone(c), "--limit", "x"), append(slices.Clone(c), "--limit", "0x3"), append(slices.Clone(c), "--limit=-1"))
	}
	for _, args := range cases {
		r := f.run(append(args, "--json")...)
		if r.code != exitUsage || !strings.Contains(r.err, "--help") {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, r.code, r.out, r.err)
			continue
		}
		if v := decode(t, r.out); v["usage"] != true || v["code"] != "USAGE" {
			t.Errorf("%v: %v", args, v)
		}
	}
	if n := len(f.asked()); n != 0 {
		t.Errorf("sent %d requests", n)
	}
}

func TestWhichAccountAndCredentials(t *testing.T) {
	t.Parallel()
	f := newFake(t, nil)
	if r := f.run("report", "--customer-id", "999-999-9999", "--login-customer-id", "5555555555"); r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.err)
	}
	got := f.asked()[0]
	if got.path != "/v26/customers/9999999999/googleAds:search" || got.login != "5555555555" || got.agent != name+"/"+version {
		t.Errorf("unexpected request: %+v", got)
	}
	for why, c := range map[string]struct {
		env  []string
		args []string
		text string
	}{
		"no account":      {nil, nil, "--customer-id"},
		"two credentials": {[]string{"GOOGLE_ADS_CUSTOMER_ID=1234567890", "GOOGLE_ADS_ACCESS_TOKEN=x", "GOOGLE_ADS_JSON_KEY_FILE_PATH=y"}, nil, "only one way"},
		"a bad account":   {[]string{"GOOGLE_ADS_CUSTOMER_ID=12"}, nil, "GOOGLE_ADS_CUSTOMER_ID"},
	} {
		r := call{env: c.env}.run(t, append([]string{"report"}, c.args...)...)
		if r.code != exitUsage || !strings.Contains(r.err, c.text) {
			t.Errorf("%s: exit %d, %q", why, r.code, r.err)
		}
	}
	// The flag takes the place of the credentials in the environment.
	env := append(f.env(), "GOOGLE_ADS_ACCESS_TOKEN=x", "GOOGLE_ADS_JSON_KEY_FILE_PATH=y")
	if r := (call{env: env}).run(t, "report", "--impersonate", "ads@example.iam.gserviceaccount.com"); r.code != 0 {
		t.Errorf("exit %d: %s", r.code, r.err)
	}
}

// TestReleaseBuildAsksOnlyGoogle: an endpoint in the environment must not
// receive the requests of a real build.
func TestReleaseBuildAsksOnlyGoogle(t *testing.T) {
	t.Parallel()
	f := newFake(t, nil)
	env := append(f.env(), "GOOGLE_ADS_JSON_KEY_FILE_PATH=/nonexistent")
	r := call{binary: releaseBin, env: env}.run(t, "report", "--json")
	if r.code != exitAuth || decode(t, r.out)["code"] != "AUTH" || len(f.asked()) != 0 {
		t.Errorf("exit %d, %d requests, %q", r.code, len(f.asked()), r.out)
	}
}

const campaignRows = `{"results":[
	{"customer":{"currencyCode":"TWD"},"campaign":{"id":"1","name":"夏季\u001b特賣","status":"ENABLED","primaryStatus":"ELIGIBLE",
		"advertisingChannelType":"SEARCH","biddingStrategyType":"TARGET_SPEND","startDateTime":"2026-01-01 00:00:00"},
		"campaignBudget":{"amountMicros":"1234560000","explicitlyShared":true}},
	{"customer":{"currencyCode":"TWD"},"campaign":{"id":"2","name":"B","status":"PAUSED"},"campaignBudget":{"totalAmountMicros":"5000000"}}]}`

func TestCampaignList(t *testing.T) {
	t.Parallel()
	f := newFake(t, map[string]answer{"campaign": {body: campaignRows}})
	r := f.run("campaign", "list", "--json")
	v, all := decode(t, r.out), items(t, r)
	if r.code != 0 || v["customerId"] != "1234567890" || v["currency"] != "TWD" || v["total"] != 2.0 || v["truncated"] != false {
		t.Errorf("exit %d, %q", r.code, r.out)
	}
	if c := all[0]; c["id"] != "1" || c["dailyBudget"] != 1234.56 || c["budgetShared"] != true || c["totalBudget"] != nil || c["endDateTime"] != nil {
		t.Errorf("first: %v", c)
	}
	if c := all[1]; c["totalBudget"] != 5.0 || c["dailyBudget"] != nil || c["primaryStatus"] != nil {
		t.Errorf("second: %v", c)
	}
	if q := f.asked()[0].query; !strings.Contains(q, "campaign.status IN ('ENABLED', 'PAUSED')") {
		t.Errorf("query: %s", q)
	}
	f.run("campaign", "list", "--status", "Removed")
	if q := f.asked()[1].query; !strings.Contains(q, "campaign.status IN ('REMOVED')") {
		t.Errorf("query: %s", q)
	}
	want := "" +
		"ID  STATUS   PRIMARY STATUS  TYPE    BIDDING       DAILY BUDGET (TWD)  TOTAL BUDGET (TWD)  NAME\n" +
		"1   ENABLED  ELIGIBLE        SEARCH  TARGET_SPEND            1,234.56                   -  夏季?特賣\n" +
		"2   PAUSED   -               -       -                              -                5.00  B\n"
	if r := f.run("campaign", "list"); r.out != want {
		t.Errorf("got:\n%s\nwant:\n%s", r.out, want)
	}
}

const reportRows = `{"results":[
	{"customer":{"currencyCode":"USD","timeZone":"Europe/Paris"},"campaign":{"id":"1","name":"Cheap"},
		"metrics":{"impressions":"10","clicks":"0","costMicros":"100000","conversions":0,"allConversions":0}},
	{"customer":{"currencyCode":"USD","timeZone":"Europe/Paris"},"campaign":{"id":"2","name":"特賣"},
		"metrics":{"impressions":"1234567","clicks":"3","costMicros":"1000200000","conversions":1,"conversionsValue":50,"allConversions":2.5,"allConversionsValue":80}}]}`

func TestReport(t *testing.T) {
	t.Parallel()
	f := newFake(t, map[string]answer{"campaign": {body: reportRows}})
	r := f.run("report", "--json", "--limit", "1")
	v := decode(t, r.out)
	first := items(t, r)[0]
	if first["campaignName"] != "特賣" || first["cost"] != 1000.2 || first["averageCpc"] != 333.4 || first["costPerConversion"] != 1000.2 ||
		first["costPerAllConversions"] != 400.08 || first["allConversionsValue"] != 80.0 {
		t.Errorf("the most expensive first: %v", first)
	}
	if _, ok := first["date"]; ok {
		t.Errorf("a dimension that was not asked for: %v", first)
	}
	// The totals count what --limit hides.
	totals := v["totals"].(map[string]any)
	if totals["cost"] != 1000.3 || totals["impressions"] != 1234577.0 || v["total"] != 2.0 || v["shown"] != 1.0 || v["truncated"] != true {
		t.Errorf("totals %v in %q", totals, r.out)
	}
	if v["timeZone"] != "Europe/Paris" || v["dateRange"].(map[string]any)["during"] != "LAST_30_DAYS" || !strings.Contains(r.err, "1 of 2 shown; --limit 0 for all") {
		t.Errorf("%q, stderr %q", r.out, r.err)
	}
	want := "" +
		"IMPRESSIONS  CLICKS  COST (USD)     CPC  CONVERSIONS  ALL CONVERSIONS  COST / ALL CONV.  CAMPAIGN\n" +
		"  1,234,567       3    1,000.20  333.40         1.00             2.50            400.08  特賣\n" +
		"         10       0        0.10       -         0.00             0.00                 -  Cheap\n" +
		"  1,234,577       3    1,000.30  333.43         1.00             2.50            400.12  TOTAL\n"
	if r := f.run("report"); r.out != want {
		t.Errorf("got:\n%s\nwant:\n%s", r.out, want)
	}
}

func TestReportPeriodAndOrder(t *testing.T) {
	t.Parallel()
	row := func(date, device string, cost int) string {
		return fmt.Sprintf(`{"segments":{"date":%q,"device":%q},"metrics":{"costMicros":"%d"}}`, date, device, cost)
	}
	f := newFake(t, map[string]answer{"customer": {body: `{"results":[` + strings.Join([]string{
		row("2026-01-02", "MOBILE", 9), row("2026-01-01", "TABLET", 1), row("2026-01-01", "DESKTOP", 1), row("2026-01-01", "MOBILE", 5),
	}, ",") + `]}`}})
	r := f.run("report", "--by", "Device,date", "--since", "2026-01-01", "--until", "2026-01-31", "--json")
	var got []string
	for _, it := range items(t, r) {
		got = append(got, fmt.Sprint(it["date"], " ", it["device"]))
	}
	if want := []string{"2026-01-01 MOBILE", "2026-01-01 DESKTOP", "2026-01-01 TABLET", "2026-01-02 MOBILE"}; !slices.Equal(got, want) {
		t.Errorf("order: %v", got)
	}
	if q := f.asked()[0].query; !strings.HasSuffix(q, "WHERE segments.date BETWEEN '2026-01-01' AND '2026-01-31'") {
		t.Errorf("query: %s", q)
	}
	f.run("report", "--by", "date", "--during", "last_month")
	if q := f.asked()[1].query; !strings.HasSuffix(q, "WHERE segments.date DURING LAST_MONTH") {
		t.Errorf("query: %s", q)
	}
}

var termAnswers = map[string]answer{
	termView: {body: `{"results":[{"campaignSearchTermView":{"searchTerm":"shoes"},"campaign":{"id":"1"},
		"metrics":{"impressions":"9","clicks":"2","costMicros":"1000000","conversions":0,"allConversions":1}}]}`},
	smartTermView: {body: `{"results":[{"smartCampaignSearchTermView":{"searchTerm":"跑鞋 推薦","campaign":"customers/1234567890/campaigns/2"},
		"metrics":{"impressions":"20","clicks":"4","costMicros":"3000000"}}]}`},
	"campaign": {body: `{"results":[{"customer":{"currencyCode":"USD","timeZone":"Asia/Taipei"},"campaign":{"id":"1","name":"Shop"}},
		{"customer":{"currencyCode":"USD","timeZone":"Asia/Taipei"},"campaign":{"id":"2","name":"Smart"}}]}`},
}

func TestSearchTerms(t *testing.T) {
	t.Parallel()
	f := newFake(t, termAnswers)
	r := f.run("search-terms", "--json")
	all := items(t, r)
	if r.code != 0 || len(all) != 2 || decode(t, r.out)["currency"] != "USD" {
		t.Fatalf("exit %d, %q", r.code, r.out)
	}
	if s := all[0]; s["term"] != "跑鞋 推薦" || s["campaignId"] != "2" || s["campaignName"] != "Smart" || s["averageCpc"] != 0.75 || s["conversions"] != nil || s["allConversions"] != nil {
		t.Errorf("a Smart campaign's term: %v", s)
	}
	if s := all[1]; s["term"] != "shoes" || s["campaignName"] != "Shop" || s["conversions"] != 0.0 || s["allConversions"] != 1.0 {
		t.Errorf("another campaign's term: %v", s)
	}
	want := "" +
		"IMPRESSIONS  CLICKS  COST (USD)   CPC  ALL CONVERSIONS  SEARCH TERM  CAMPAIGN\n" +
		"         20       4        3.00  0.75                -  跑鞋 推薦    Smart\n" +
		"          9       2        1.00  0.50             1.00  shoes        Shop\n"
	if r := f.run("search-terms"); r.out != want {
		t.Errorf("got:\n%s\nwant:\n%s", r.out, want)
	}
}

func TestSearchTermsPartial(t *testing.T) {
	t.Parallel()
	refused := answer{400, adsError("queryError.PROHIBITED_METRIC")}
	with := func(broken ...string) *fakeAds {
		answers := map[string]answer{}
		for k, v := range termAnswers {
			answers[k] = v
			if slices.Contains(broken, k) {
				answers[k] = refused
			}
		}
		return newFake(t, answers)
	}
	for _, broken := range []string{termView, smartTermView, "campaign"} {
		r := with(broken).run("search-terms", "--json")
		problems, _ := decode(t, r.out)["problems"].([]any)
		if r.code != exitPartial || len(problems) != 1 || problems[0].(map[string]any)["input"] != broken || !strings.Contains(r.err, "cannot read "+broken) {
			t.Errorf("%s: exit %d, %q, %q", broken, r.code, r.out, r.err)
		}
	}
	r := with(termView, smartTermView).run("search-terms", "--json")
	if v := decode(t, r.out); r.code != exitFailed || v["code"] != "INVALID_QUERY" || v["items"] != nil {
		t.Errorf("no terms at all: exit %d, %q", r.code, r.out)
	}
}

func TestQuery(t *testing.T) {
	t.Parallel()
	f := newFake(t, map[string]answer{"campaign": {body: `{"results":[
		{"campaign":{"id":"1","name":"<A> & B","labels":["x","y"]},"metrics":{"costMicros":"9007199254740993","ctr":0.5}},{"campaign":{"id":"2"}}]}`}})
	query := "select campaign.id,\n\tcampaign.name, campaign.labels, metrics.ctr from campaign"
	r := f.run("query", strings.ToUpper(query[:6])+query[6:len(query)-13]+" FROM campaign", "--json")
	all := items(t, r)
	if r.code != 0 || len(all) != 2 || all[0]["metrics"].(map[string]any)["costMicros"] != "9007199254740993" || !strings.Contains(r.out, "<A> & B") {
		t.Errorf("exit %d, %q, %q", r.code, r.out, r.err)
	}
	piped := call{env: f.env(), stdin: "SELECT campaign.id, campaign.name, campaign.labels, metrics.ctr FROM campaign\n"}.run(t, "query", "-", "--limit", "1")
	want := "" +
		"campaign.id  campaign.name  campaign.labels  metrics.ctr\n" +
		"1            <A> & B        [\"x\",\"y\"]        0.5\n"
	if piped.out != want || !strings.Contains(piped.err, "1 of 2 shown") {
		t.Errorf("got:\n%s\nwant:\n%s%s", piped.out, want, piped.err)
	}
	if q := f.asked()[1].query; q != "SELECT campaign.id, campaign.name, campaign.labels, metrics.ctr FROM campaign" {
		t.Errorf("sent %q", q)
	}
}

func TestFailures(t *testing.T) {
	t.Parallel()
	for code, want := range map[string]struct {
		answer answer
		exit   int
	}{
		"INVALID_QUERY":    {answer{400, adsError("queryError.UNRECOGNIZED_FIELD")}, exitFailed},
		"AUTH":             {answer{403, adsError("authorizationError.USER_PERMISSION_DENIED")}, exitAuth},
		"ACCESS_LEVEL":     {answer{403, adsError(testAccessOnly)}, exitAuth},
		"RATE_LIMITED":     {answer{429, adsError("quotaError.RESOURCE_EXHAUSTED")}, exitRateLimited},
		"GOOGLE_ADS_ERROR": {answer{400, adsError("requestError.INVALID_CUSTOMER_ID")}, exitFailed},
	} {
		r := newFake(t, map[string]answer{"campaign": want.answer}).run("report", "--json")
		if v := decode(t, r.out); r.code != want.exit || v["code"] != code || v["usage"] != false || v["requestId"] != "abc" || !strings.Contains(r.err, "It failed.") {
			t.Errorf("%s: exit %d, %q, %q", code, r.code, r.out, r.err)
		}
	}
	f := newFake(t, nil)
	closed := call{env: []string{"GOOGLEADS_CLI_TEST_ENDPOINT=http://127.0.0.1:1", "GOOGLE_ADS_CUSTOMER_ID=1234567890"}}
	if r := closed.run(t, "report", "--json"); r.code != exitFailed || decode(t, r.out)["code"] != "NETWORK" {
		t.Errorf("no network: exit %d, %q", r.code, r.out)
	}
	unsigned := call{binary: releaseBin, env: append(f.env(), "GOOGLE_APPLICATION_CREDENTIALS=/nonexistent")}
	if r := unsigned.run(t, "report", "--json"); r.code != exitAuth || decode(t, r.out)["code"] != "AUTH" || !strings.Contains(r.err, "gcloud auth application-default login") {
		t.Errorf("no credentials: exit %d, %q", r.code, r.out)
	}
}

func TestTimeout(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{{"report"}, {"keyword-ideas", "--keyword", "shoes"}, {"keyword-volumes", "--keyword", "shoes"}, {"access"}} {
		release := make(chan struct{})
		f := newStalled(t, release, make(chan struct{}, 1))
		r := call{env: []string{"GOOGLEADS_CLI_TEST_ENDPOINT=" + f, "GOOGLE_ADS_CUSTOMER_ID=1234567890"}}.run(t, append(args, "--timeout", "1", "--json")...)
		close(release)
		if v := decode(t, r.out); r.code != exitFailed || v["code"] != "TIMEOUT" || !strings.Contains(r.err, "within 1 s") {
			t.Errorf("%v: exit %d, %q", args, r.code, r.out)
		}
	}
}

const recommendationRows = `{"results":[
	{"recommendation":{"resourceName":"customers/1234567890/recommendations/b","type":"KEYWORD","dismissed":true,
		"campaign":"customers/1234567890/campaigns/2","keywordRecommendation":{"keyword":{"text":"跑鞋","matchType":"BROAD"}}},"campaign":{"name":"特賣"}},
	{"recommendation":{"resourceName":"customers/1234567890/recommendations/a","type":"CAMPAIGN_BUDGET","dismissed":false,
		"impact":{"baseMetrics":{"clicks":1000,"costMicros":"5000000","conversions":2},"potentialMetrics":{"impressions":9000,"clicks":2500.4,"costMicros":"1505500000","conversions":1.5}},
		"campaignBudgetRecommendation":{"recommendedBudgetAmountMicros":"20000000"}}},
	{"recommendation":{"resourceName":"customers/1234567890/recommendations/c","type":"TEXT_AD","impact":{"potentialMetrics":{"clicks":5}}}}]}`

func TestRecommendationList(t *testing.T) {
	t.Parallel()
	f := newFake(t, map[string]answer{
		"recommendation": {body: recommendationRows},
		"customer":       {body: `{"results":[{"customer":{"currencyCode":"USD","optimizationScore":0.75}}]}`},
	})
	r := f.run("recommendation", "list", "--json")
	all, v := items(t, r), decode(t, r.out)
	if r.code != 0 || len(all) != 3 || v["optimizationScore"] != 0.75 || v["currency"] != "USD" || v["customerId"] != "1234567890" {
		t.Fatalf("exit %d, %q", r.code, r.out)
	}
	budget, keyword := all[0], all[1]
	estimate := budget["impact"].(map[string]any)
	base, potential := estimate["base"].(map[string]any), estimate["potential"].(map[string]any)
	if budget["type"] != "CAMPAIGN_BUDGET" || budget["campaignId"] != nil || budget["campaignName"] != nil || budget["dismissed"] != false ||
		base["cost"] != 5.0 || base["impressions"] != nil || potential["cost"] != 1505.5 || potential["impressions"] != 9000.0 ||
		budget["details"].(map[string]any)["recommendedBudgetAmountMicros"] != "20000000" {
		t.Errorf("first: %v", budget)
	}
	if keyword["campaignId"] != "2" || keyword["campaignName"] != "特賣" || keyword["dismissed"] != true || keyword["impact"] != nil ||
		keyword["details"].(map[string]any)["keyword"].(map[string]any)["text"] != "跑鞋" {
		t.Errorf("second: %v", keyword)
	}
	want := "" +
		"TYPE             CLICKS / WEEK  COST (USD) / WEEK  CONVERSIONS / WEEK  CAMPAIGN\n" +
		"CAMPAIGN_BUDGET         +1,500          +1,500.50                -0.5  -\n" +
		"KEYWORD                      -                  -                   -  特賣\n" +
		"TEXT_AD                      -                  -                   -  -\n"
	if r := f.run("recommendation", "list", "--dismissed"); r.out != want {
		t.Errorf("got:\n%s\nwant:\n%s", r.out, want)
	}
	f.run("recommendation", "list", "--type", "keyword,TEXT_AD")
	var asked []string
	for _, q := range f.asked() {
		if _, conditions, ok := strings.Cut(q.query, "FROM recommendation"); ok {
			asked = append(asked, conditions)
		}
	}
	if want := []string{" WHERE recommendation.dismissed = FALSE", "", " WHERE recommendation.type IN ('KEYWORD', 'TEXT_AD') AND recommendation.dismissed = FALSE"}; !slices.Equal(asked, want) {
		t.Errorf("asked %q", asked)
	}
}

func TestRecommendationListNeedsBothAnswers(t *testing.T) {
	t.Parallel()
	for _, broken := range []string{"recommendation", "customer"} {
		r := newFake(t, map[string]answer{broken: {403, adsError("authorizationError.USER_PERMISSION_DENIED")}}).run("recommendation", "list", "--json")
		if v := decode(t, r.out); r.code != exitAuth || v["code"] != "AUTH" || v["items"] != nil {
			t.Errorf("%s: exit %d, %q", broken, r.code, r.out)
		}
	}
}

// TestRecommendationDetails: a type that Google adds shows up when the field
// reference is refreshed.
func TestRecommendationDetails(t *testing.T) {
	t.Parallel()
	var listed []string
	for field := range published()["recommendation"].Fields {
		if kind, ok := strings.CutSuffix(strings.TrimPrefix(field, "recommendation."), "_recommendation"); ok {
			listed = append(listed, kind)
		}
	}
	slices.Sort(listed)
	if got := slices.Sorted(slices.Values(recommendationDetails)); !slices.Equal(got, listed) {
		t.Errorf("got  %v\nwant %v", got, listed)
	}
}

const volumeRows = `{"results":[
	{"text":"sandals"},
	{"text":"running shoes","closeVariants":["running shoe"],"%[1]s":{"avgMonthlySearches":"880","competition":"HIGH","lowTopOfPageBidMicros":"240000","highTopOfPageBidMicros":"1450000"}},
	{"text":"跑鞋","%[1]s":{"avgMonthlySearches":"22200","competition":"LOW"}},
	{"text":"clogs","%[1]s":{"avgMonthlySearches":"0"}}]}`

var market1 = map[string]answer{
	"customer":            {body: `{"results":[{"customer":{"currencyCode":"EUR"}}]}`},
	"geo_target_constant": {body: `{"results":[{"geoTargetConstant":{"resourceName":"geoTargetConstants/2158"}}]}`},
	"language_constant":   {body: `{"results":[{"languageConstant":{"resourceName":"languageConstants/1018"}}]}`},
	"ideas":               {body: fmt.Sprintf(volumeRows, "keywordIdeaMetrics")},
	"volumes":             {body: fmt.Sprintf(volumeRows, "keywordMetrics")},
}

func TestKeywordPlanner(t *testing.T) {
	t.Parallel()
	const start = `{"geoTargetConstants":["geoTargetConstants/2158"],`
	for _, c := range []struct {
		args         []string
		method, body string
	}{
		{[]string{"keyword-volumes", "--keyword", "a, b", "--keyword", "跑鞋"}, ":generateKeywordHistoricalMetrics",
			start + `"keywordPlanNetwork":"GOOGLE_SEARCH","keywords":["a, b","跑鞋"],"language":"languageConstants/1018"}`},
		{[]string{"keyword-ideas", "--keyword", "shoes"}, ":generateKeywordIdeas",
			start + `"keywordPlanNetwork":"GOOGLE_SEARCH","keywordSeed":{"keywords":["shoes"]},"language":"languageConstants/1018"}`},
		{[]string{"keyword-ideas", "--url", "https://example.com"}, ":generateKeywordIdeas",
			start + `"keywordPlanNetwork":"GOOGLE_SEARCH","language":"languageConstants/1018","urlSeed":{"url":"https://example.com"}}`},
		{[]string{"keyword-ideas", "--url", "https://example.com", "--keyword", "shoes"}, ":generateKeywordIdeas",
			start + `"keywordAndUrlSeed":{"keywords":["shoes"],"url":"https://example.com"},"keywordPlanNetwork":"GOOGLE_SEARCH","language":"languageConstants/1018"}`},
	} {
		f := newFake(t, market1)
		args := append(c.args, "--country", "TW", "--language", "zh_TW")
		r := f.run(append(args, "--json", "--limit", "3")...)
		v, all := decode(t, r.out), items(t, r)
		if r.code != 0 || v["source"] != "KEYWORD_PLANNER" || v["currency"] != "EUR" || v["total"] != 4.0 || len(all) != 3 {
			t.Fatalf("%v: exit %d, %q, %q", args, r.code, r.out, r.err)
		}
		if k := all[0]; k["keyword"] != "跑鞋" || k["avgMonthlySearches"] != 22200.0 || k["lowTopOfPageBid"] != nil || k["matchType"] != nil || len(k["closeVariants"].([]any)) != 0 {
			t.Errorf("first: %v", k)
		}
		if k := all[1]; k["competition"] != "HIGH" || k["lowTopOfPageBid"] != 0.24 || k["highTopOfPageBid"] != 1.45 || k["closeVariants"].([]any)[0] != "running shoe" {
			t.Errorf("second: %v", k)
		}
		if all[2]["keyword"] != "clogs" {
			t.Errorf("no searches come before no number: %v", all[2])
		}
		sent := f.asked()
		if last := sent[len(sent)-1]; last.path != "/v26/customers/1234567890"+c.method || last.body != c.body || !strings.Contains(r.out, `"request":`+c.body) {
			t.Errorf("unexpected request: %+v", last)
		}
		if sent[0].query != countryQuery("TW") || sent[1].query != languageQuery("zh_TW") {
			t.Errorf("unexpected queries: %q, %q", sent[0].query, sent[1].query)
		}
		want := "SEARCHES A MONTH  COMPETITION  LOW BID (EUR)  HIGH BID (EUR)  KEYWORD\n" +
			"          22,200  LOW                      -               -  跑鞋\n" +
			"             880  HIGH                  0.24            1.45  running shoes\n" +
			"               0  -                        -               -  clogs\n" +
			"               -  -                        -               -  sandals\n"
		if r := f.run(args...); r.out != want {
			t.Errorf("got:\n%s\nwant:\n%s", r.out, want)
		}
	}
}

func TestKeywordsEverywhere(t *testing.T) {
	t.Parallel()
	f := newFake(t, nil)
	f.run("keyword-volumes", "--keyword", "shoes", "--customer-id", "999-999-9999")
	if sent := f.asked(); len(sent) != 2 || sent[1].path != "/v26/customers/9999999999:generateKeywordHistoricalMetrics" || sent[1].body != `{"keywordPlanNetwork":"GOOGLE_SEARCH","keywords":["shoes"]}` {
		t.Errorf("unexpected requests: %+v", sent)
	}
}

func TestUnknownMarket(t *testing.T) {
	t.Parallel()
	refused := answer{403, adsError("authorizationError.USER_PERMISSION_DENIED")}
	for flag, c := range map[string]struct{ resource, value string }{"--country": {"geo_target_constant", "ZZ"}, "--language": {"language_constant", "zz"}} {
		args := []string{"keyword-volumes", "--keyword", "shoes", flag, c.value, "--json"}
		if r := newFake(t, nil).run(args...); r.code != exitUsage || !strings.Contains(r.err, "has the code "+c.value) {
			t.Errorf("%s: exit %d, %q", flag, r.code, r.err)
		}
		if r := newFake(t, map[string]answer{c.resource: refused}).run(args...); r.code != exitAuth {
			t.Errorf("%s refused: exit %d, %q", flag, r.code, r.err)
		}
	}
}

// TestKeywordIdeasWithExplorerAccess: Google refuses its keyword planner, and the
// ideas come from its recommendations.
func TestKeywordIdeasWithExplorerAccess(t *testing.T) {
	t.Parallel()
	explorer := answer{403, adsError(explorerAccessOnly)}
	f := newFake(t, map[string]answer{"ideas": explorer, "volumes": explorer, "recommended": {body: `{"recommendations":[
		{"type":"KEYWORD","keywordRecommendation":{"keyword":{"text":"跑鞋 推薦","matchType":"BROAD"}}},
		{"type":"KEYWORD","keywordRecommendation":{"keyword":{"text":"sneakers","matchType":"BROAD"}}}]}`},
		"geo_target_constant": market1["geo_target_constant"], "language_constant": market1["language_constant"]})
	r := f.run("keyword-ideas", "--url", "https://example.com/shoes", "--keyword", "running shoes", "--keyword", "a, b", "--country", "TW", "--language", "zh_TW", "--json", "--limit", "1")
	v, all := decode(t, r.out), items(t, r)
	if r.code != 0 || v["source"] != "RECOMMENDATIONS" || v["total"] != 2.0 || len(all) != 1 || !strings.Contains(r.err, "Basic access") {
		t.Fatalf("exit %d, %q, %q", r.code, r.out, r.err)
	}
	if k := all[0]; k["keyword"] != "跑鞋 推薦" || k["matchType"] != "BROAD" || k["avgMonthlySearches"] != nil || k["closeVariants"] == nil {
		t.Errorf("unexpected idea: %v", k)
	}
	const body = `{"advertisingChannelType":"SEARCH","countryCodes":["TW"],"languageCodes":["zh_TW"],"recommendationTypes":["KEYWORD"],` +
		`"seedInfo":{"keywordSeeds":["running shoes","a, b"],"urlSeed":"https://example.com/shoes"}}`
	sent := f.asked()
	if last := sent[len(sent)-1]; last.path != "/v26/customers/1234567890/recommendations:generate" || last.body != body || !strings.Contains(r.out, `"request":`+body) {
		t.Errorf("unexpected request: %+v", last)
	}
	want := "MATCH TYPE  KEYWORD\nBROAD       跑鞋 推薦\nBROAD       sneakers\n"
	if r := f.run("keyword-ideas", "--url", "https://example.com"); r.out != want {
		t.Errorf("got:\n%s\nwant:\n%s", r.out, want)
	}
	sent = f.asked()
	if got := sent[len(sent)-1].body; got != `{"advertisingChannelType":"SEARCH","recommendationTypes":["KEYWORD"],"seedInfo":{"urlSeed":"https://example.com"}}` {
		t.Errorf("sent %s", got)
	}
	if r := f.run("keyword-volumes", "--keyword", "shoes", "--json"); r.code != exitAuth || decode(t, r.out)["code"] != "ACCESS_LEVEL" || !strings.Contains(r.err, "Apply for Basic access") {
		t.Errorf("volumes: exit %d, %q", r.code, r.err)
	}
	busy := newFake(t, map[string]answer{"ideas": {429, adsError("quotaError.RESOURCE_EXHAUSTED")}})
	if r := busy.run("keyword-ideas", "--keyword", "shoes", "--json"); r.code != exitRateLimited || len(busy.asked()) != 2 {
		t.Errorf("another refusal: exit %d, %q after %d requests", r.code, r.out, len(busy.asked()))
	}
	refused := newFake(t, map[string]answer{"ideas": explorer, "recommended": {403, adsError("authorizationError.USER_PERMISSION_DENIED")}})
	if r := refused.run("keyword-ideas", "--keyword", "shoes", "--json"); r.code != exitAuth {
		t.Errorf("refused twice: exit %d, %q", r.code, r.out)
	}
}

func TestAccess(t *testing.T) {
	t.Parallel()
	account := func(test string) answer {
		return answer{body: `{"results":[{"customer":{"testAccount":` + test + `}}]}`}
	}
	for want, answers := range map[string]map[string]answer{
		"TEST":              {"customer": {403, adsError(testAccessOnly)}},
		"EXPLORER":          {"customer": account("false"), "volumes": {403, adsError(explorerAccessOnly)}},
		"BASIC_OR_STANDARD": {"customer": account("false")},
		"UNKNOWN":           {"customer": account("true"), "volumes": {403, adsError(explorerAccessOnly)}},
	} {
		f := newFake(t, answers)
		r := f.run("access", "--json")
		if v := decode(t, r.out); r.code != 0 || v["level"] != want || v["detail"] != levels[want] || v["customerId"] != "1234567890" {
			t.Errorf("%s: exit %d, %q, %q", want, r.code, r.out, r.err)
		}
		if r := f.run("access"); r.out != want+": "+levels[want]+"\n" {
			t.Errorf("%s: %q", want, r.out)
		}
	}
	busy := answer{429, adsError("quotaError.RESOURCE_EXHAUSTED")}
	for _, answers := range []map[string]answer{{"customer": busy}, {"volumes": busy}} {
		if r := newFake(t, answers).run("access", "--json"); r.code != exitRateLimited || decode(t, r.out)["code"] != "RATE_LIMITED" {
			t.Errorf("exit %d, %q", r.code, r.out)
		}
	}
}

func TestNothingFound(t *testing.T) {
	t.Parallel()
	f := newFake(t, nil)
	for _, c := range commands {
		r := f.run(append(slices.Clone(c), "--json")...)
		if v := decode(t, r.out); r.code != 0 || v["total"] != 0.0 || len(items(t, r)) != 0 || r.err != "" {
			t.Errorf("%v: exit %d, %q, %q", c, r.code, r.out, r.err)
		}
	}
}

func TestEveryCommandReportsARefusal(t *testing.T) {
	t.Parallel()
	refused := answer{403, adsError("authorizationError.USER_PERMISSION_DENIED")}
	f := newFake(t, map[string]answer{"ideas": refused, "volumes": refused, "customer": refused, "campaign": refused, termView: refused, smartTermView: refused})
	for _, c := range commands {
		if r := f.run(append(slices.Clone(c), "--json")...); r.code != exitAuth || decode(t, r.out)["code"] != "AUTH" {
			t.Errorf("%v: exit %d, %q", c, r.code, r.out)
		}
	}
}

func TestInterruption(t *testing.T) {
	t.Parallel()
	release, asked := make(chan struct{}), make(chan struct{}, 2)
	defer close(release)
	f := newStalled(t, release, asked)
	for sig, want := range map[os.Signal]int{os.Interrupt: 130, syscall.SIGTERM: 143} {
		cmd := exec.CommandContext(t.Context(), bin, "report")
		cmd.Env = append(os.Environ(), "GOOGLEADS_CLI_TEST_ENDPOINT="+f, "GOOGLE_ADS_CUSTOMER_ID=1234567890", "GOCOVERDIR="+coverDir)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		<-asked
		if err := cmd.Process.Signal(sig); err != nil {
			t.Fatal(err)
		}
		_ = cmd.Wait()
		if got := cmd.ProcessState.ExitCode(); got != want {
			t.Errorf("%v: exit %d, want %d", sig, got, want)
		}
	}
}

// TestBuiltInQueriesMatchTheReference: every field that a command selects is
// one that Google lists for the resource (make fields refreshes the list).
func TestBuiltInQueriesMatchTheReference(t *testing.T) {
	t.Parallel()
	period := dateRange{During: "TODAY"}
	queries := append(termQueries(period), campaignQuery([]string{"enabled"}), scoreQuery, recommendationQuery("KEYWORD", false),
		countryQuery("US"), languageQuery("en"), currencyQuery, testAccountQuery, namedQuery("x"))
	for mask := 1; mask < 1<<len(dimensions); mask++ {
		var by []string
		for i, d := range dimensions {
			if mask&(1<<i) != 0 {
				by = append(by, d)
			}
		}
		queries = append(queries, reportQuery(by, period))
	}
	for _, q := range queries {
		if unknown := unknownFields(t, q); len(unknown) > 0 {
			t.Errorf("Google lists no %v for: %s", unknown, q)
		}
	}
	if len(unknownFields(t, "SELECT campaign.nope, metrics.conversions FROM smart_campaign_search_term_view")) != 2 {
		t.Error("the check finds nothing wrong with a wrong query")
	}
}

func TestNumbersForPeople(t *testing.T) {
	t.Parallel()
	for want, got := range map[string]string{
		"0.00": grouped(0, 2), "999": grouped(999, 0), "1,000": grouped(999.6, 0), "1,234,567.89": grouped(1234567.891, 2),
		"-1,234.50": grouped(-1234.5, 2), "0": grouped(-0.1, 0),
	} {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestDescribe(t *testing.T) {
	t.Parallel()
	r := call{}.run(t, "describe")
	d := decode(t, r.out)
	for _, key := range []string{"name", "version", "summary", "exitCodes", "errorCodes", "flags", "commands"} {
		if d[key] == nil {
			t.Errorf("no %s", key)
		}
	}
	codes := d["exitCodes"].(map[string]any)
	if r.code != 0 || codes["partial"] != 3.0 || codes["auth"] != 5.0 || codes["rateLimited"] != 6.0 {
		t.Errorf("exit %d, codes %v", r.code, codes)
	}
	seen := map[string][]string{}
	var walk func(prefix string, all []any)
	walk = func(prefix string, all []any) {
		for _, c := range all {
			c := c.(map[string]any)
			for _, key := range []string{"name", "summary", "usage", "mutates", "args", "flags", "examples", "commands"} {
				if c[key] == nil {
					t.Errorf("%v has no %s", c["name"], key)
				}
			}
			path := strings.TrimSpace(prefix + " " + c["name"].(string))
			if c["mutates"] != (path == "campaign create") || len(c["examples"].([]any)) == 0 {
				t.Errorf("%s: mutates %v, examples %v", path, c["mutates"], c["examples"])
			}
			for _, f := range c["flags"].([]any) {
				f := f.(map[string]any)
				seen[path] = append(seen[path], f["name"].(string))
				if f["name"] == "limit" && (f["type"] != "integer" || f["default"] != "50") {
					t.Errorf("%s: %v", path, f)
				}
				if f["name"] == "keyword" && f["default"] != nil {
					t.Errorf("%s: %v", path, f)
				}
			}
			slices.Sort(seen[path])
			walk(path, c["commands"].([]any))
		}
	}
	walk("", d["commands"].([]any))
	common := []string{"customer-id", "help", "impersonate", "json", "limit", "login-customer-id", "timeout"}
	for path, own := range map[string][]string{
		"campaign list": {"status"}, "report": {"by", "during", "since", "until"}, "search-terms": {"during", "since", "until"}, "query": nil,
		"recommendation list": {"dismissed", "type"}, "keyword-ideas": {"country", "keyword", "language", "url"},
		"keyword-volumes": {"country", "keyword", "language"},
	} {
		want := append(slices.Clone(common), own...)
		slices.Sort(want)
		if !slices.Equal(seen[path], want) {
			t.Errorf("%s: flags %v, want %v", path, seen[path], want)
		}
	}
}
