package commands

import (
	"fmt"
	"os"
	"sort"
	"strings"

	ws "github.com/onelittlenightmusic/want-spec"
	"github.com/spf13/cobra"

	"mywant/client"
)

// What wants hear of each other — each want's spec.hear, the board's Hear —
// read and set from the command line. Nothing of its own is kept: an entry is
// one item of its hearer's spec.hear, written back with the rest of the want
// as it was.
//
// The hearer is a want (--want) or a character (--character: their mouth,
// chat-<id>, where what they hear is said to them, for a mind to answer); with
// neither, the character this runs as ($MYWANT_CHARACTER, a mind's own). Who
// is heard is a want type, a want (heard by its type: the nearest of it), or
// any-outside (what is shared from off the board).

var HearCmd = &cobra.Command{
	Use:   "hear",
	Short: "What wants and characters hear of each other (spec.hear)",
	Long: `What a want hears of the others: a want type (the nearest of it, at its
timings), or any-outside (what is shared from off the board). A character
hears through their mouth: what a want they hear says is said to them — for
a mind, to answer.

The hearer is --want or --character; with neither, $MYWANT_CHARACTER (the
character a mind runs as). Who is heard: a want type, a want (by its type), or
any-outside.`,
}

var hearListCmd = &cobra.Command{
	Use:     "list",
	Aliases: []string{"ls"},
	Short:   "What is heard, by every want and character (or the one named)",
	Example: `  mywant hear list
  mywant hear list --character Claude`,
	Args: cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		only := ""
		if hearerNamed(cmd) {
			only, _ = hearerOf(cmd, c)
		}
		resp, err := c.ListWants("", nil, nil, false, true)
		if err != nil {
			exitErr("listing wants", err)
		}
		names := characterMouthNames(c)
		var rows [][]string
		for _, w := range resp.Wants {
			if len(w.Spec.Hear) == 0 || (only != "" && w.Metadata.ID != only) {
				continue
			}
			hearer := w.Metadata.Name
			if n, ok := names[w.Metadata.ID]; ok {
				hearer = n + " (character)"
			}
			for _, h := range w.Spec.Hear {
				rows = append(rows, []string{hearer, h.Type, timingsText(h), fmt.Sprint(nearestOf(h))})
			}
		}
		if len(rows) == 0 {
			fmt.Println("Nothing is heard.")
			return
		}
		sort.SliceStable(rows, func(i, j int) bool { return rows[i][0] < rows[j][0] })
		fmt.Printf("%-32s %-24s %-24s %s\n", "HEARER", "HEARS", "TIMINGS", "NEAREST")
		for _, r := range rows {
			fmt.Printf("%-32s %-24s %-24s %s\n", r[0], r[1], r[2], r[3])
		}
	},
}

var hearGetCmd = &cobra.Command{
	Use:     "get <type|want|any-outside>",
	Short:   "How the hearer hears one type",
	Example: `  mywant hear get reminder --character Claude`,
	Args:    cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		id, name := hearerOf(cmd, c)
		typ := heardType(c, args[0])
		hear, err := c.WantHear(id)
		if err != nil {
			exitErr("reading", err)
		}
		for _, h := range hear {
			if h.Type == typ {
				printDoc(cmd, map[string]any{"hearer": name, "type": h.Type, "timings": h.Timings, "nearest": nearestOf(h)})
				return
			}
		}
		exitErr("reading", fmt.Errorf("%s does not hear %s", name, typ))
	},
}

var hearCreateCmd = &cobra.Command{
	Use:   "create <type|want|any-outside>",
	Short: "Hear a type (its timings joined to those already heard)",
	Example: `  mywant hear create reminder --character Claude        # a reminder going off is said to Claude
  mywant hear create transit_search --character Claude --timings answer,timed_out --nearest 2
  mywant hear create any-outside --want my-notes --timings photo
  mywant hear create my-golf-check --want golf-reminder  # the want's type (the nearest of it)`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		id, name := hearerOf(cmd, c)
		typ := heardType(c, args[0])
		timings, _ := cmd.Flags().GetStringSlice("timings")
		nearest, _ := cmd.Flags().GetInt("nearest")
		hear, err := c.WantHear(id)
		if err != nil {
			exitErr("reading", err)
		}
		entry, had := ws.HearSpec{Type: typ, Nearest: nearest}, false
		for i, h := range hear {
			if h.Type == typ {
				entry, had = h, true
				if nearest > 0 {
					entry.Nearest = nearest
				}
				hear = append(hear[:i], hear[i+1:]...)
				break
			}
		}
		// No timings named, or every one heard already: every timing. Else
		// the ones named, joined to those it hears.
		if len(timings) == 0 || (had && len(entry.Timings) == 0) {
			entry.Timings = nil
		} else {
			seen := map[string]bool{}
			for _, t := range entry.Timings {
				seen[t] = true
			}
			for _, t := range timings {
				if t = strings.TrimSpace(t); t != "" && !seen[t] {
					seen[t] = true
					entry.Timings = append(entry.Timings, t)
				}
			}
			sort.Strings(entry.Timings)
		}
		if err := c.SetWantHear(id, append(hear, entry)); err != nil {
			exitErr("writing", err)
		}
		fmt.Printf("%s hears %s (%s, nearest %d)\n", name, typ, timingsText(entry), nearestOf(entry))
	},
}

