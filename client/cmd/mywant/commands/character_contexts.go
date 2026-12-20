package commands

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	client "mywant/client"
)

// A character's contexts: what it was told and what it answered, kept by the
// server for every turn — the character's, not the model's, so they go on
// when its mind is changed (mywant characters mind). One is in use; another
// can be made and put in use, as kubectl's are.
//
// The character is --character; without it, $MYWANT_CHARACTER (the one a mind
// runs as), as `mywant hear` does.

var ContextsCmd = &cobra.Command{
	Use:   "contexts",
	Short: "A character's contexts — what it was told and answered, kept whatever model answers (one in use)",
	Long: `A character's contexts: every turn its mind answers — what it was told,
what it answered, which mind, when — is kept in the context in use, and what
fits is given back to the mind with what is said next. They are the
character's: change its mind (mywant characters mind) and they go on.

The character is --character; with none, $MYWANT_CHARACTER (the character a
mind runs as).`,
}

var (
	contextsFromMemory string
	contextsFrom       string
	contextsQuery      string
	contextsCount      int
)

// contextCharacter: --character, else $MYWANT_CHARACTER, as a character id.
func contextCharacter(cmd *cobra.Command, c *client.Client) (string, string) {
	ch, _ := cmd.Flags().GetString("character")
	if ch == "" {
		ch = os.Getenv("MYWANT_CHARACTER")
	}
	if ch == "" {
		exitErr("choosing the character", fmt.Errorf("say --character"))
	}
	who := findCharacter(c, ch)
	return who.ID, who.Name
}

var contextsListCmd = &cobra.Command{
	Use:     "list",
	Aliases: []string{"ls"},
	Short:   "A character's contexts (* the one in use)",
	Args:    cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		id, _ := contextCharacter(cmd, c)
		_, list, err := c.ListContexts(id)
		if err != nil {
			exitErr("listing contexts", err)
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "CURRENT\tNAME\tENTRIES\tLAST")
		for _, x := range list {
			cur := ""
			if x.Current {
				cur = "*"
			}
			fmt.Fprintf(w, "%s\t%s\t%d\t%s\n", cur, x.Name, x.Entries, x.LastAt)
		}
		w.Flush()
	},
}

var contextsCreateCmd = &cobra.Command{
	Use:   "create <name>",
	Short: "Make a context (--from-memory: a memory folder read in, each file what was told it)",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		id, who := contextCharacter(cmd, c)
		entries := contextsMemoryEntries(c)
		if err := c.CreateContext(id, args[0], entries); err != nil {
			exitErr("making the context", err)
		}
		fmt.Printf("%s has context %s (%d read in)\n", who, args[0], len(entries))
	},
}

var contextsUseCmd = &cobra.Command{
	Use:   "use <name>",
	Short: "Put a context in use: the character goes on from it",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		id, who := contextCharacter(cmd, c)
		if err := c.UseContext(id, args[0]); err != nil {
			exitErr("using the context", err)
		}
		fmt.Printf("%s now uses %s\n", who, args[0])
	},
}

var contextsGetCmd = &cobra.Command{
	Use:   "get [name]",
	Short: "What a context holds, the latest first (-q: what a turn on these words is given); the one in use by default",
	Args:  cobra.MaximumNArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		id, _ := contextCharacter(cmd, c)
		name := ""
		if len(args) == 1 {
			name = args[0]
		} else {
			cur, _, err := c.ListContexts(id)
			if err != nil {
				exitErr("reading contexts", err)
			}
			name = cur
		}
		es, total, err := c.GetContext(id, name, contextsQuery, contextsCount)
		if err != nil {
			exitErr("reading the context", err)
		}
		fmt.Printf("%s: %d entries\n", name, total)
		for _, e := range es {
			who := e.From
			if who == "" {
				who = "board"
			}
			if e.Kind == "imported" {
				fmt.Printf("%s  read in  %s「%s」\n", e.At, who, oneLine(e.Said, 90))
				continue
			}
			fmt.Printf("%s  %s  %s「%s」→「%s」\n", e.At, e.Mind, who, oneLine(e.Said, 50), oneLine(e.Answer, 70))
		}
	},
}

var contextsImportCmd = &cobra.Command{
	Use:   "import <name> --from-memory <folder>",
	Short: "Read a memory folder into a context, each file what was told it",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		id, who := contextCharacter(cmd, c)
		if contextsFromMemory == "" {
			exitErr("reading in", fmt.Errorf("give --from-memory"))
		}
		n, err := c.ImportContext(id, args[0], contextsMemoryEntries(c))
		if err != nil {
			exitErr("reading in", err)
		}
		fmt.Printf("%s: %d read into %s\n", who, n, args[0])
	},
}

var contextsDeleteCmd = &cobra.Command{
	Use:   "delete <name>",
	Short: "Remove a context (the one in use goes back to default)",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		id, who := contextCharacter(cmd, c)
		if err := c.DeleteContext(id, args[0]); err != nil {
			exitErr("removing the context", err)
		}
		fmt.Printf("%s: %s removed\n", who, args[0])
	},
}

// contextsMemoryEntries: --from-memory read in, each file one entry (said by
// --from, a character, if given); none without it.
func contextsMemoryEntries(c *client.Client) []client.ContextEntryIn {
	if contextsFromMemory == "" {
		return nil
	}
	from := ""
	if contextsFrom != "" {
		from = findCharacter(c, contextsFrom).ID
	}
	files, err := filepath.Glob(filepath.Join(contextsFromMemory, "*.md"))
	if err != nil {
		exitErr("reading memory", err)
	}
	sort.Strings(files)
	var out []client.ContextEntryIn
	for _, f := range files {
		if filepath.Base(f) == "MEMORY.md" {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			exitErr("reading memory", err)
		}
		_, desc, body := frontmatter(string(data))
		text := strings.TrimSpace(desc + "\n" + body)
		if text == "" {
			continue
		}
		out = append(out, client.ContextEntryIn{Said: text, From: from, Source: "memory:" + filepath.Base(f)})
	}
	return out
}

// frontmatter: a memory file's name and description, and its body.
func frontmatter(s string) (name, desc, body string) {
	if !strings.HasPrefix(s, "---") {
		return "", "", s
	}
	rest := strings.TrimPrefix(s, "---")
	i := strings.Index(rest, "\n---")
	if i < 0 {
		return "", "", s
	}
	for _, line := range strings.Split(rest[:i], "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		switch strings.TrimSpace(k) {
		case "name":
			name = v
		case "description":
			desc = v
		}
	}
	return name, desc, strings.TrimSpace(rest[i+4:])
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func init() {
	for _, c := range []*cobra.Command{contextsListCmd, contextsCreateCmd, contextsUseCmd, contextsGetCmd, contextsImportCmd, contextsDeleteCmd} {
		c.Flags().String("character", "", "the character (name or id); default $MYWANT_CHARACTER")
	}
	for _, c := range []*cobra.Command{contextsCreateCmd, contextsImportCmd} {
		c.Flags().StringVar(&contextsFromMemory, "from-memory", "", "a memory folder: every *.md in it (but MEMORY.md) read in")
		c.Flags().StringVar(&contextsFrom, "from", "", "who told it what is read in (a character's name or id)")
	}
	contextsGetCmd.Flags().StringVarP(&contextsQuery, "query", "q", "", "only what a turn on these words is given")
	contextsGetCmd.Flags().IntVarP(&contextsCount, "number", "n", 20, "how many of the latest")
	ContextsCmd.AddCommand(contextsListCmd, contextsCreateCmd, contextsUseCmd, contextsGetCmd, contextsImportCmd, contextsDeleteCmd)
}
