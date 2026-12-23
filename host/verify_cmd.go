package host

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jamestryand/pocketcqrs/emschema"
)

// newSchemaVerifyCommand builds the standalone `schema verify` command: a
// document's scenarios run against the code they describe, with nothing
// written. Against the generated code by default; with --functions, against
// a host's own functions directory, so its hooks really decide and a hand
// projection really builds its rows (dotnetcqrs's host check).
//
// Like `schema import` it is a pure file transformation with no running
// platform, so main() runs it before PocketBase bootstraps, and a
// failing scenario is a non-zero exit: this is the check a build runs.
// HAND (a hook only the host can decide) is not a failure.
func newSchemaVerifyCommand() *cobra.Command {
	v := &cobra.Command{
		Use:   "verify <document.json|manifest-dir>",
		Short: "Run an EventModeling document's scenarios against generated or host code",
		Long: "Maps the document as `schema import` does and runs every scenario, writing\n" +
			"nothing. With --functions, the scenarios run against that directory's own\n" +
			"deciders, hand files and projections (a host's pb_functions) in place of the\n" +
			"generated ones. --slice and --scenario run only what they name. Exits non-zero\n" +
			"when a scenario fails, or when they name nothing the document has. --release\n" +
			"also fails while a question in the document is open.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts, err := mapOptions(cmd)
			if err != nil {
				return err
			}
			against, err := verifyOptions(cmd)
			if err != nil {
				return err
			}
			slice, _ := cmd.Flags().GetString("slice")
			scenario, _ := cmd.Flags().GetString("scenario")
			doc, err := emschema.Load(args[0])
			if err != nil {
				return err
			}
			mapped, mapErr := emschema.Map(doc, opts)
			printReport(cmd, mapped.Report)
			if mapErr != nil {
				return mapErr
			}
			if release, _ := cmd.Flags().GetBool("release"); release {
				if open := doc.OpenQuestions(); len(open) > 0 {
					return fmt.Errorf("not ready for a release: %d question(s) still open: %s", len(open), strings.Join(open, ", "))
				}
			}
			selected, err := emschema.SelectScenarios(doc, slice, scenario)
			if err != nil {
				return err
			}
			scratch, err := os.MkdirTemp("", "pcqrs-scenarios-")
			if err != nil {
				return err
			}
			defer os.RemoveAll(scratch)
			results, err := emschema.VerifyWith(selected, mapped, scratch, against)
			if err != nil {
				return err
			}
			code := "the generated code"
			if against.Host != "" {
				code = "the host's functions in " + against.Host
			}
			if against.Lang == "go" {
				code = "the Go code (" + code[4:] + ")"
			}
			if failed := printScenarios(cmd, results, code); failed > 0 {
				return fmt.Errorf("%d scenario(s) failed", failed)
			}
			return nil
		},
	}
	addMapFlags(v)
	addVerifyFlags(v)
	v.Flags().Bool("release", false, "the check a release makes: also fail while a question in the document is open")
	v.Flags().String("slice", "", "run only this slice's scenarios (its id or exact name); empty: every slice")
	v.Flags().String("scenario", "", "run only this scenario (its id or exact name); with --slice, only in that slice; empty: every scenario")
	return v
}

// addVerifyFlags registers the flags that say what code scenarios run
// against, shared by verify and link.
func addVerifyFlags(v *cobra.Command) {
	v.Flags().String("functions", "",
		"a functions directory (a host's pb_functions; with --lang go, a directory of its Go packages) whose own files the scenarios run against, by name; empty: the generated code")
	v.Flags().String("lang", "js",
		"\"js\": the JS dry run; \"go\": the Go code, compiled with a harness in a scratch module and run against PocketBase")
	v.Flags().String("pocketcqrs", "",
		"with --lang go, a pocketcqrs checkout the harness builds against; empty: the version this binary was built from")
}

// verifyOptions reads addVerifyFlags' flags.
func verifyOptions(cmd *cobra.Command) (emschema.VerifyOptions, error) {
	host, _ := cmd.Flags().GetString("functions")
	lang, _ := cmd.Flags().GetString("lang")
	checkout, _ := cmd.Flags().GetString("pocketcqrs")
	if lang != "js" && lang != "go" {
		return emschema.VerifyOptions{}, fmt.Errorf("--lang wants \"js\" or \"go\", got %q", lang)
	}
	return emschema.VerifyOptions{Host: host, Lang: lang, Pocketcqrs: checkout}, nil
}
