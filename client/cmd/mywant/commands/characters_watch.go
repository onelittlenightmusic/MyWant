package commands

// characters_watch.go — characters as files (apply, export, import), and what
// one looks after (spec.watch): what sets it off (trigger), and when it may come
// and tell (watch).

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	ws "github.com/onelittlenightmusic/want-spec"
	"mywant/client"
)

// fileGiven reads -f: a file, or standard input for "-".
func fileGiven(cmd *cobra.Command) []byte {
	file, _ := cmd.Flags().GetString("file")
	var data []byte
	var err error
	if file == "-" {
		data, err = io.ReadAll(os.Stdin)
	} else {
		data, err = os.ReadFile(file)
	}
	if err != nil {
		exitErr("reading the document", err)
	}
	return data
}

var charactersApplyCmd = &cobra.Command{
	Use:   "apply -f <file>",
	Short: "Lay a Character document on the character it names, or make one",
	Long: `Lay a Character document (YAML or JSON; - for standard input) on the character
its metadata names, by id, else by name; with none of that name, one is made.
What it leaves out is left as it is, and null takes away.`,
	Example: `  mywant characters get キャディ > caddie.yaml   # change it, then
  mywant characters apply -f caddie.yaml`,
	Args: cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		ch, err := memoClient().ApplyCharacter(fileGiven(cmd))
		if err != nil {
			exitErr("applying the character", err)
		}
		fmt.Printf("%s\t%s\n", ch.Metadata.ID, ch.Metadata.Name)
	},
}

var charactersExportCmd = &cobra.Command{
	Use:   "export [<name-or-id>...]",
	Short: "Write characters (all, when none is named) as a CharacterList, in YAML",
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		var ids []string
		for _, ref := range args {
			ids = append(ids, findCharacter(c, ref).ID)
		}
		out, err := c.ExportCharacters(ids)
		if err != nil {
			exitErr("exporting characters", err)
		}
		fmt.Print(string(out))
	},
}

var charactersImportCmd = &cobra.Command{
	Use:   "import -f <file>",
	Short: "Read a CharacterList back in: one of an id already here is replaced, any other made",
	Args:  cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		ids, err := memoClient().ImportCharacters(fileGiven(cmd))
		if err != nil {
			exitErr("importing characters", err)
		}
		for _, id := range ids {
			fmt.Println(id)
		}
	},
}

var charactersTriggerCmd = &cobra.Command{
	Use:     "trigger",
	Aliases: []string{"triggers"},
	Short:   "What sets a character off by itself, to come and tell people something",
	Long: `A character can look after wants: when one of its triggers holds, it walks up to
the person on the board and tells them. When one holds, and what is said, is
written in the want type (a capability's tell); a character's triggers choose
which of them set it off. One is named <want type>#<capability>, or by the
capability alone when that is only one.`,
	Example: `  mywant characters trigger list                       # what there is to choose from
  mywant characters trigger add キャディ smartgolf_list_available#usual_slot
  mywant characters trigger list キャディ
  mywant characters trigger off キャディ usual_slot`,
}

func triggerName(a ws.CharacterTrigger) string { return a.WantType + "#" + a.Capability }

// triggersOf is a character and its triggers.
func triggersOf(c *client.Client, ref string) (client.Character, []ws.CharacterTrigger) {
	ch := findCharacter(c, ref)
	doc, err := c.CharacterDocument(ch.ID)
	if err != nil {
		exitErr("getting character", err)
	}
	if doc.Spec.Watch == nil {
		return ch, nil
	}
	return ch, doc.Spec.Watch.Triggers
}

// triggerNamed is which of names ref is: the whole name, or its capability when
// only one has it.
func triggerNamed(names []string, ref string) (int, error) {
	if i := slices.Index(names, ref); i >= 0 {
		return i, nil
	}
	found := -1
	for i, name := range names {
		if strings.HasSuffix(name, "#"+ref) {
			if found >= 0 {
				return -1, fmt.Errorf("%q is more than one: say %s or %s", ref, names[found], name)
			}
			found = i
		}
	}
	if found < 0 {
		if len(names) == 0 {
			return -1, fmt.Errorf("no %q: there is none", ref)
		}
		return -1, fmt.Errorf("no %q among %s", ref, strings.Join(names, ", "))
	}
	return found, nil
}

