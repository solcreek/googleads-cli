// Command googleads-cli reads Google Ads accounts, and creates campaigns in them.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const name = "googleads-cli"

var version = "0.3.0" // set by -ldflags "-X main.version=..." at release

// Every exit code, in help and in `describe`. Add to it; never reuse one.
// 4 is busy in our other tools, and nothing here takes a lock.
const (
	exitOK          = 0
	exitFailed      = 1
	exitUsage       = 2
	exitPartial     = 3
	exitAuth        = 5
	exitRateLimited = 6
)

const exitHelp = "Exit codes: 0 ok, 1 failed, 2 usage, 3 partial, 5 auth, 6 rate-limited"

// usageError marks a mistake in the invocation: exit 2, a short message.
type usageError struct{ error }

// partialError carries a result that is already printed: exit 3.
type partialError struct{ error }

var asJSON bool

func newRoot() *cobra.Command {
	root := &cobra.Command{
		Use:   name,
		Short: "Read Google Ads accounts, and create paused campaigns",
		Long: "Read Google Ads accounts: campaigns, performance, search terms and any GAQL query.\n\n" +
			"Only campaign create changes anything, and what it creates is paused.\n\n" +
			"Signing in uses Application Default Credentials\n" +
			"(gcloud auth application-default login), acting as the service account\n" +
			"that --impersonate names, if any, or one of these instead:\n\n" +
			"  GOOGLE_ADS_ACCESS_TOKEN           an access token\n" +
			"  GOOGLE_ADS_JSON_KEY_FILE_PATH     the path of a service account key\n" +
			"  GOOGLE_ADS_CLIENT_ID, GOOGLE_ADS_CLIENT_SECRET and GOOGLE_ADS_REFRESH_TOKEN",
		Example: "  " + name + " campaign list --customer-id 123-456-7890\n" +
			"  " + name + " report --by campaign,date --during LAST_7_DAYS --json",
		Version: version,
		// cobra prints the whole usage on every error, and exits 1 for a bad
		// flag; main prints a short message and exits 2 instead.
		SilenceUsage:  true,
		SilenceErrors: true,
		// Without a RunE, cobra answers an unknown subcommand with help and
		// exit 0.
		Args: usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	root.SetVersionTemplate(name + " {{.Version}}\n")
	// Our own --version, so cobra adds no -v: elsewhere -v means verbose.
	root.Flags().Bool("version", false, "print the version")
	root.PersistentFlags().BoolVar(&asJSON, "json", false, "print one JSON document on stdout")
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return usageError{err} })
	root.SetHelpTemplate(root.HelpTemplate() + "\n" + exitHelp + "\nRun '" + name + " describe' for every command as JSON.\n")

	root.AddCommand(newCampaign(), newReport(), newSearchTerms(), newRecommendation(), newKeywordIdeas(), newKeywordVolumes(), newAccess(), newQuery(), &cobra.Command{
		Use:     "describe",
		Short:   "Print every command, flag and exit code as JSON",
		Example: "  " + name + " describe",
		Args:    usageArgs(cobra.NoArgs),
		RunE:    func(*cobra.Command, []string) error { return printJSON(describe(root)) },
	})
	return root
}

// page is the part of a list that is printed.
type page[T any] struct {
	Items     []T  `json:"items"`
	Total     int  `json:"total"`
	Shown     int  `json:"shown"`
	Truncated bool `json:"truncated"`
}

// capped cuts a list to limit (0: all) and says so on stderr, so a pipe sees
// only results.
func capped[T any](all []T, limit int) page[T] {
	items := all
	if limit > 0 && limit < len(all) {
		items = all[:limit]
		fmt.Fprintf(os.Stderr, "%d of %d shown; --limit 0 for all\n", len(items), len(all))
	}
	if items == nil {
		items = []T{}
	}
	return page[T]{items, len(all), len(items), len(items) < len(all)}
}

// printable makes text from the network safe for a terminal.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '?'
		}
		return r
	}, s)
}

// wholeNumber is a flag that takes base-10 digits only: pflag's own Uint would
// read 010 as octal and take 0x3 and 1_0.
type wholeNumber struct{ n int }

func (w *wholeNumber) String() string { return strconv.Itoa(w.n) }
func (w *wholeNumber) Type() string   { return "uint" }
func (w *wholeNumber) Set(s string) error {
	if s == "" || strings.Trim(s, "0123456789") != "" {
		return fmt.Errorf("takes a whole number, got %q", s)
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return fmt.Errorf("%q is too large", s)
	}
	w.n = n
	return nil
}

// choices is a flag that takes one or more of a fixed set of words, separated
// by commas.
type choices struct {
	allowed []string
	values  []string
	one     bool
}

func (c *choices) String() string { return strings.Join(c.values, ",") }
func (c *choices) Type() string   { return "string" }
func (c *choices) Set(s string) error {
	values := strings.Split(s, ",")
	if c.one {
		values = []string{s}
	}
	for i, v := range values {
		at := slices.IndexFunc(c.allowed, func(a string) bool { return strings.EqualFold(a, v) })
		if at < 0 {
			return fmt.Errorf("takes %s, got %q", strings.Join(c.allowed, ", "), v)
		}
		if values[i] = c.allowed[at]; slices.Contains(values[:i], values[i]) {
			return fmt.Errorf("names %s twice", values[i])
		}
	}
	c.values = values
	return nil
}