var hearDeleteCmd = &cobra.Command{
	Use:     "delete <type|want|any-outside>",
	Aliases: []string{"rm"},
	Short:   "Stop hearing a type",
	Example: `  mywant hear delete reminder --character Claude`,
	Args:    cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		id, name := hearerOf(cmd, c)
		typ := heardType(c, args[0])
		hear, err := c.WantHear(id)
		if err != nil {
			exitErr("reading", err)
		}
		for i, h := range hear {
			if h.Type == typ {
				if err := c.SetWantHear(id, append(hear[:i], hear[i+1:]...)); err != nil {
					exitErr("writing", err)
				}
				fmt.Printf("%s no longer hears %s\n", name, typ)
				return
			}
		}
		exitErr("deleting", fmt.Errorf("%s does not hear %s", name, typ))
	},
}

func hearerNamed(cmd *cobra.Command) bool {
	w, _ := cmd.Flags().GetString("want")
	ch, _ := cmd.Flags().GetString("character")
	return w != "" || ch != ""
}

// hearerOf is the hearer's want id, and its name to show: --want, the mouth of
// --character, or of $MYWANT_CHARACTER.
func hearerOf(cmd *cobra.Command, c *client.Client) (string, string) {
	w, _ := cmd.Flags().GetString("want")
	ch, _ := cmd.Flags().GetString("character")
	switch {
	case w != "" && ch != "":
		exitErr("choosing the hearer", fmt.Errorf("--want or --character, not both"))
	case w != "":
		return resolveRef(c, w), w
	case ch == "":
		ch = os.Getenv("MYWANT_CHARACTER")
	}
	if ch == "" {
		exitErr("choosing the hearer", fmt.Errorf("say --want or --character"))
	}
	who := findCharacter(c, ch)
	return resolveRef(c, "chat-"+who.ID), who.Name
}

// heardType is what spec.hear names for `ref`: any-outside, a want type, or
// a want's type.
func heardType(c *client.Client, ref string) string {
	if ref == ws.HearOutside || ref == "outside" {
		return ws.HearOutside
	}
	if types, err := c.ListWantTypes(); err == nil {
		for _, t := range types {
			if t.Name == ref {
				return ref
			}
		}
	}
	if id, err := c.ResolveWantID(ref); err == nil {
		if w, err := c.GetWant(id, false); err == nil && w.Metadata.Type != "" {
			return w.Metadata.Type
		}
	}
	exitErr("finding who is heard", fmt.Errorf("%q is not a want type, a want or %s", ref, ws.HearOutside))
	return ""
}

// characterMouthNames: each character's mouth (chat-<id>) by its id, to the
// character's name.
func characterMouthNames(c *client.Client) map[string]string {
	out := map[string]string{}
	all, err := c.ListCharacters()
	if err != nil {
		return out
	}
	for _, ch := range all {
		if id, err := c.ResolveWantID("chat-" + ch.ID); err == nil {
			out[id] = ch.Name
		}
	}
	return out
}

func timingsText(h ws.HearSpec) string {
	if len(h.Timings) == 0 {
		return "every timing"
	}
	return strings.Join(h.Timings, ",")
}

func nearestOf(h ws.HearSpec) int {
	if h.Nearest <= 0 {
		return 1
	}
	return h.Nearest
}

func init() {
	for _, cmd := range []*cobra.Command{hearListCmd, hearGetCmd, hearCreateCmd, hearDeleteCmd} {
		cmd.Flags().String("want", "", "The want that hears (name or id)")
		cmd.Flags().String("character", "", "The character that hears (name or id): their mouth")
	}
	hearGetCmd.Flags().StringP("output", "o", "yaml", "yaml or json")
	hearCreateCmd.Flags().StringSlice("timings", nil, "Which of its timings (comma-separated); none: every one")
	hearCreateCmd.Flags().Int("nearest", 0, "How many of the nearest of the type (default 1)")
	HearCmd.AddCommand(hearListCmd, hearGetCmd, hearCreateCmd, hearDeleteCmd)
}
