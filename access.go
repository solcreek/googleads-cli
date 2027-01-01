package main

import (
	"errors"
	"fmt"

	"github.com/solcreek/terraform-provider-googleads/googleads"
	"github.com/spf13/cobra"
)

// The codes with which Google refuses a request that the access level of the
// Google Cloud project does not cover. The second one names developer tokens,
// which are gone, and now stands for Explorer access.
const (
	testAccessOnly     = "authorizationError.CLOUD_PROJECT_NOT_APPROVED_FOR_PRODUCTION"
	explorerAccessOnly = "authorizationError.DEVELOPER_TOKEN_NOT_APPROVED"
)

func refusedWith(err error, code string) bool {
	var api *googleads.APIError
	return errors.As(err, &api) && about(api, code)
}

const testAccountQuery = "SELECT customer.test_account FROM customer"

var levels = map[string]string{
	"TEST":              "test accounts only; apply for Explorer access",
	"EXPLORER":          "every account, without keyword volumes, and 2,880 operations a day",
	"BASIC_OR_STANDARD": "every account and method; Google does not tell which of the two it is",
	"UNKNOWN":           "a test account answers at every level; ask with an account that is not one",
}

func newAccess() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "access",
		Short: "Tell the API access level of the Google Cloud project",
		Long: "Tell the API access level of the Google Cloud project that owns the credentials.\n" +
			"Google has no method for it, so this asks for two things that the lower levels do\n" +
			"not cover, and reads the refusals. Basic and Standard access answer alike.",
		Example: "  " + name + " access\n  " + name + " access --json",
		Args:    usageArgs(cobra.NoArgs),
	}
	acct := accountFlags(cmd)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return acct.with(func(s session) error {
			level, err := s.accessLevel()
			if err != nil {
				return err
			}
			if asJSON {
				return printJSON(struct {
					CustomerID string `json:"customerId"`
					Level      string `json:"level"`
					Detail     string `json:"detail"`
				}{s.customer, level, levels[level]})
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n", level, levels[level])
			return err
		})
	}
	return cmd
}

func (s session) accessLevel() (string, error) {
	rows, err := s.search(testAccountQuery)
	switch {
	case refusedWith(err, testAccessOnly):
		return "TEST", nil
	case err != nil:
		return "", err
	}
	for _, r := range rows {
		if r.Value("customer.test_account") == true {
			return "UNKNOWN", nil
		}
	}
	_, err = s.client.GenerateKeywordHistoricalMetrics(s.ctx, s.customer, googleads.Object{"keywords": []string{"shoes"}})
	switch {
	case refusedWith(err, explorerAccessOnly):
		return "EXPLORER", nil
	case err != nil:
		return "", s.cause(err)
	}
	return "BASIC_OR_STANDARD", nil
}
