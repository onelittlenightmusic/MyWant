package commands

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	ws "github.com/onelittlenightmusic/want-spec"
	"github.com/spf13/cobra"

	"mywant/client"
)

// MurmursCmd is what is said on the board (kind: Murmur).
var MurmursCmd = &cobra.Command{
	Use:     "murmurs",
	Aliases: []string{"murmur"},
	Short:   "What is said on the board — wants' timings, their answers, and what comes from outside",
	Long: `What is said on the board (kind: Murmur): a want's answer at one of its
timings, a want's answer to one it heard, or what came from off the board
(a link, words or a photo's reading shared from a phone). Each says who said
it (from), to whom (to), at which timings, and who heard it (status.heardBy).
A notice told to the person is not a murmur.`,
}

var murmursListCmd = &cobra.Command{
	Use:     "list",
	Aliases: []string{"l", "ls"},
	Short:   "List murmurs, newest first (-w: each new one as it is said)",
	Args:    cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		q := client.MurmurQuery{}
		q.From, _ = cmd.Flags().GetString("from")
		q.To, _ = cmd.Flags().GetString("to")
		q.Type, _ = cmd.Flags().GetString("type")
		q.Timing, _ = cmd.Flags().GetString("timing")
		q.Since, _ = cmd.Flags().GetString("since")
		q.Want, _ = cmd.Flags().GetString("want")
		q.As, _ = cmd.Flags().GetString("as")
		q.Limit, _ = cmd.Flags().GetInt("limit")
		if watch, _ := cmd.Flags().GetBool("watch"); watch {
			watchMurmurs(cmd, q)
			return
		}
		items, err := memoClient().ListMurmurs(q)
		if err != nil {
			exitErr("listing murmurs", err)
		}
		if listOutput(cmd) {
			printDoc(cmd, ws.MurmurList{APIVersion: ws.ResourceAPIVersion, Kind: ws.ListKind(ws.MurmurKind), Items: items})
			return
		}
		if len(items) == 0 {
			fmt.Println("No murmurs.")
			return
		}
		w := murmurTable(os.Stdout)
		for _, m := range items {
			murmurRow(w, m)
		}
		w.Flush()
	},
}

func murmurTable(out io.Writer) *tabwriter.Writer {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tFROM\tTO\tTIMINGS\tTEXT\tHEARD\tAGE")
	return w
}

func murmurRow(w io.Writer, m ws.Murmur) {
	to, heard := "-", 0
	if m.Spec.To != nil {
		to = orDash(m.Spec.To.Name)
	}
	if m.Status != nil {
		heard = len(m.Status.HeardBy)
	}
	fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%d\t%s\n", m.Metadata.ID, partyText(m.Spec.From), to,
		orDash(strings.Join(m.Spec.Timings, ",")), clip(strings.ReplaceAll(m.Spec.Text, "\n", " / "), 40), heard, age(m.Metadata.At))
}

// watchMurmurs prints each murmur as it is said: a row of the table, or with
// -o one document each (json: one a line; yaml: separated by ---).
func watchMurmurs(cmd *cobra.Command, q client.MurmurQuery) {
	if q.Want != "" {
		exitErr("watching murmurs", fmt.Errorf("--watch takes --from / --to, not --want"))
	}
	out, _ := cmd.Flags().GetString("output")
	var w *tabwriter.Writer
	if out == "" {
		w = murmurTable(os.Stdout)
		w.Flush()
	}
	err := memoClient().WatchMurmurs(q, func(m ws.Murmur) bool {
		switch out {
		case "":
			murmurRow(w, m)
			w.Flush()
		case "json":
			b, _ := json.Marshal(m)
			fmt.Println(string(b))
		default:
			fmt.Println("---")
			printDoc(cmd, m)
		}
		return true
	})
	if err != nil {
		exitErr("watching murmurs", err)
	}
}

