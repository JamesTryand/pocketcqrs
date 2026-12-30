package host

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/mod/modfile"

	"github.com/jamestryand/pocketcqrs/emschema"
	"github.com/jamestryand/pocketcqrs/scaffold"
)

// newSchemaImportCommand builds the standalone `schema import` command.
//
// Extracted so main() can run it directly, before PocketBase ever
// bootstraps (see main()'s short-circuit, mirroring the one already there
// for `skill`) — import is a pure file-to-file transformation (emschema.Load
// / Map / Verify, then plain os.WriteFile calls) with no dependency on a
// running platform: it touches no *components field and no core.App. Making
// it go through app.Start() anyway was a bug — PocketBase bootstraps
// (creating a full pb_data/) before any RunE runs and offers no per-command
// opt-out, so even a REFUSED import left a data directory behind. It also
// lost the exit code for this command specifically: PocketBase's own
// pb.Execute() discards RootCmd.Execute()'s return value ("leave to the
// commands to decide whether to print their error" — pocketbase.go), so a
// RunE error was printed but never turned into a non-zero exit code. Running
// this command's own Execute() directly, outside that wrapper, fixes both:
// no bootstrap happens at all, and main() can act on the returned error.
//
// It is still ALSO registered under the ordinary `schema` group by
// newSchemaCommand below, purely so `pocketcqrs --help`/`schema --help`
// continue to list it — mirroring the `skill` command's own precedent
// (main.go's short-circuit comment explains why that copy stays registered
// too). A real `schema import` invocation never reaches that copy.
func newSchemaImportCommand() *cobra.Command {
	imp := &cobra.Command{
		Use:   "import <document.json|manifest-dir>",
		Short: "Map an EventModeling document onto generated function files",
		Long: "Reads a single document or a split manifest directory, maps it onto this\n" +
			"project's domain model, and writes the generated slice into a directory.\n\n" +
			"Nothing is activated: review the files, then save them through the editor\n" +
			"or copy them into the functions directory and reload behind the barrier.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			outDir, _ := cmd.Flags().GetString("out")
			docsDir, _ := cmd.Flags().GetString("docs")
			force, _ := cmd.Flags().GetBool("force")
			skipScenarios, _ := cmd.Flags().GetBool("skip-scenarios")
			functionsDir, _ := cmd.Flags().GetString("functionsDir")
			lang, _ := cmd.Flags().GetString("lang")
			if lang != "js" && lang != "go" {
				return fmt.Errorf("--lang wants \"js\" or \"go\", got %q", lang)
			}

			opts, err := mapOptions(cmd)
			if err != nil {
				return err
			}

			doc, err := emschema.Load(args[0])
			if err != nil {
				return err
			}
			mapped, mapErr := emschema.Map(doc, opts)
			printReport(cmd, mapped.Report)
			if mapErr != nil {
				return mapErr
			}

			// a coordinating document's edges for this system (architecture
			// 0.2.0): the edges into it and the events it publishes, and
			// their examples run against package edges
			se, err := systemEdges(cmd, args[0], doc, opts)
			if err != nil {
				return err
			}
			if se != nil && lang != "go" {
				return fmt.Errorf("--architecture generates for --lang go only: a carrier's receiving side " +
					"runs in the program's own process")
			}
			// with no coordinating document, a sender's build needs only its
			// own document: the public events whose markers list their
			// fields (schema 6.2.0) are published with exactly those
			if se == nil && lang == "go" {
				if se, err = emschema.PublishedEdges(doc); err != nil {
					return err
				}
				if se != nil {
					cmd.Println()
					cmd.Printf("Published by %q from its own document: %d event(s)\n", se.System, len(se.Out))
					for _, o := range se.Out {
						cmd.Printf("  out %s v%d (%s): only %s\n", o.Event, o.Version, o.EventType, strings.Join(o.Fields, ", "))
					}
				}
			}

			// Run the document's own scenarios against the code just
			// generated, before anything is written. A scenario is a
			// given/when/then, which is exactly a dry run — so a document can
			// say whether the slice it produced behaves as the model claims,
			// at the one moment that is cheap to act on.
			if !skipScenarios {
				scratch, err := os.MkdirTemp("", "pcqrs-scenarios-")
				if err != nil {
					return err
				}
				defer os.RemoveAll(scratch)
				results, err := emschema.Verify(doc, mapped, scratch)
				if err != nil {
					return err
				}
				// The import checks the scenarios against the JS mapping
				// whatever --lang is: the Go check compiles the code, which
				// needs a pocketcqrs to build against. Say so, and where the
				// Go check is.
				against := "the generated code"
				if lang == "go" {
					against = "the JS mapping of the same model (`schema verify --lang go` runs them against the Go)"
				}
				printScenarios(cmd, results, against)
			}

			if outDir == "" {
				cmd.Println("\nNo --out directory given, so nothing was written. " +
					"The mapping above is what an import would produce.")
				return nil
			}

			if lang == "go" {
				raw, err := documentBytes(args[0], doc)
				if err != nil {
					return err
				}
				written, wired, err := writeSliceGo(mapped, outDir, raw, force, se, cmd.Printf)
				if err != nil {
					return err
				}
				cmd.Printf("\nWrote %d file(s) to %s\n", written, outDir)
				if docsDir != "" {
					cmd.Printf("--docs %s was ignored: domain docs are generated only for --lang js.\n", docsDir)
				}
				if wired != "" {
					cmd.Printf("\nWired: %s registers all of it on pocketcqrs's host. Your program's main.go:\n\n"+
						"  d := %s.New()\n  host.Run(host.Options{Register: d.Register, Serve: d.Serve})\n\n"+
						"Regenerate (go generate) rather than editing generated files; a hook's rules go in "+
						"their own file, from the .go.example beside it (docs/go-guide.md, \"Your own program\").\n",
						filepath.Join(outDir, scaffold.GoWiringFile), wired)
					return nil
				}
				cmd.Println("\nScaffolding, not migration: there is no JS to Go transpiler. Each file is a " +
					"starting-point skeleton whose hand-written rules are yours. No go.mod above " + outDir +
					", so no wiring was written: run this inside your program's module (`pocketcqrs init go` " +
					"makes one) to get a generated Register.")
				printGoWiringSuggestions(cmd, mapped.Domains)
				return nil
			}

			written, err := writeSlice(mapped, outDir, docsDir, force)
			if err != nil {
				return err
			}
			cmd.Printf("\nWrote %d file(s) to %s\n", written, outDir)
			cmd.Println("Nothing is live yet. Save each file through the editor (or copy it into " +
				functionsDir + "), then reload — schema-bearing files need maintenance mode first.")
			return nil
		},
	}
	imp.Flags().String("out", "", "write the generated function files into this directory")
	imp.Flags().String("docs", "", "write per-aggregate domain docs into this directory (e.g. docs/domains); ignored with --lang go")
	imp.Flags().Bool("force", false, "overwrite existing files")
	addMapFlags(imp)
	imp.Flags().Bool("skip-scenarios", false,
		"do not run the document's scenarios against the generated code")
	imp.Flags().String("lang", "js", "output language: \"js\" (hot-reloadable functions, the default) or \"go\" (compiled source, CLI-only — see docs/go-guide.md)")
	// Its own local flag, not shared with the app's --functionsDir: this
	// command never runs alongside a booted app, so there's nothing to
	// share it with. Only used for the completion message above.
	imp.Flags().String("functionsDir", "pb_functions",
		"the directory the completion message tells you to copy generated files into")
	imp.Flags().StringArray("architecture", nil,
		"a coordinating document (eventmodelschema architecture.schema.json): generate this system's edge tables "+
			"(edges.go) and run its edges' examples; needs --lang go. Repeatable: a system linked in several "+
			"documents gets its edges from all of them, refused where they contradict")
	imp.Flags().StringArray("system", nil, "this document's system id in --architecture: once for every document, "+
		"or once per document in order; omitted, the system each names by this document's release id or path")
	return imp
}

