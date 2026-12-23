package host

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/jamestryand/pocketcqrs/edges"
	"github.com/jamestryand/pocketcqrs/emschema"
)

// newSchemaLinkCommand builds `schema link`: a link between two systems
// tested in code only, one end at a time. `send` writes the messages the
// sender's code really publishes; `receive` gives them to the receiver's
// code. The file between them is a JSON array of edgeMessage, which
// dotnetcqrs-codegen's link command reads and writes too, so the two ends may
// be on different runtimes. Like `schema verify`, it needs no running
// platform.
func newSchemaLinkCommand() *cobra.Command {
	l := &cobra.Command{
		Use:   "link",
		Short: "Test the links between two systems in code, with nothing running",
	}
	send := linkCommand("send <sender.json>", "Write the messages the sender's own scenarios really publish",
		func(cmd *cobra.Command, r *linkRun) ([]emschema.LinkResult, error) {
			path, _ := cmd.Flags().GetString("out")
			msgs, results, err := emschema.LinkSend(r.doc, r.mapped, r.scratch, r.opts, r.edges, r.only)
			if err != nil {
				return nil, err
			}
			if msgs == nil {
				msgs = []edges.Message{}
			}
			raw, err := json.MarshalIndent(msgs, "", "  ")
			if err != nil {
				return nil, err
			}
			return results, os.WriteFile(path, append(raw, '\n'), 0o644)
		})
	send.Flags().String("out", "", "the file to write the messages to")
	_ = send.MarkFlagRequired("out")
	receive := linkCommand("receive <receiver.json>", "Give a sender's messages to the receiver's code",
		func(cmd *cobra.Command, r *linkRun) ([]emschema.LinkResult, error) {
			path, _ := cmd.Flags().GetString("in")
			raw, err := os.ReadFile(path)
			if err != nil {
				return nil, err
			}
			var msgs []edges.Message
			if err := json.Unmarshal(raw, &msgs); err != nil {
				return nil, fmt.Errorf("%s: %w", path, err)
			}
			return emschema.LinkReceive(r.doc, r.mapped, r.scratch, r.opts, r.edges, r.only, msgs)
		})
	receive.Flags().String("in", "", "the file of messages `link send` wrote")
	_ = receive.MarkFlagRequired("in")
	l.AddCommand(send, receive)
	return l
}

type linkRun struct {
	doc     *emschema.Document
	mapped  *emschema.Mapped
	edges   *emschema.SystemEdges
	opts    emschema.VerifyOptions
	only    []string
	scratch string
}

func linkCommand(use, short string, run func(*cobra.Command, *linkRun) ([]emschema.LinkResult, error)) *cobra.Command {
	c := &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			mapOpts, err := mapOptions(cmd)
			if err != nil {
				return err
			}
			cmd.SilenceUsage = true // from here an error is the check's, not the command line's
			r := &linkRun{}
			if r.opts, err = verifyOptions(cmd); err != nil {
				return err
			}
			r.only, _ = cmd.Flags().GetStringArray("edge")
			if r.doc, err = emschema.Load(args[0]); err != nil {
				return err
			}
			if r.mapped, err = emschema.Map(r.doc, mapOpts); err != nil {
				return err
			}
			var views []*emschema.Architecture
			paths, _ := cmd.Flags().GetStringArray("architecture")
			systems, _ := cmd.Flags().GetStringArray("system")
			for _, p := range paths {
				a, err := emschema.LoadArchitecture(p)
				if err != nil {
					return err
				}
				views = append(views, a)
			}
			if r.edges, err = emschema.EdgesForViews(views, systems, r.doc, args[0], mapOpts); err != nil {
				return err
			}
			if r.scratch, err = os.MkdirTemp("", "pcqrs-link-"); err != nil {
				return err
			}
			defer os.RemoveAll(r.scratch)
			results, err := run(cmd, r)
			if err != nil {
				return err
			}
			if failed := printLinks(cmd, results); failed > 0 {
				return fmt.Errorf("%d link check(s) failed", failed)
			}
			return nil
		},
	}
	addMapFlags(c)
	addVerifyFlags(c)
	c.Flags().StringArray("architecture", nil, "the coordinating document holding the links (repeatable)")
	_ = c.MarkFlagRequired("architecture")
	c.Flags().StringArray("system", nil, "this document's system id in --architecture: once for every document, "+
		"or once per document in order; omitted, the system each names by this document's release id or path")
	c.Flags().StringArray("edge", nil, "check only this edge, by its id (repeatable); omitted: every edge at this end")
	return c
}

// printLinks prints each check and returns how many failed. HAND is not a
// failure, as in `schema verify`.
func printLinks(cmd *cobra.Command, results []emschema.LinkResult) int {
	failed := 0
	for _, r := range results {
		mark := "✗"
		switch {
		case r.Passed:
			mark = "✓"
		case r.Dropped:
			mark = "–"
		case r.Hand:
			mark = "✋"
		default:
			failed++
		}
		cmd.Printf("%s %s [%s] %s\n", mark, r.Edge, r.Name, r.Detail)
	}
	cmd.Printf("%d check(s), %d failed\n", len(results), failed)
	return failed
}