func namesOf(triggers []ws.CharacterTrigger) []string {
	names := make([]string, 0, len(triggers))
	for _, a := range triggers {
		names = append(names, triggerName(a))
	}
	return names
}

func printTriggers(triggers []ws.CharacterTrigger, tells []client.Tell) {
	if len(triggers) == 0 {
		fmt.Println("No triggers: it stays where it is.")
		return
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "TRIGGER\tENABLED\tDESCRIPTION")
	for _, a := range triggers {
		what := "(no such want type or capability on this server)"
		for _, t := range tells {
			if t.WantType == a.WantType && t.Capability == a.Capability {
				what = t.Description
			}
		}
		fmt.Fprintf(w, "%s\t%v\t%s\n", triggerName(a), a.On(), what)
	}
	w.Flush()
}

func tellsHere(c *client.Client) []client.Tell {
	tells, err := c.ListTells()
	if err != nil {
		exitErr("listing what a trigger can name", err)
	}
	return tells
}

// saveTriggers puts triggers in place of character id's, and shows them.
func saveTriggers(c *client.Client, id string, triggers []ws.CharacterTrigger) {
	if triggers == nil {
		triggers = []ws.CharacterTrigger{}
	}
	doc, err := c.SetCharacterWatch(id, map[string]any{"triggers": triggers})
	if err != nil {
		exitErr("changing its triggers", err)
	}
	printTriggers(doc.Spec.Watch.Triggers, tellsHere(c))
}

var charactersTriggerFireCmd = &cobra.Command{
	Use:   "fire <name-or-id>",
	Short: "Send it now to tell what its triggers hold, though it told it today: for trying one out",
	Example: `  mywant characters trigger fire DJ
  mywant characters trigger fire DJ --for Hero`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		ch := findCharacter(c, args[0])
		person, _ := cmd.Flags().GetString("for")
		if person != "" {
			person = findCharacter(c, person).ID
		}
		text, err := c.TellThemeNow(ch.ID, person)
		if err != nil {
			exitErr("sending it", err)
		}
		fmt.Printf("%s is on its way: %s\n", ch.Name, text)
	},
}

var charactersTriggerListCmd = &cobra.Command{
	Use:     "list [<name-or-id>]",
	Aliases: []string{"l", "ls"},
	Short:   "A character's triggers, in order; with none named, what there is to choose from",
	Args:    cobra.MaximumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		if len(args) == 1 {
			_, triggers := triggersOf(c, args[0])
			printTriggers(triggers, tellsHere(c))
			return
		}
		tells := tellsHere(c)
		if len(tells) == 0 {
			fmt.Println("No want type here has anything to tell (a capability with a tell).")
			return
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "TRIGGER\tDESCRIPTION\tSAYS")
		for _, t := range tells {
			fmt.Fprintf(w, "%s#%s\t%s\t%s\n", t.WantType, t.Capability, t.Description, t.Say)
		}
		w.Flush()
	},
}

var charactersTriggerAddCmd = &cobra.Command{
	Use:   "add <name-or-id> <want type>#<capability>...",
	Short: "Give a character a trigger, after the rest (--first: before them)",
	Args:  cobra.MinimumNArgs(2),
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		ch, triggers := triggersOf(c, args[0])
		tells := tellsHere(c)
		var names []string
		for _, t := range tells {
			names = append(names, t.WantType+"#"+t.Capability)
		}
		var added []ws.CharacterTrigger
		for _, ref := range args[1:] {
			i, err := triggerNamed(names, ref)
			if err != nil {
				exitErr("adding", err)
			}
			a := ws.CharacterTrigger{WantType: tells[i].WantType, Capability: tells[i].Capability}
			if slices.Contains(namesOf(append(triggers, added...)), triggerName(a)) {
				exitErr("adding", fmt.Errorf("%s has %s already", ch.Name, triggerName(a)))
			}
			off, _ := cmd.Flags().GetBool("off")
			on := !off
			a.Enabled = &on
			added = append(added, a)
		}
		if first, _ := cmd.Flags().GetBool("first"); first {
			triggers = append(added, triggers...)
		} else {
			triggers = append(triggers, added...)
		}
		saveTriggers(c, ch.ID, triggers)
	},
}