// systemEdges reads --architecture/--system, if given, and prints how the
// edges' examples went. nil when no coordinating document was named.
func systemEdges(cmd *cobra.Command, docPath string, doc *emschema.Document, opts emschema.Options) (*emschema.SystemEdges, error) {
	archPaths, _ := cmd.Flags().GetStringArray("architecture")
	systems, _ := cmd.Flags().GetStringArray("system")
	if len(archPaths) == 0 {
		if len(systems) > 0 {
			return nil, fmt.Errorf("--system names a system in --architecture, which is not given")
		}
		return nil, nil
	}
	var views []*emschema.Architecture
	for _, p := range archPaths {
		arch, err := emschema.LoadArchitecture(p)
		if err != nil {
			return nil, err
		}
		views = append(views, arch)
	}
	se, err := emschema.EdgesForViews(views, systems, doc, docPath, opts)
	if se != nil {
		cmd.Println()
		cmd.Printf("Edges of %q in %q: %d in, %d published event(s)", se.System, se.Architecture, len(se.In), len(se.Out))
		cmd.Println()
		for _, in := range se.In {
			idFrom := in.TargetField
			if len(in.TargetFields) > 0 {
				idFrom = strings.Join(in.TargetFields, " + ")
			}
			cmd.Printf("  in  %s: %s %s v%d -> %s on %s, its id from %s\n", in.ID, in.FromSystem, in.FromEvent,
				in.FromVersion, in.Command, in.Aggregate, idFrom)
			derived := make([]string, 0, len(in.Derived))
			for k := range in.Derived {
				derived = append(derived, k)
			}
			sort.Strings(derived)
			for _, k := range derived {
				cmd.Printf("      %s takes the %s\n", k, in.Derived[k])
			}
		}
		for _, o := range se.Out {
			cmd.Printf("  out %s v%d (%s): only %s\n", o.Event, o.Version, o.EventType, strings.Join(o.Fields, ", "))
		}
		for _, r := range se.Examples {
			mark := "✓"
			if !r.Passed {
				mark = "✗"
			}
			cmd.Printf("  %s example %s / %s: %s\n", mark, r.Edge, r.Name, r.Detail)
		}
	}
	return se, err
}