func limitFlag(cmd *cobra.Command) *wholeNumber {
	limit := &wholeNumber{n: 50}
	cmd.Flags().Var(limit, "limit", "show at most `N` items; 0 for all")
	return limit
}

// usageArgs makes an argument-count error a usage error.
func usageArgs(check cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := check(cmd, args); err != nil {
			return usageError{err}
		}
		return nil
	}
}

// mutating adds the two flags of a command that changes something.
func mutating(cmd *cobra.Command) {
	cmd.Flags().Bool("dry-run", false, "let Google check the change; change nothing")
	cmd.Flags().Bool("yes", false, "make the change")
	cmd.Annotations = map[string]string{"mutates": "true"}
}

// change reports whether this is a dry run. Neither flag, or both, is a usage
// error: such a command never acts or prompts by default.
func change(cmd *cobra.Command) (dryRun bool, err error) {
	dryRun, _ = cmd.Flags().GetBool("dry-run")
	if yes, _ := cmd.Flags().GetBool("yes"); dryRun == yes {
		return false, usageError{fmt.Errorf("%s changes things: pass --dry-run to check, or --yes to do it (one of them)", cmd.Name())}
	}
	return dryRun, nil
}

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// printJSON indents only for a person: into a pipe, the same document is
// compact.
func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	if isTerminal(os.Stdout) {
		enc.SetIndent("", "  ")
	}
	return enc.Encode(v)
}

// describe is the same definitions as --help, as data.
func describe(c *cobra.Command) map[string]any {
	// cobra adds --help and --version only when a command runs; add them now
	// so describe lists what --help shows.
	c.InitDefaultHelpFlag()
	flags := []map[string]any{}
	add := func(f *pflag.Flag) {
		if f.Hidden {
			return
		}
		var short, def any
		if f.Shorthand != "" {
			short = f.Shorthand
		}
		kind := "string"
		switch f.Value.Type() {
		case "bool":
			kind = "boolean"
		case "uint":
			kind = "integer"
		}
		if kind != "boolean" && f.DefValue != "" && f.DefValue != "[]" {
			def = f.DefValue
		}
		flags = append(flags, map[string]any{
			"name": f.Name, "short": short, "type": kind, "default": def,
			"description": strings.NewReplacer("`", "", "\n", " ").Replace(f.Usage), // backquotes name the placeholder
		})
	}
	c.LocalFlags().VisitAll(add)
	c.InheritedFlags().VisitAll(add)
	subs := []map[string]any{}
	for _, s := range c.Commands() {
		if s.IsAvailableCommand() && s.Name() != "completion" {
			subs = append(subs, describe(s))
		}
	}
	d := map[string]any{"name": c.Name(), "summary": c.Short, "flags": flags, "commands": subs}
	if !c.HasParent() {
		d["version"] = version
		d["exitCodes"] = map[string]int{
			"ok": exitOK, "failed": exitFailed, "usage": exitUsage, "partial": exitPartial,
			"auth": exitAuth, "rateLimited": exitRateLimited,
		}
		d["errorCodes"] = errorCodes
		return d
	}
	// Positionals from Use ("query GAQL"): [X] is optional.
	args := []map[string]any{}
	for _, w := range strings.Fields(c.Use)[1:] {
		args = append(args, map[string]any{"name": strings.Trim(w, "[]"), "required": !strings.HasPrefix(w, "["), "default": nil})
	}
	examples := []string{}
	for line := range strings.Lines(c.Example) {
		if line = strings.TrimSpace(line); line != "" {
			examples = append(examples, line)
		}
	}
	d["usage"] = c.UseLine()
	d["mutates"] = c.Annotations["mutates"] == "true"
	d["args"] = args
	d["examples"] = examples
	return d
}

func main() {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go func() {
		if <-signals == os.Interrupt {
			os.Exit(130)
		}
		os.Exit(143)
	}()
	root := newRoot()
	root.SetOut(os.Stdout)
	root.SetErr(os.Stderr)
	err := root.Execute()
	if err == nil {
		os.Exit(exitOK)
	}
	// A partial result is already printed, problems included.
	if errors.As(err, new(partialError)) {
		os.Exit(exitPartial)
	}
	f := explain(err)
	for line := range strings.Lines(f.Error) {
		fmt.Fprintln(os.Stderr, strings.TrimSpace(name+": "+printable(strings.TrimSuffix(line, "\n"))))
	}
	if f.Usage {
		fmt.Fprintf(os.Stderr, "Run '%s --help' for usage.\n", name)
	}
	// Under --json a failure is JSON too. Parsing may have stopped before it
	// saw --json, so look at the arguments themselves.
	if asJSON || slices.Contains(os.Args[1:], "--json") {
		_ = printJSON(f)
	}
	os.Exit(errorCodes[f.Code])
}
