package host

import (
	"os"

	"github.com/jamestryand/pocketcqrs/emschema"
	"github.com/spf13/cobra"
)

// newSchemaOpenAPICommand builds `schema openapi`: the HTTP surface of the
// program a document generates, as an OpenAPI ("Swagger") document. Like
// `schema import` it reads and writes files only, and needs no platform.
func newSchemaOpenAPICommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "openapi <document.json|manifest-dir>",
		Short: "Describe a document's commands and reads as OpenAPI (Swagger)",
		Long: "Writes an OpenAPI " + emschema.OpenAPIVersion + " document for whoever writes a client: each command and " +
			"what it takes, who may send it, its refusals and examples, and each read. It is made from the model, so it " +
			"names no server, and a refusal decided in hand-written code is there only if an error scenario shows it.",
		Args: cobra.ExactArgs(1),
		// a refused document prints its reasons, not the usage text
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			out, _ := cmd.Flags().GetString("out")
			lang, _ := cmd.Flags().GetString("lang")
			opts, err := mapOptions(cmd)
			if err != nil {
				return err
			}
			doc, err := emschema.Load(args[0])
			if err != nil {
				return err
			}
			mapped, err := emschema.Map(doc, opts)
			if err != nil {
				printReport(cmd, mapped.Report)
				return err
			}
			raw, err := emschema.OpenAPI(doc, mapped, opts, lang)
			if err != nil {
				return err
			}
			if out == "" {
				_, err = cmd.OutOrStdout().Write(raw)
				return err
			}
			if err := os.WriteFile(out, raw, 0o644); err != nil {
				return err
			}
			cmd.Printf("Wrote %s\n", out)
			return nil
		},
	}
	cmd.Flags().String("out", "", "write it to this file, replacing it; without it, to standard output")
	cmd.Flags().String("lang", "js", "whose reads to describe: \"js\" (PocketBase's record API) or \"go\" (the generated /api/cqrs/rm/ routes)")
	addMapFlags(cmd)
	return cmd
}