// addMapFlags registers the flags that shape the mapping, shared by import
// and verify.
func addMapFlags(cmd *cobra.Command) {
	cmd.Flags().StringSlice("aggregate", nil,
		"map an untagged element to an aggregate: --aggregate notify-shipping-partner=shipmentNotice (repeatable)")
	cmd.Flags().String("roleField", "role",
		"the auth-record field generated read rules take a caller's role from (match the server's --cqrsRoleField)")
	cmd.Flags().String("subjectField", "",
		"the auth-record field generated read rules take a caller's data-subject id from; empty: the record id (match --cqrsSubjectField)")
}

// mapOptions reads addMapFlags' flags.
func mapOptions(cmd *cobra.Command) (emschema.Options, error) {
	overrides, _ := cmd.Flags().GetStringSlice("aggregate")
	roleField, _ := cmd.Flags().GetString("roleField")
	subjectField, _ := cmd.Flags().GetString("subjectField")
	opts := emschema.Options{AggregateOverrides: map[string]string{}, RoleField: roleField, SubjectField: subjectField}
	for _, kv := range overrides {
		id, name, ok := strings.Cut(kv, "=")
		if !ok || id == "" || name == "" {
			return opts, fmt.Errorf("--aggregate wants <elementId>=<aggregateName>, got %q", kv)
		}
		opts.AggregateOverrides[id] = name
	}
	return opts, nil
}

// newSchemaCommand builds the `schema` CLI group: import and export
// EventModeling documents (github.com/jamestryand/eventmodelschema).
//
// Import is ONE-SHOT and writes nothing live. It produces the same files the
// dashboard's scaffolder produces, saved through the ordinary function-file
// path, so imported code goes through the same load check, dry run and
// maintenance barrier as anything hand-written. There is no new activation
// machinery, deliberately: a document is a description, and describing
// something must not be a way to bypass the gates.
func newSchemaCommand(c *components) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "schema",
		Short: "Import and export EventModeling documents",
	}

	cmd.AddCommand(newSchemaImportCommand())
	cmd.AddCommand(newSchemaVerifyCommand())
	cmd.AddCommand(newSchemaLinkCommand())
	cmd.AddCommand(newSchemaOpenAPICommand())

	exp := &cobra.Command{
		Use:   "export <document.json>",
		Short: "Render the running platform's catalog as an EventModeling document",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cat, err := c.BuildCatalog(cmd.Context())
			if err != nil {
				return err
			}
			doc, report := emschema.FromCatalog(cat)
			raw, err := emschema.Marshal(doc)
			if err != nil {
				return err
			}
			if err := os.WriteFile(args[0], raw, 0o644); err != nil {
				return err
			}
			printReport(cmd, report)
			cmd.Printf("\nWrote %s\n", args[0])
			return nil
		},
	}
	cmd.AddCommand(exp)

	return cmd
}

