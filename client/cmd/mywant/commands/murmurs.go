package commands

import (
	"fmt"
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
	Aliases: []string{"ls"},
	Short:   "List murmurs, newest first",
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
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tFROM\tTO\tTIMINGS\tTEXT\tHEARD\tAGE")
		for _, m := range items {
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
		w.Flush()
	},
}

var murmursGetCmd = &cobra.Command{
	Use:   "get <id>",
	Short: "Show a murmur",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		m, err := memoClient().GetMurmur(args[0])
		if err != nil {
			exitErr("getting murmur", err)
		}
		printDoc(cmd, m)
	},
}

var murmursSayCmd = &cobra.Command{
	Use:   "say",
	Short: "Say a murmur from outside to a want (-f murmur.yaml, or --to and --text)",
	Args:  cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		var m ws.Murmur
		if path, _ := cmd.Flags().GetString("file"); path != "" {
			if err := readDocFile(path, &m); err != nil {
				exitErr("reading murmur", err)
			}
		}
		if to, _ := cmd.Flags().GetString("to"); to != "" {
			m.Spec.To = &ws.MurmurParty{Kind: ws.MurmurPartyWant, ID: to}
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
		kept, err := memoClient().SayMurmur(&m)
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

// partyText is a speaker as the table says it: its name, or its kind.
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
	f.String("type", "", "Said by wants of this type (any-outside: from outside)")
	f.String("timing", "", "Said at this timing")
	f.String("since", "", "Said since this time (RFC3339)")
	f.String("want", "", "One want's murmurs (with --as)")
	f.String("as", "", "With --want: speaker (what it said) or hearer (what it heard); both when left out")
	f.Int("limit", 0, "At most this many (default 100)")
	f.StringP("output", "o", "", "yaml or json: the documents, not the table")
	murmursGetCmd.Flags().StringP("output", "o", "yaml", "yaml or json")
	murmursSayCmd.Flags().StringP("file", "f", "", "A Murmur document (YAML or JSON), - for stdin")
	murmursSayCmd.Flags().String("to", "", "The want it is said to (id); none: every want that hears from outside")
	murmursSayCmd.Flags().String("text", "", "What is said")
	murmursSayCmd.Flags().String("url", "", "A link it carries")
	murmursSayCmd.Flags().StringP("output", "o", "", "yaml or json: print the murmur kept")
	MurmursCmd.AddCommand(murmursListCmd, murmursGetCmd, murmursSayCmd)
}
