package main

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
)

// fakeAds answers a query by the resource in its FROM clause, or by that and the
// country it asks for ("geo_target_constant US"), and the methods in methods by
// their name there. It refuses to answer a query with something that
// Google would not send (testdata/fields.json).
type fakeAds struct {
	t       *testing.T
	answers map[string]answer
	url     string

	mu       sync.Mutex
	requests []request
}

type answer struct {
	status int // 0: 200
	body   string
}

// stalled is the status of an answer that never comes.
const stalled = -1

type request struct {
	path, login, agent, query, body string
}

var methods = map[string]string{
	"/recommendations:generate":         "recommended",
	":generateKeywordIdeas":             "ideas",
	":generateKeywordHistoricalMetrics": "volumes",
	"/googleAds:mutate":                 "mutate",
}

var customerPath = regexp.MustCompile(`^/v[0-9]+/customers/[0-9]+`)

var countryCode = regexp.MustCompile(`country_code = '([A-Z]+)'`)

var queryPattern = regexp.MustCompile(`(?is)^SELECT (.+?) FROM (\w+)(.*)$`)

func newFake(t *testing.T, answers map[string]answer) *fakeAds {
	t.Helper()
	f := &fakeAds{t: t, answers: answers}
	for from, a := range answers {
		if a.status == 0 && !slices.Contains(slices.Collect(maps.Values(methods)), from) {
			from, _, _ = strings.Cut(from, " ")
			checkAnswer(t, from, a.body)
		}
	}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	f.url = srv.URL
	return f
}

func (f *fakeAds) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var in struct{ Query string }
	b, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(b, &in)
	f.mu.Lock()
	f.requests = append(f.requests, request{r.URL.Path, r.Header.Get("login-customer-id"), r.Header.Get("User-Agent"), in.Query, string(b)})
	f.mu.Unlock()
	method := customerPath.ReplaceAllString(r.URL.Path, "")
	a, ok := f.answers[methods[method]]
	if methods[method] == "" {
		m := queryPattern.FindStringSubmatch(in.Query)
		if m == nil {
			f.t.Errorf("not a query: %q", in.Query)
			return
		}
		a, ok = f.answers[m[2]]
		if code := countryCode.FindStringSubmatch(in.Query); code != nil && !ok {
			a, ok = f.answers[m[2]+" "+code[1]]
		}
	}
	if methods[method] == "mutate" {
		if made := f.mutate(b); !ok {
			a, ok = answer{body: made}, true
		}
	}
	if !ok {
		a = answer{body: `{}`}
	}
	if a.status == stalled {
		<-r.Context().Done()
		return
	}
	if a.status != 0 {
		w.WriteHeader(a.status)
	}
	_, _ = io.WriteString(w, a.body)
}

func (f *fakeAds) asked() []request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.requests)
}

var temporaryName = regexp.MustCompile(`^customers/[0-9]+/[A-Za-z]+/-[0-9]+$`)

// mutate answers as Google does: nothing for a check alone, or else the name of
// each new object. It fails the test when an object has a field that Google does
// not list, or refers to one that the request has not created yet.
func (f *fakeAds) mutate(body []byte) string {
	var in struct {
		MutateOperations []map[string]struct{ Create map[string]any }
		ValidateOnly     bool
	}
	if err := json.Unmarshal(body, &in); err != nil {
		f.t.Error(err)
	}
	ids := map[string]string{} // of the new objects, by their temporary names
	var names []string
	for i, operation := range in.MutateOperations {
		for kind, o := range operation {
			kind = strings.TrimSuffix(kind, "Operation")
			object, _ := json.Marshal(map[string]any{"results": []any{map[string]any{kind: o.Create}}})
			checkAnswer(f.t, snake(kind), string(object))
			for field, v := range o.Create {
				if s, _ := v.(string); field != "resourceName" && temporaryName.MatchString(s) && ids[s] == "" {
					f.t.Errorf("operation %d refers to %s before it exists", i, s)
				}
			}
			id := fmt.Sprint(100 + i)
			if own, _ := o.Create["resourceName"].(string); own != "" {
				if ids[own] != "" {
					f.t.Errorf("operation %d takes the name %s again", i, own)
				}
				ids[own] = id
			}
			of := func(field string) string { s, _ := o.Create[field].(string); return ids[s] }
			name := map[string]string{
				"campaignBudget": "campaignBudgets/" + id, "campaign": "campaigns/" + id, "asset": "assets/" + id, "adGroup": "adGroups/" + id,
				"campaignCriterion": "campaignCriteria/" + of("campaign") + "~" + id,
				"campaignAsset":     fmt.Sprintf("campaignAssets/%s~%s~%v", of("campaign"), of("asset"), o.Create["fieldType"]),
				"adGroupCriterion":  "adGroupCriteria/" + of("adGroup") + "~" + id,
				"adGroupAd":         "adGroupAds/" + of("adGroup") + "~" + id,
			}[kind]
			if name == "" {
				f.t.Errorf("operation %d: no name for a new %s", i, kind)
			}
			names = append(names, fmt.Sprintf(`{"%sResult":{"resourceName":"customers/1234567890/%s"}}`, kind, name))
		}
	}
	if in.ValidateOnly {
		return `{}`
	}
	return `{"mutateOperationResponses":[` + strings.Join(names, ",") + `]}`
}