// printReport prints what the mapping decided, could not decide, and could
// not carry.
//
// This is the whole point of the report existing: every choice taken on the
// document's behalf is named here, or it is a silent wrong-doing. Printing
// counts alone would be the same failure in smaller print.
func printReport(cmd *cobra.Command, rep *emschema.Report) {
	if rep == nil {
		return
	}
	if len(rep.Errors) > 0 {
		cmd.Printf("REFUSED (%d):\n", len(rep.Errors))
		for _, e := range rep.Errors {
			cmd.Printf("  ✗ %s\n", e)
		}
	}
	if len(rep.Warnings) > 0 {
		cmd.Printf("Decisions taken on the document's behalf (%d):\n", len(rep.Warnings))
		for _, w := range rep.Warnings {
			cmd.Printf("  ! %s\n", w)
		}
	}
	if len(rep.Lossy) > 0 {
		cmd.Printf("Not carried across (%d):\n", len(rep.Lossy))
		for _, l := range rep.Lossy {
			cmd.Printf("  – %s\n", l)
		}
	}
	if len(rep.Errors)+len(rep.Warnings)+len(rep.Lossy) == 0 {
		cmd.Println("Mapped with nothing lost and nothing assumed.")
	}
}

// printScenarios reports what the document's own examples say about the code
// just generated.
//
// A failing scenario is NOT an error. The generated slice is a starting point
// whose rules are the author's job, so a scenario failing usually means the
// document describes behaviour nobody has written yet — which is worth
// knowing precisely, and worth not treating as a broken import.
// It returns how many failed. against names what the scenarios ran against.
func printScenarios(cmd *cobra.Command, results []emschema.ScenarioResult, against string) int {
	if len(results) == 0 {
		cmd.Printf("\nThe document declares no scenarios, so nothing could be checked "+
			"against %s.\n", against)
		return 0
	}
	var passed, failed, skipped, hand int
	for _, r := range results {
		switch {
		case r.Skipped:
			skipped++
		case r.Passed:
			passed++
		case r.Hand:
			hand++
		default:
			failed++
		}
	}
	cmd.Printf("\nScenarios checked against %s: %d passed, %d failed, %d skipped, %d hand\n",
		against, passed, failed, skipped, hand)
	for _, r := range results {
		mark := "✗"
		switch {
		case r.Skipped:
			mark = "–"
		case r.Passed:
			mark = "✓"
		case r.Hand:
			mark = "✋"
		}
		cmd.Printf("  %s [%s] %s\n      %s\n", mark, r.Kind, r.Name, r.Detail)
	}
	if failed > 0 {
		cmd.Println("\nA failing scenario is not a broken import: the generated slice records what " +
			"happened and refuses the obvious contradictions, and every other rule is yours to write. " +
			"These are the rules the document says are still missing.")
	}
	return failed
}

// writeSlice writes the generated files and the domain docs.
//
// An existing file is kept unless --force. That matters most for the domain
// docs: they are meant to be edited after import, and a re-import silently
// overwriting someone's prose would be the worst kind of helpfulness. It is
// the same rule catalog.WriteSkeletons follows, so the two generators of
// docs/domains/*.md cannot fight.
func writeSlice(mapped *emschema.Mapped, outDir, docsDir string, force bool) (int, error) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return 0, err
	}
	written := 0
	for _, d := range mapped.Domains {
		files, err := d.Generate()
		if err != nil {
			return written, fmt.Errorf("generating %s: %w", d.Aggregate, err)
		}
		for _, f := range files {
			n, err := writeIfAbsent(filepath.Join(outDir, f.Name), f.Source, force)
			if err != nil {
				return written, err
			}
			written += n
		}
	}
	if docsDir == "" {
		return written, nil
	}
	if err := os.MkdirAll(docsDir, 0o755); err != nil {
		return written, err
	}
	for agg, md := range mapped.DomainDocs {
		n, err := writeIfAbsent(filepath.Join(docsDir, agg+".md"), md, force)
		if err != nil {
			return written, err
		}
		written += n
	}
	return written, nil
}

