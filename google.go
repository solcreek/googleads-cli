package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/solcreek/terraform-provider-googleads/googleads"
	"github.com/spf13/cobra"
)

// testBuild is set by -ldflags in the tests' build only. It lets the environment
// name a server to ask in place of Google, without credentials.
var testBuild = ""

var (
	customerPattern = regexp.MustCompile(`^([0-9]{10}|[0-9]{3}-[0-9]{3}-[0-9]{4})$`)
	accountPattern  = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9.-]+$`)
)

// account holds the flags of every command that asks Google.
type account struct {
	customerID, loginCustomerID, impersonate string
	timeout                                  wholeNumber
	write                                    bool // set by a command that is about to change something
}

func accountFlags(cmd *cobra.Command) *account {
	a := &account{timeout: wholeNumber{n: 60}}
	f := cmd.Flags()
	f.StringVar(&a.customerID, "customer-id", "", "`ID` of the account; or GOOGLE_ADS_CUSTOMER_ID")
	f.StringVar(&a.loginCustomerID, "login-customer-id", "", "`ID` of the manager account that gives access to it; or\nGOOGLE_ADS_LOGIN_CUSTOMER_ID")
	f.StringVar(&a.impersonate, "impersonate", "", "`EMAIL` of a service account to act as, without a key; or\nGOOGLE_ADS_IMPERSONATE_SERVICE_ACCOUNT")
	f.Var(&a.timeout, "timeout", "give up after `N` seconds, retries included; 0: never")
	return a
}

// session is one account of Google Ads, for the length of a command.
type session struct {
	ctx      context.Context
	client   *googleads.Client
	customer string
}

// with runs fn against the account that the flags and the environment name.
func (a *account) with(fn func(session) error) error {
	customer, err := customerID("--customer-id", a.customerID, "GOOGLE_ADS_CUSTOMER_ID")
	if err != nil {
		return err
	}
	if customer == "" {
		return usageError{errors.New("no account: pass --customer-id, or set GOOGLE_ADS_CUSTOMER_ID")}
	}
	login, err := customerID("--login-customer-id", a.loginCustomerID, "GOOGLE_ADS_LOGIN_CUSTOMER_ID")
	if err != nil {
		return err
	}
	auth := googleads.AuthConfig{ImpersonateServiceAccount: a.impersonate}
	// The flag takes the place of every credential in the environment, so that a
	// leftover variable does not conflict with it.
	if a.impersonate == "" {
		auth = googleads.AuthConfig{
			CredentialsFile:           os.Getenv("GOOGLE_ADS_JSON_KEY_FILE_PATH"),
			ImpersonateServiceAccount: os.Getenv("GOOGLE_ADS_IMPERSONATE_SERVICE_ACCOUNT"),
			AccessToken:               os.Getenv("GOOGLE_ADS_ACCESS_TOKEN"),
			ClientID:                  os.Getenv("GOOGLE_ADS_CLIENT_ID"),
			ClientSecret:              os.Getenv("GOOGLE_ADS_CLIENT_SECRET"),
			RefreshToken:              os.Getenv("GOOGLE_ADS_REFRESH_TOKEN"),
		}
	}
	if auth.ImpersonateServiceAccount != "" && !accountPattern.MatchString(auth.ImpersonateServiceAccount) {
		return usageError{fmt.Errorf("%q is not the email address of a service account", auth.ImpersonateServiceAccount)}
	}
	if err := auth.Validate(); err != nil {
		return usageError{err}
	}

	ctx, cancel := context.WithCancel(context.Background())
	if a.timeout.n > 0 {
		late := fmt.Errorf("no answer from Google Ads within %d s; --timeout raises the limit", a.timeout.n)
		ctx, cancel = context.WithTimeoutCause(ctx, time.Duration(a.timeout.n)*time.Second, timeoutError{late})
	}
	defer cancel()
	cfg := googleads.Config{Auth: auth, CustomerID: customer, LoginCustomerID: login, ReadOnly: !a.write, UserAgent: name + "/" + version}
	var client *googleads.Client
	if endpoint := os.Getenv("GOOGLEADS_CLI_TEST_ENDPOINT"); testBuild != "" && endpoint != "" {
		client, err = googleads.NewForTesting(ctx, cfg, endpoint)
	} else {
		client, err = googleads.New(ctx, cfg)
	}
	if err != nil {
		return err
	}
	slow := time.AfterFunc(5*time.Second, func() { fmt.Fprintln(os.Stderr, name+": waiting for Google Ads") })
	defer slow.Stop()
	return fn(session{ctx, client, customer})
}

func customerID(flag, value, env string) (string, error) {
	from := flag
	if value == "" {
		value, from = os.Getenv(env), env
	}
	if value != "" && !customerPattern.MatchString(value) {
		return "", usageError{fmt.Errorf("%s takes the ID of a Google Ads account, such as 123-456-7890, got %q", from, value)}
	}
	return strings.ReplaceAll(value, "-", ""), nil
}

func (s session) search(query string) ([]googleads.Row, error) {
	rows, err := s.client.Search(s.ctx, s.customer, query)
	return rows, s.cause(err)
}

// cause is err, or why the command gave up waiting.
func (s session) cause(err error) error {
	if err != nil && s.ctx.Err() != nil {
		return context.Cause(s.ctx)
	}
	return err
}

type timeoutError struct{ error }

// failure is what --json prints for an error.
type failure struct {
	Error     string `json:"error"`
	Usage     bool   `json:"usage"`
	Code      string `json:"code"`
	RequestID string `json:"requestId,omitempty"`
}

// errorCodes maps every kind of failure to its exit code.
var errorCodes = map[string]int{
	"USAGE":            exitUsage,
	"AUTH":             exitAuth,
	"ACCESS_LEVEL":     exitAuth,
	"RATE_LIMITED":     exitRateLimited,
	"INVALID_QUERY":    exitFailed,
	"NETWORK":          exitFailed,
	"TIMEOUT":          exitFailed,
	"GOOGLE_ADS_ERROR": exitFailed,
	"INVALID_FILE":     exitFailed,
	"FAILED":           exitFailed,
}

func explain(err error) failure {
	f := failure{Error: err.Error(), Code: "FAILED"}
	var api *googleads.APIError
	var op *net.OpError
	switch {
	case errors.As(err, new(usageError)):
		f.Code, f.Usage = "USAGE", true
	case errors.As(err, new(timeoutError)):
		f.Code = "TIMEOUT"
	case errors.As(err, new(planError)):
		f.Code = "INVALID_FILE"
	case errors.As(err, &api):
		f.RequestID = api.RequestID
		f.Code = "GOOGLE_ADS_ERROR"
		switch {
		case api.HTTPStatus == http.StatusTooManyRequests || about(api, "quotaError"):
			f.Code = "RATE_LIMITED"
		case about(api, testAccessOnly, explorerAccessOnly):
			f.Code = "ACCESS_LEVEL"
		case api.HTTPStatus == http.StatusUnauthorized || api.HTTPStatus == http.StatusForbidden ||
			about(api, "authenticationError", "authorizationError"):
			f.Code = "AUTH"
		case about(api, "queryError"):
			f.Code = "INVALID_QUERY"
		}
	case errors.As(err, &op):
		f.Code = "NETWORK"
	case errors.As(err, new(*googleads.AuthError)):
		f.Code = "AUTH"
	}
	return f
}

// about reports whether Google names one of the errors, or an error of one of the
// groups, such as queryError in queryError.UNRECOGNIZED_FIELD.
func about(e *googleads.APIError, errors ...string) bool {
	for _, d := range e.Details {
		for _, want := range errors {
			if d.Code == want || strings.HasPrefix(d.Code, want+".") {
				return true
			}
		}
	}
	return false
}
