package commands

import (
	"fmt"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	ws "github.com/onelittlenightmusic/want-spec"
	"mywant/client"
)

// CharactersCmd is the characters: who is on the board, and what answers for
// each (their mind — an agent, chosen when they are made).
var CharactersCmd = &cobra.Command{
	Use:     "characters",
	Aliases: []string{"character", "chars"},
	Short:   "Characters and their minds — who answers what is said to them",
	Long: `A character is a face and a mouth. What answers what is said to them is
their mind: an agent their mouth requires, chosen when they are made — a
capability labelled mind (mywant characters minds), e.g. mind_claude_code,
Claude Code over the Agent Client Protocol. A character with none is a person:
what is said to them is kept, and nobody answers.

A character is one document (kind: Character — metadata, spec, status): what
get shows, apply takes and the server keeps. One can look after wants, and
come to tell people what is worth telling (trigger, watch).`,
}

// findCharacter is a character's id from its id or its name.
func findCharacter(c *client.Client, ref string) client.Character {
	all, err := c.ListCharacters()
	if err != nil {
		exitErr("listing characters", err)
	}
	for _, ch := range all {
		if ch.ID == ref {
			return ch
		}
	}
	for _, ch := range all {
		if strings.EqualFold(ch.Name, ref) {
			return ch
		}
	}
	exitErr("finding character", fmt.Errorf("no character %q", ref))
	return client.Character{}
}

func mindText(m *client.CharacterMind) string {
	if m == nil || m.Agent == "" {
		return "-"
	}
	return m.Agent
}

// mindFromFlags is the mind --mind and --param say; nil when --mind is none.
func mindFromFlags(cmd *cobra.Command, flag string) *client.CharacterMind {
	t, _ := cmd.Flags().GetString(flag)
	if t == "" {
		return nil
	}
	m := &client.CharacterMind{Agent: t}
	params, _ := cmd.Flags().GetStringArray("param")
	for _, kv := range params {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			exitErr("reading --param", fmt.Errorf("%q is not key=value", kv))
		}
		if m.Params == nil {
			m.Params = map[string]any{}
		}
		m.Params[k] = v
	}
	return m
}

type characterList struct {
	APIVersion string         `json:"apiVersion" yaml:"apiVersion"`
	Kind       string         `json:"kind" yaml:"kind"`
	Items      []ws.Character `json:"items" yaml:"items"`
}

var charactersListCmd = &cobra.Command{
	Use:     "list",
	Aliases: []string{"l", "ls"},
	Short:   "List characters and their minds",
	Args:    cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		if listOutput(cmd) {
			docs, err := memoClient().CharacterDocuments()
			if err != nil {
				exitErr("listing characters", err)
			}
			printDoc(cmd, characterList{ws.ResourceAPIVersion, ws.ListKind(ws.CharacterKind), docs})
			return
		}
		all, err := memoClient().ListCharacters()
		if err != nil {
			exitErr("listing characters", err)
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tNAME\tAVATAR\tMIND")
		for _, ch := range all {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", ch.ID, ch.Name, orDash(ch.Avatar), mindText(ch.Mind))
		}
		w.Flush()
	},
}

var charactersGetCmd = &cobra.Command{
	Use:     "get <name-or-id>",
	Aliases: []string{"g"},
	Short:   "Show a character, as the document apply takes",
	Args:    cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		ch, err := c.CharacterDocument(findCharacter(c, args[0]).ID)
		if err != nil {
			exitErr("getting character", err)
		}
		printDoc(cmd, ch)
	},
}

var charactersCreateCmd = &cobra.Command{
	Use:     "create --name <name> [--avatar 🧙] [--color #6366f1] [--mind <mind> --param k=v ...]",
	Aliases: []string{"c"},
	Short:   "Make a character, with a mind when given",
	Long: `Make a character. --mind gives them one (mywant characters minds) — it is
theirs for good — and --param what it is started with:

  mywant characters create --name Coder --avatar 🤖 --mind mind_claude_code \
    --param cwd=~/work/repo [--param mode=default]

An ACP mind's params: command (the agent to start), cwd, mode (the agent's
session mode; default asks leave before it changes or runs anything).`,
	Args: cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		name, _ := cmd.Flags().GetString("name")
		if name == "" {
			exitErr("making character", fmt.Errorf("--name is required"))
		}
		avatar, _ := cmd.Flags().GetString("avatar")
		color, _ := cmd.Flags().GetString("color")
		doc := ws.Character{APIVersion: ws.ResourceAPIVersion, Kind: ws.CharacterKind}
		doc.Metadata.Name = name
		doc.Spec.Avatar, doc.Spec.Color = avatar, color
		if m := mindFromFlags(cmd, "mind"); m != nil {
			doc.Spec.Mind = &ws.CharacterMind{Agent: m.Agent, Params: m.Params}
		}
		labels, _ := cmd.Flags().GetStringArray("label")
		for _, kv := range labels {
			k, v, ok := strings.Cut(kv, "=")
			if !ok || k == "" {
				exitErr("reading --label", fmt.Errorf("%q is not key=value", kv))
			}
			if doc.Metadata.Labels == nil {
				doc.Metadata.Labels = map[string]string{}
			}
			doc.Metadata.Labels[k] = v
		}
		ch, err := memoClient().CreateCharacter(doc)
		if err != nil {
			exitErr("making character", err)
		}
		if listOutput(cmd) {
			printDoc(cmd, ch)
			return
		}
		mind := "-"
		if ch.Spec.Mind != nil {
			mind = ch.Spec.Mind.Agent
		}
		fmt.Printf("%s\t%s\t%s\n", ch.Metadata.ID, ch.Metadata.Name, mind)
	},
}

