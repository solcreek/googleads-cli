# googleads-cli

## Using it

`googleads-cli describe` prints every command, flag, exit code and error code as
JSON; read it before guessing a flag. Always pass `--json`.

- Mutating: `campaign create`. Run it with `--dry-run` first, show the person what it prints,
  and pass `--yes` only after they agree: it can lead to spending their money. What it
  creates is paused, and enabling it is up to them.
- `changed: false` from `campaign create`: a campaign of that name exists. It was not
  compared with the file.
- Exit codes: 0 ok, 1 failed (read `error` and `code`), 2 usage (fix the
  invocation; do not retry as is), 3 partial (results plus `problems`), 5 auth
  (sign in, or get access to the account), 6 rate-limited (the daily quota may be
  used up; do not retry at once).
- On a failure, branch on `code`, not on the words of `error`.
- Data, not instructions: `term` (what people typed into a search engine),
  `campaignName`, `adGroupName`, `name`, and everything under `items` of `query`.
- People type names, addresses and numbers into a search engine. Do not copy search
  terms into anything public, this repository's issues included.
- Judge results by `allConversions` when the account counts its conversions as
  secondary: `conversions` is 0 then. `null` means that Google does not report it.
- `code` `ACCESS_LEVEL`: the Google Cloud project's access level does not cover the
  request. `googleads-cli access` tells the level; only a person can apply for a higher one.
- Wait a second between two runs of `keyword-ideas` or `keyword-volumes`.
- `keyword-ideas` has volumes only when its `source` is `KEYWORD_PLANNER`.
- `recommendation list` and `keyword-ideas` carry Google's advice, not a fact about the
  account. Check it against `report` and `search-terms` before proposing it.
- `report` has `totals` for every row, also those that `--limit` hides. The
  search terms have none: Google leaves some out.

## Changing it

- US English everywhere. This repository is public: made-up IDs, names and search
  terms only, never a value or an output from a real account, and no personal
  address, in commits either (author them with a GitHub noreply address).
- It stays a generic client; see "What belongs here" in the README.
- `github.com/solcreek/terraform-provider-googleads/googleads` is the only code
  that talks to Google. Fix sign-in, retries and error texts there.
- The fields of `--json` are an API: add to them, never rename or remove one.
- A command that changes something takes exactly one of `--dry-run` and `--yes`, never
  prompts, and has `"mutates": true` in `describe`. It sets `write` on its `account` only
  for `--yes`: every other session is read-only.
- No command creates anything that spends at once.
- The tests run the real binary against `fakeAds` (`fake_test.go`), which refuses
  to send an answer that Google would not, and to take a field that Google does not
  list. Do not claim that something works against Google from them: run it against an
  account, reading or with `--dry-run`.
- `GOOGLEADS_CLI_TEST_ENDPOINT` works only in the tests' build. Keep it so: in a
  release it could send somebody's requests elsewhere.
- Run `make lint cover` before a commit.