var murmursGetCmd = &cobra.Command{
	Use:               "get <id>",
	Aliases:           []string{"g"},
	Short:             "Show a murmur",
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: completeMurmurIDs,
	Run: func(cmd *cobra.Command, args []string) {
		m, err := memoClient().GetMurmur(args[0])
		if err != nil {
			exitErr("getting murmur", err)
		}
		printDoc(cmd, m)
	},
}

// completeMurmurIDs is the latest murmurs' ids, with what each said.
func completeMurmurIDs(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	if len(args) != 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	items, err := memoClient().ListMurmurs(client.MurmurQuery{Limit: 50})
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	out := make([]string, 0, len(items))
	for _, m := range items {
		if strings.HasPrefix(m.Metadata.ID, toComplete) {
			out = append(out, m.Metadata.ID+"\t"+clip(partyText(m.Spec.From)+": "+m.Spec.Text, 50))
		}
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

var murmursCreateCmd = &cobra.Command{
	Use:     "create [-f murmur.yaml|-] [--to <want>] [--text …] [--url …]",
	Aliases: []string{"c", "say"},
	Short:   "Say a murmur from outside to a want (-f a Murmur document, or --to and --text)",
	Args:    cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		var m ws.Murmur
		if path, _ := cmd.Flags().GetString("file"); path != "" {
			if err := readDocFile(path, &m); err != nil {
				exitErr("reading murmur", err)
			}
		}
		c := memoClient()
		if to, _ := cmd.Flags().GetString("to"); to != "" {
			m.Spec.To = &ws.MurmurParty{Kind: ws.MurmurPartyWant, ID: to}
		}
		if m.Spec.To != nil && m.Spec.To.ID == "" && m.Spec.To.Name != "" {
			m.Spec.To.ID = m.Spec.To.Name
		}
		if m.Spec.To != nil && m.Spec.To.ID != "" {
			m.Spec.To.ID = resolveRef(c, m.Spec.To.ID) // a name, or an id
		}
		if text, _ := cmd.Flags().GetString("text"); text != "" {
			m.Spec.Text = text
		}
		if u, _ := cmd.Flags().GetString("url"); u != "" {
			m.Spec.URL = u
		}
		if m.Spec.From.Kind == "" {
			m.Spec.From = ws.MurmurParty{Kind: ws.MurmurPartyOutside, Name: "mywant CLI"}
		}
		kept, err := c.CreateMurmur(&m)
		if err != nil {
			exitErr("saying murmur", err)
		}
		if listOutput(cmd) {
			printDoc(cmd, kept)
			return
		}
		fmt.Println(kept.Metadata.ID)
	},
}

func partyText(p ws.MurmurParty) string {
	if p.Name != "" {
		return p.Name
	}
	return orDash(p.Kind)
}

func init() {
	f := murmursListCmd.Flags()
	f.String("from", "", "Said by this want (id or name), or Outside")
	f.String("to", "", "Said to this want (id or name)")
	f.StringP("type", "t", "", "Said by wants of this type (any-outside: from outside)")
	f.String("timing", "", "Said at this timing")
	f.String("since", "", "Said since this time (RFC3339)")
	f.String("want", "", "One want's murmurs (with --as)")
	f.String("as", "", "With --want: speaker (what it said) or hearer (what it heard); both when left out")
	_ = f.MarkHidden("want") // --from / --to say it; kept for scripts
	_ = f.MarkHidden("as")
	f.Int("limit", 0, "At most this many (default 100)")
	f.BoolP("watch", "w", false, "Each new murmur as it is said (Ctrl+C to stop)")
	f.StringP("output", "o", "", "yaml or json: the documents, not the table")
	murmursGetCmd.Flags().StringP("output", "o", "yaml", "yaml or json")
	cf := murmursCreateCmd.Flags()
	cf.StringP("file", "f", "", "A Murmur document (YAML or JSON), - for stdin")
	cf.String("to", "", "The want it is said to (name or id); none: every want that hears from outside")
	cf.String("text", "", "What is said")
	cf.String("url", "", "A link it carries")
	cf.StringP("output", "o", "", "yaml or json: print the murmur kept")
	MurmursCmd.AddCommand(murmursListCmd, murmursGetCmd, murmursCreateCmd)
}