var charactersMindsCmd = &cobra.Command{
	Use:   "minds",
	Short: "List what a character's mind can be (the capabilities labelled mind)",
	Args:  cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		minds, err := memoClient().ListMinds()
		if err != nil {
			exitErr("listing minds", err)
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "MIND\tPROTOCOL\tDESCRIPTION")
		for _, m := range minds {
			fmt.Fprintf(w, "%s\t%s\t%s\n", m.Name, m.Labels["mind"], m.Description)
		}
		w.Flush()
	},
}

var charactersOffersFor string

var charactersOffersCmd = &cobra.Command{
	Use:   "offers <name-or-id>",
	Short: "What a character may offer a person, from their story with the wants (rules; its model says whether and how)",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		ch := findCharacter(c, args[0])
		person := charactersOffersFor
		if person != "" {
			person = findCharacter(c, person).ID
		}
		who, offers, err := c.CharacterOffers(ch.ID, person)
		if err != nil {
			exitErr("reading offers", err)
		}
		if len(offers) == 0 {
			fmt.Printf("Nothing to offer %s.\n", who)
			return
		}
		fmt.Printf("For %s:\n", who)
		for _, o := range offers {
			fmt.Printf("- %s\n  %s\n", o.Text, o.Ask)
		}
	},
}

var charactersDeleteCmd = &cobra.Command{
	Use:     "delete <name-or-id>",
	Aliases: []string{"d", "rm"},
	Short:   "Remove a character",
	Args:    cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		ch := findCharacter(c, args[0])
		if err := c.DeleteCharacter(ch.ID); err != nil {
			exitErr("removing character", err)
		}
		fmt.Printf("%s removed\n", ch.Name)
	},
}

// charactersLabelCmd sets and removes a character's labels, as `wants label`
// does a want's — among them its settings: ask-before-change=false lets its
// mind change wants without asking the person first.
var charactersLabelCmd = &cobra.Command{
	Use:   "label <name-or-id> [key=value]... [--remove key]...",
	Short: "Set and remove a character's labels (ask-before-change=false, …)",
	Example: `  mywant characters label Claude ask-before-change=false   # its mind changes wants without asking
  mywant characters label Claude --remove ask-before-change  # it asks again (the default)`,
	Args: cobra.MinimumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		remove, _ := cmd.Flags().GetStringArray("remove")
		if len(args) < 2 && len(remove) == 0 {
			exitErr("labelling", fmt.Errorf("say key=value or --remove key"))
		}
		c := memoClient()
		ch := findCharacter(c, args[0])
		for _, kv := range args[1:] {
			k, v, ok := strings.Cut(kv, "=")
			if !ok || k == "" {
				exitErr("labelling", fmt.Errorf("write key=value (got %q)", kv))
			}
			if err := c.SetCharacterLabel(ch.ID, k, v); err != nil {
				exitErr("labelling", err)
			}
			fmt.Printf("%s=%s\n", k, v)
		}
		for _, k := range remove {
			if err := c.RemoveCharacterLabel(ch.ID, k); err != nil {
				exitErr("labelling", err)
			}
			fmt.Printf("-%s\n", k)
		}
	},
}

func init() {
	charactersLabelCmd.Flags().StringArray("remove", nil, "A label to take off (repeatable)")
	charactersListCmd.Flags().StringP("output", "o", "", "yaml or json: the documents, not the table")
	charactersGetCmd.Flags().StringP("output", "o", "yaml", "yaml or json")
	cf := charactersCreateCmd.Flags()
	cf.String("name", "", "The character's name")
	cf.String("avatar", "", "An emoji")
	cf.String("color", "", "A hex colour")
	cf.String("mind", "", "Its mind, for good (mywant characters minds)")
	cf.StringArray("param", nil, "The mind's parameter, key=value (repeatable)")
	cf.StringArray("label", nil, "A label, key=value (repeatable)")
	cf.StringP("output", "o", "", "yaml or json: print the character made")
	charactersOffersCmd.Flags().StringVar(&charactersOffersFor, "for", "", "the person (a character's name or id; default: the one moving last)")
	CharactersCmd.AddCommand(charactersListCmd, charactersGetCmd, charactersCreateCmd, charactersMindsCmd, charactersOffersCmd, charactersLabelCmd, charactersDeleteCmd)
}