// writeSliceGo writes the generated Go files. No docsDir counterpart:
// --lang go is CLI + --out only (docs/go-guide.md's own JS→Go table is the
// standing documentation for what converting means), and domain docs are a
// JS-side artifact of the dashboard scaffolder's own workflow.
//
// Inside a Go module (a go.mod in outDir or above it) it also writes the
// wiring package (scaffold.GenerateGoWiring) and the document it embeds, and
// returns the package's name; outside one, "". say is told what a link made
// later leaves out (scaffold.NewlyPublished, scaffold.NewlyHeard).
func writeSliceGo(mapped *emschema.Mapped, outDir string, docRaw []byte, force bool, se *emschema.SystemEdges, say func(string, ...any)) (int, string, error) {
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return 0, "", err
	}
	written := 0
	importBase, inModule, err := goImportPath(outDir)
	if err != nil {
		return 0, "", err
	}
	wired := ""
	if inModule {
		abs, err := filepath.Abs(outDir)
		if err != nil {
			return 0, "", err
		}
		w := scaffold.GoWiring{Package: scaffold.GoWiringPackage(filepath.Base(abs)), ImportBase: importBase,
			ModelFile: "model.eventmodel.json"}
		src, err := scaffold.GenerateGoWiring(w, mapped.Domains)
		if err != nil {
			return 0, "", err
		}
		// the wiring and its document are always rewritten: they are wholly
		// generated, and a stale copy of the model would enforce old rules
		for _, f := range []struct{ name, content string }{{w.ModelFile, string(docRaw)}, {scaffold.GoWiringFile, src}} {
			n, err := writeIfAbsent(filepath.Join(outDir, f.name), f.content, true)
			if err != nil {
				return written, "", err
			}
			written += n
		}
		wired = w.Package
		if se != nil {
			src, err := scaffold.GenerateGoEdges(w.Package, se.Architecture, se.System, se.In, se.Out)
			if err != nil {
				return written, "", err
			}
			// read before it is written over; a file that is not there says nothing
			was, _ := os.ReadFile(filepath.Join(outDir, scaffold.GoEdgesFile))
			for _, says := range append(scaffold.NewlyPublished(string(was), se.Out), scaffold.NewlyHeard(string(was), se.In)...) {
				say("  ! %s\n", says)
			}
			n, err := writeIfAbsent(filepath.Join(outDir, scaffold.GoEdgesFile), src, true)
			if err != nil {
				return written, "", err
			}
			written += n
		}
	} else if se != nil && se.Architecture != "" {
		return 0, "", fmt.Errorf("--architecture writes its edge tables into the wiring package, which needs a go.mod "+
			"at or above %s", outDir)
	}
	for _, d := range mapped.Domains {
		files, err := d.GenerateGo()
		if err != nil {
			return written, "", fmt.Errorf("generating %s: %w", d.Aggregate, err)
		}
		// each aggregate is its own package, so its own directory: two
		// packages in one directory don't compile
		pkgDir := filepath.Join(outDir, scaffold.GoPackageName(d.Aggregate))
		if err := os.MkdirAll(pkgDir, 0o755); err != nil {
			return written, "", err
		}
		for _, f := range files {
			n, err := writeIfAbsent(filepath.Join(pkgDir, f.Name), f.Source, force)
			if err != nil {
				return written, "", err
			}
			written += n
		}
	}
	return written, wired, nil
}

// documentBytes is the document as it will be embedded: the file itself, or,
// for a split manifest directory, the loaded document written as one.
func documentBytes(path string, doc *emschema.Document) ([]byte, error) {
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		return os.ReadFile(path)
	}
	return emschema.Marshal(doc)
}

// goImportPath finds the go.mod at or above dir and returns dir's import path
// in that module; false when there is none.
func goImportPath(dir string) (string, bool, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", false, err
	}
	for d := abs; ; {
		raw, err := os.ReadFile(filepath.Join(d, "go.mod"))
		if err == nil {
			module := modfile.ModulePath(raw)
			if module == "" {
				return "", false, fmt.Errorf("%s has no module line", filepath.Join(d, "go.mod"))
			}
			rel, err := filepath.Rel(d, abs)
			if err != nil {
				return "", false, err
			}
			if rel == "." {
				return module, true, nil
			}
			return module + "/" + filepath.ToSlash(rel), true, nil
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", false, nil
		}
		d = parent
	}
}