// changeTriggers is a command that changes those named of a character's triggers.
func changeTriggers(use, short string, change func(triggers []ws.CharacterTrigger, i int) []ws.CharacterTrigger) *cobra.Command {
	return &cobra.Command{
		Use:   use + " <name-or-id> <want type>#<capability>...",
		Short: short,
		Args:  cobra.MinimumNArgs(2),
		Run: func(cmd *cobra.Command, args []string) {
			c := memoClient()
			ch, triggers := triggersOf(c, args[0])
			for _, ref := range args[1:] {
				i, err := triggerNamed(namesOf(triggers), ref)
				if err != nil {
					exitErr("changing the triggers of "+ch.Name, err)
				}
				triggers = change(triggers, i)
			}
			saveTriggers(c, ch.ID, triggers)
		},
	}
}

func turnTrigger(on bool) func([]ws.CharacterTrigger, int) []ws.CharacterTrigger {
	return func(triggers []ws.CharacterTrigger, i int) []ws.CharacterTrigger {
		triggers[i].Enabled = &on
		return triggers
	}
}

var charactersWatchCmd = &cobra.Command{
	Use:   "watch <name-or-id> [--hours 7-22] [--per-day 3] [--beside <want type>]",
	Short: "When a character may come and tell, and where it stands; with nothing given, shown",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		ch := findCharacter(c, args[0])
		watch := map[string]any{}
		for flag, field := range map[string]string{"hours": "hours", "beside": "beside"} {
			if cmd.Flags().Changed(flag) {
				watch[field], _ = cmd.Flags().GetString(flag)
			}
		}
		if cmd.Flags().Changed("per-day") {
			watch["perDay"], _ = cmd.Flags().GetInt("per-day")
		}
		var doc *ws.Character
		var err error
		if len(watch) > 0 {
			doc, err = c.SetCharacterWatch(ch.ID, watch)
		} else {
			doc, err = c.CharacterDocument(ch.ID)
		}
		if err != nil {
			exitErr("watch", err)
		}
		if doc.Spec.Watch == nil {
			fmt.Printf("%s looks after nothing.\n", ch.Name)
			return
		}
		from, to := doc.Spec.Watch.Between()
		fmt.Printf("hours:   %d-%d\nper day: %d\nbeside:  %s\n\n", from, to, doc.Spec.Watch.Most(), orDash(doc.Spec.Watch.Beside))
		printTriggers(doc.Spec.Watch.Triggers, tellsHere(c))
	},
}

func init() {
	for _, cmd := range []*cobra.Command{charactersApplyCmd, charactersImportCmd} {
		cmd.Flags().StringP("file", "f", "", "The document (- for standard input)")
		_ = cmd.MarkFlagRequired("file")
	}
	charactersTriggerAddCmd.Flags().Bool("off", false, "Add it turned off")
	charactersTriggerAddCmd.Flags().Bool("first", false, "Before the rest: the first worth telling is told")
	charactersTriggerFireCmd.Flags().String("for", "", "The person it goes to (default: whoever moved last on the board)")
	charactersTriggerCmd.AddCommand(charactersTriggerFireCmd)
	charactersTriggerCmd.AddCommand(charactersTriggerListCmd, charactersTriggerAddCmd,
		changeTriggers("on", "Turn a trigger on", turnTrigger(true)),
		changeTriggers("off", "Turn it off, kept in its place", turnTrigger(false)),
		changeTriggers("remove", "Take it away", func(triggers []ws.CharacterTrigger, i int) []ws.CharacterTrigger {
			return slices.Delete(triggers, i, i+1)
		}))
	wf := charactersWatchCmd.Flags()
	wf.String("hours", "", "The hours it comes between, e.g. 7-22")
	wf.Int("per-day", 0, "How many things a day at most it tells one person")
	wf.String("beside", "", "The want type it stands beside when it has stood nowhere yet")
	CharactersCmd.AddCommand(charactersApplyCmd, charactersExportCmd, charactersImportCmd, charactersTriggerCmd, charactersWatchCmd)
}