func adsError(code string) string {
	group, name, _ := strings.Cut(code, ".")
	return `{"error":{"code":400,"message":"Request contains an invalid argument.","status":"INVALID_ARGUMENT","details":[{` +
		`"requestId":"abc","errors":[{"errorCode":{"` + group + `":"` + name + `"},"message":"It failed."}]}]}}`
}

type resource struct {
	Fields     map[string]string // the type of each, such as INT64
	Attributed []string
}

var published = sync.OnceValue(func() map[string]resource {
	var all struct{ Resources map[string]resource }
	b, err := os.ReadFile("testdata/fields.json")
	if err == nil {
		err = json.Unmarshal(b, &all)
	}
	if err != nil {
		panic(err)
	}
	return all.Resources
})

// fieldType is the type of a field that a query can select from a resource, or
// "" when Google lists none.
func fieldType(t *testing.T, from, field string) string {
	t.Helper()
	r, ok := published()[from]
	if !ok {
		t.Fatalf("testdata/fields.json has no %s: add it to scripts/update-fields.sh", from)
	}
	if kind := r.Fields[field]; kind != "" {
		return kind
	}
	if owner, _, _ := strings.Cut(field, "."); slices.Contains(r.Attributed, owner) {
		return published()[owner].Fields[field]
	}
	return ""
}

func unknownFields(t *testing.T, query string) (unknown []string) {
	t.Helper()
	m := queryPattern.FindStringSubmatch(query)
	if m == nil {
		t.Fatalf("not a query: %q", query)
	}
	for _, field := range regexp.MustCompile(`\b[a-z_]+(?:\.[a-z_]+)+\b`).FindAllString(m[1]+m[3], -1) {
		if fieldType(t, m[2], field) == "" {
			unknown = append(unknown, field)
		}
	}
	return unknown
}

// checkAnswer fails the test when an answer holds a field that Google does not
// list, or writes one in another way than Google does.
func checkAnswer(t *testing.T, from, body string) {
	t.Helper()
	for _, wrong := range wrongValues(t, from, body) {
		t.Errorf("made-up answer for %s: %s", from, wrong)
	}
}

func wrongValues(t *testing.T, from, body string) (wrong []string) {
	t.Helper()
	var in struct{ Results []map[string]any }
	if err := json.Unmarshal([]byte(body), &in); err != nil {
		return []string{err.Error()}
	}
	var walk func(path string, v any)
	walk = func(path string, v any) {
		if object, ok := v.(map[string]any); ok {
			// The reference does not list what is inside a message.
			if path != "" && strings.Contains(path, ".") && fieldType(t, from, path) == "MESSAGE" {
				return
			}
			for k, inner := range object {
				walk(strings.TrimPrefix(path+"."+snake(k), "."), inner)
			}
			return
		}
		kind := fieldType(t, from, path)
		ok := kind != ""
		if list, is := v.([]any); is {
			ok = ok && len(list) > 0
			v = list[0]
		}
		switch v.(type) {
		case float64:
			ok = ok && (kind == "DOUBLE" || kind == "INT32" || kind == "FLOAT")
		case bool:
			ok = ok && kind == "BOOLEAN"
		case string: // INT64 too
			ok = ok && kind != "DOUBLE" && kind != "INT32" && kind != "FLOAT" && kind != "BOOLEAN"
		}
		if !ok {
			wrong = append(wrong, fmt.Sprintf("%s is %q, got %T", path, kind, v))
		}
	}
	for _, row := range in.Results {
		walk("", row)
	}
	return wrong
}

func snake(camel string) string {
	return strings.ToLower(regexp.MustCompile(`[A-Z]`).ReplaceAllString(camel, "_$0"))
}

func TestMadeUpAnswersAreChecked(t *testing.T) {
	t.Parallel()
	for body, want := range map[string]int{
		`{"results":[{"campaign":{"id":"1","name":"x"},"customer":{"currencyCode":"USD"},"metrics":{"clicks":"1","ctr":0.5}}]}`: 0,
		`{"results":[{"campaign":{"id":1}}]}`:           1,
		`{"results":[{"campaign":{"title":"x"}}]}`:      1,
		`{"results":[{"metrics":{"conversions":"1"}}]}`: 1,
		`{"results":[{"adGroup":{"id":"1"}}]}`:          1,
	} {
		if wrong := wrongValues(t, "campaign", body); len(wrong) != want {
			t.Errorf("%s: %v", body, wrong)
		}
	}
}

// newStalled says on asked that a request came, and answers none until release
// is closed.
func newStalled(t *testing.T, release, asked chan struct{}) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		asked <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}
