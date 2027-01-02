# googleads-cli

Reads Google Ads accounts from a shell or an AI agent: campaigns, performance,
search terms and any GAQL query, with `--json` on every command and a `describe`
command that prints the whole surface as JSON. It can also create a Search campaign
from a file, always paused. Nothing else in it changes an account.

An independent project, not affiliated with, endorsed by, or supported by Google.

## Install

```sh
go install github.com/solcreek/googleads-cli@latest   # needs Go 1.26 or later
```

## Sign in

There is no developer token: since September 2026, access belongs to the Google
Cloud project of the credentials. That project needs the Google Ads API enabled,
and the user or service account needs access to the Google Ads account (Admin >
Access and security; read-only is enough, except for `campaign create`, which takes
Standard access).

```sh
gcloud auth application-default login
export GOOGLE_ADS_CUSTOMER_ID=123-456-7890
export GOOGLE_ADS_IMPERSONATE_SERVICE_ACCOUNT=ads-read@my-project.iam.gserviceaccount.com
```

Impersonation needs no key: your own credentials need the role Service Account
Token Creator on the service account. `googleads-cli --help` lists the other ways
to sign in. The variables are those of the
[OpenTofu and Terraform provider](https://github.com/solcreek/terraform-provider-googleads).

## Use

```sh
googleads-cli campaign list
googleads-cli report --by network --during LAST_7_DAYS
googleads-cli report --by campaign,date --since 2026-01-01 --until 2026-01-31 --limit 0 --json
googleads-cli search-terms --limit 20
googleads-cli recommendation list
googleads-cli keyword-ideas --url https://example.com --country US --language en
googleads-cli keyword-volumes --keyword "running shoes" --keyword sneakers --country US
googleads-cli access
googleads-cli campaign create shoes.json --dry-run
googleads-cli query "SELECT campaign.id, campaign.name FROM campaign"
googleads-cli query - --json < query.gaql
```

- Dates are in the time zone of the account, which `--json` names as `timeZone`.
- `conversions` counts the conversion actions that bidding aims for.
  `allConversions` counts every action, secondary ones included.
- Money is in units of the account's currency. `query` alone prints Google's rows
  as they are, in millionths.
- `--json` names the queries that were sent, as a start for your own.
- Search terms of Smart campaigns come without conversions, which are then `null`
  and not 0.
- `recommendation list` has Google's own advice and estimates, in whole weeks. Google
  often advises to spend more; nothing here applies any of it.
- Keyword volumes are Google's, rounded, and it merges keywords that it takes for the
  same. Bids are what reached the top of the page, not what you would pay.

### Create a campaign

`googleads-cli campaign create --help` prints a whole file to start from. A file holds one
Search campaign: its budget, countries, keywords, sitelinks, ad groups and ads.

```sh
googleads-cli campaign create shoes.json --dry-run   # Google checks all of it, and creates nothing
googleads-cli campaign create shoes.json --yes       # creates it, paused
```

- Google makes the whole campaign or nothing, in one request.
- It is always created paused, and no command here enables it: a person does, in Google Ads.
- `--dry-run` sends the same campaign to Google, which also checks most of its policies on
  the texts. Google reviews the ads again once they exist.
- A mistake is named by its place in the file, such as `adGroups[0].ads[0]`.
- When a campaign of the same name exists, nothing is created (`"changed": false`), so a run
  can be repeated after a timeout. The file is not compared with that campaign, and a later
  change to the file does not reach it.
- Ads show only to people who are in the countries, and not on the Display Network. Google's
  own default is wider.

### Access levels

| Level | Operations a day | What works |
| --- | --- | --- |
| Test | 15,000 | test accounts only |
| Explorer | 2,880 | everything but `keyword-volumes`; `keyword-ideas` comes without volumes |
| Basic | 15,000 | everything |
| Standard | unlimited | everything |

`googleads-cli access` tells the level, from which requests Google refuses. Basic and
Standard access answer alike, so it cannot tell those two apart.

A query costs one operation however many rows it returns; `search-terms` sends three and
`recommendation list` two. Google takes one request a second from `keyword-ideas` and
`keyword-volumes`, for each account.

[AGENTS.md](AGENTS.md) is the context to give an agent.

## What belongs here

googleads-cli is a generic client of Google's public API. It assumes nothing about
an account: no names, budgets or targets. It returns Google's numbers, and sums
and ratios of them, never a judgement. What to do about them is the caller's.

## Develop

```sh
make build    # ./googleads-cli
make test     # the tests: they run the binary against a stand-in for Google
make cover    # the same, and how much of the code they cover (CI asks for 95%)
make lint
make fields   # refresh testdata/fields.json from Google's field reference
```

`testdata/fields.json` holds the fields and types that Google publishes. The tests
check every built-in query and every made-up answer against it. To move to another
version of the API, update the client
(`github.com/solcreek/terraform-provider-googleads/googleads`) and the version in
the `Makefile`, and run `make fields`.

## License

[MIT](LICENSE)