// printGoWiringSuggestions prints the registration line(s) a real deployment
// needs to actually run the generated code, as suggested text — never
// applied automatically. Auto-patching main.go for a one-line edit is not
// worth the code-mod machinery it would take, and there is deliberately no
// "graduated" bookkeeping: the registry already refuses a JS/Go name
// collision, so a partial migration is caught immediately rather than
// silently (docs/go-guide.md's "A word of caution on scope").
func printGoWiringSuggestions(cmd *cobra.Command, domains []scaffold.Domain) {
	cmd.Println("\nSuggested wiring (not applied automatically):")
	for _, d := range domains {
		if len(d.PIIFields()) > 0 {
			cmd.Println("\n  // personal data: needs the key-management facade (KMS_FACADE_URL; the host")
			cmd.Println("  // refuses to start without it). Once, before registering any protected")
			cmd.Println("  // aggregate; Writer is false on a --cqrsRole=secondary. box (an outbox.Open of")
			cmd.Println("  // your own file) takes key destruction off the engine's pass; ctx must live")
			cmd.Println("  // as long as the host, since Wire runs that outbox's worker on it:")
			cmd.Println("  piiDeps, err := pii.Wire(ctx, pii.WireOptions{Registry: registry, Engine: engine,")
			cmd.Println("  \tCheckpoints: store, Loader: store, Writer: true, Outbox: box})")
			break
		}
	}
	searches := false
	for _, d := range domains {
		for _, rm := range d.ReadModels {
			for _, f := range rm.Filters {
				searches = searches || f.Kind == scaffold.FilterMatch
			}
		}
	}
	if searches {
		cmd.Println("\n  // match filters: one search.db (exclude it from backups; it rebuilds from the")
		cmd.Println("  // log), purged against the facade's erasure ledger before indexing starts;")
		cmd.Println("  // indexKey from KMS_INDEX_KEY (one facade HMAC key per host):")
		cmd.Println("  searchStore, err := searchindex.Open(filepath.Join(dataDir, \"search.db\"))")
		cmd.Println("  if _, err := searchStore.PurgeErased(ctx, piiDeps.KMS); err != nil { return err }")
		cmd.Println("  indexes := map[string]*searchindex.Index{}")
	}
	cmd.Println("\n  // read routes (GET /api/cqrs/rm/{collection}), inside app.OnServe, with one")
	cmd.Println("  // config: who is caller.Names{...}, as for commands; SubjectOf (who.Subject) lets a person")
	cmd.Println("  // read their own rows; PII only when a read model holds personal data:")
	if searches {
		cmd.Println("  readCfg := queryroute.Config{PII: &piiDeps, ResolveOwnRole: who.Role, SubjectOf: nil, Indexes: indexes}")
	} else {
		cmd.Println("  readCfg := queryroute.Config{PII: &piiDeps, ResolveOwnRole: who.Role, SubjectOf: nil}")
	}
	for _, d := range domains {
		// scaffold.ExportName and scaffold.GoPackageName, not a re-derived
		// copy of the same casing transform: this line must name the exact
		// package/func GenerateGo's files declare, or the suggestion could
		// silently drift from the code it's describing.
		pkg := scaffold.GoPackageName(d.Aggregate)
		aggregateCtor := scaffold.ExportName(d.Aggregate)
		if len(d.PIIFields()) > 0 {
			cmd.Printf("\n  decider.RegisterProtected(registry, %q, %s.%s(), %s.NewProtector(piiDeps))\n", d.Aggregate, pkg, aggregateCtor, pkg)
		} else {
			cmd.Printf("\n  decider.Register(registry, %q, %s.%s())\n", d.Aggregate, pkg, aggregateCtor)
		}
		for _, rm := range d.ReadModels {
			ctor := "New" + scaffold.ExportName(rm.Collection)
			cmd.Printf("  // read model %q needs a PocketBase migration for its collection --\n", rm.Collection)
			cmd.Println("  // see migrations/1754200000_tasks_collection.go for the shape.")
			cmd.Printf("  engine.Register(%s.%s(app))\n", pkg, ctor)
			for _, f := range rm.Filters {
				if f.Kind == scaffold.FilterMatch {
					cmd.Printf("  indexes[%q], err = searchindex.Register(ctx, engine, searchStore, %s.%s, &piiDeps, indexKey)\n",
						rm.Collection, pkg, scaffold.SearchSpecName(rm))
					break
				}
			}
			cmd.Printf("  if err := queryroute.Register(se, %s.%s, readCfg); err != nil { return err }\n", pkg, scaffold.QuerySpecName(rm))
		}
		if len(d.Reactors) > 0 {
			cmd.Printf("  engine.DeadLetters = store // a reaction that keeps failing is kept as a dead letter (v0.41.0)\n")
		}
		for _, r := range d.Reactors {
			reactorCtor := scaffold.ExportName(r.Name)
			cmd.Printf("  engine.Register(reactors.AsConsumer(%s.%s(), registry, logger, warn))\n", pkg, reactorCtor)
		}
	}
}

func writeIfAbsent(path, content string, force bool) (int, error) {
	if !force {
		if _, err := os.Stat(path); err == nil {
			return 0, nil
		}
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return 0, err
	}
	return 1, nil
}
