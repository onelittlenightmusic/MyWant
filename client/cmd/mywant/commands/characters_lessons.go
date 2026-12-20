package commands

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	mywant "mywant/client"
)

// What a person teaches a character: kept in their bond with its mouth and
// given to its mind, whatever model it is, when it fits what they say.
var (
	lessonsFor      string
	lessonsQuery    string
	teachText       string
	teachWhy        string
	teachID         string
	teachTags       []string
	teachFromMemory string
)

var charactersTeachCmd = &cobra.Command{
	Use:   "teach <name-or-id>",
	Short: "Teach a character something to keep (--text), or every memory file in a folder (--from-memory)",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		ch := findCharacter(c, args[0])
		person := lessonsPerson(c)
		var lessons []mywant.Lesson
		switch {
		case teachFromMemory != "":
			ls, err := memoryLessons(teachFromMemory)
			if err != nil {
				exitErr("reading memory", err)
			}
			lessons = ls
		case strings.TrimSpace(teachText) != "":
			lessons = []mywant.Lesson{{ID: teachID, Text: teachText, Why: teachWhy, Tags: teachTags, Source: "said"}}
		default:
			exitErr("teaching", fmt.Errorf("give --text or --from-memory"))
		}
		for _, l := range lessons {
			kept, err := c.TeachCharacter(ch.ID, person, l)
			if err != nil {
				exitErr("teaching "+l.ID, err)
			}
			fmt.Printf("taught %s: %s\n", ch.Name, kept.ID)
		}
	},
}

var charactersLessonsCmd = &cobra.Command{
	Use:   "lessons <name-or-id>",
	Short: "What a person taught a character (-q: only those these words would give its mind)",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		ch := findCharacter(c, args[0])
		who, ls, err := c.CharacterLessons(ch.ID, lessonsPerson(c), lessonsQuery)
		if err != nil {
			exitErr("reading lessons", err)
		}
		if len(ls) == 0 {
			fmt.Printf("Nothing %s taught %s%s.\n", who, ch.Name, map[bool]string{true: " that fits", false: ""}[lessonsQuery != ""])
			return
		}
		for _, l := range ls {
			text := strings.ReplaceAll(strings.TrimSpace(l.Text), "\n", " ")
			if r := []rune(text); len(r) > 90 {
				text = string(r[:90]) + "…"
			}
			fmt.Printf("%s\t%s\n", l.ID, text)
		}
	},
}

var charactersForgetCmd = &cobra.Command{
	Use:   "forget <name-or-id> <lesson>",
	Short: "Let a character forget something a person taught it",
	Args:  cobra.ExactArgs(2),
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		ch := findCharacter(c, args[0])
		if err := c.ForgetLesson(ch.ID, lessonsPerson(c), args[1]); err != nil {
			exitErr("forgetting", err)
		}
		fmt.Printf("%s forgot %s\n", ch.Name, args[1])
	},
}

var answersCount int

var charactersAnswersCmd = &cobra.Command{
	Use:   "answers <name-or-id>",
	Short: "Every answer a character's mind gave, kept as its context whatever model (-q: those a turn on these words is given)",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		ch := findCharacter(c, args[0])
		as, total, err := c.CharacterAnswers(ch.ID, lessonsQuery, answersCount)
		if err != nil {
			exitErr("reading answers", err)
		}
		fmt.Printf("%d kept\n", total)
		for _, a := range as {
			who := a.From
			if who == "" {
				who = "board"
			}
			fmt.Printf("%s  %s  %s「%s」→「%s」\n", a.At, a.Mind, who, oneLine(a.Said, 50), oneLine(a.Answer, 70))
		}
	},
}

var mindParams []string

var charactersMindCmd = &cobra.Command{
	Use:   "mind <name-or-id> <mind|none>",
	Short: "Change the model that answers for a character — what it answered and was taught goes on with the new one",
	Args:  cobra.ExactArgs(2),
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		ch := findCharacter(c, args[0])
		agent := args[1]
		if agent == "none" {
			agent = ""
		}
		params := map[string]any{}
		for _, kv := range mindParams {
			k, v, ok := strings.Cut(kv, "=")
			if !ok {
				exitErr("--param", fmt.Errorf("%q is not key=value", kv))
			}
			params[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
		got, err := c.SetCharacterMind(ch.ID, agent, params)
		if err != nil {
			exitErr("changing the mind", err)
		}
		now := "none"
		if got.Mind != nil {
			now = got.Mind.Agent
		}
		fmt.Printf("%s now thinks with %s\n", ch.Name, now)
	},
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// lessonsPerson: --for as a character's id ("" — the server's: the one
// moving last).
func lessonsPerson(c *mywant.Client) string {
	if lessonsFor == "" {
		return ""
	}
	return findCharacter(c, lessonsFor).ID
}

// memoryLessons reads a memory folder (one fact a file, with frontmatter):
// each file a lesson, its name the id, its description and body the words.
// MEMORY.md, the index, is not one.
func memoryLessons(dir string) ([]mywant.Lesson, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.md"))
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	var out []mywant.Lesson
	for _, f := range files {
		if filepath.Base(f) == "MEMORY.md" {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		name, desc, body := frontmatter(string(data))
		if name == "" {
			name = strings.TrimSuffix(filepath.Base(f), ".md")
		}
		text := strings.TrimSpace(desc + "\n" + body)
		if text == "" {
			continue
		}
		out = append(out, mywant.Lesson{ID: name, Text: text, Source: "memory:" + filepath.Base(f)})
	}
	return out, nil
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

func init() {
	for _, c := range []*cobra.Command{charactersTeachCmd, charactersLessonsCmd, charactersForgetCmd} {
		c.Flags().StringVar(&lessonsFor, "for", "", "the person who taught it (a character's name or id; default: the one moving last)")
	}
	charactersTeachCmd.Flags().StringVar(&teachText, "text", "", "what to keep")
	charactersTeachCmd.Flags().StringVar(&teachWhy, "why", "", "why")
	charactersTeachCmd.Flags().StringVar(&teachID, "id", "", "its name (teaching it again under the same name replaces it)")
	charactersTeachCmd.Flags().StringSliceVar(&teachTags, "tag", nil, "what it is about (repeatable)")
	charactersTeachCmd.Flags().StringVar(&teachFromMemory, "from-memory", "", "a memory folder: every *.md in it (but MEMORY.md) becomes a lesson")
	charactersLessonsCmd.Flags().StringVarP(&lessonsQuery, "query", "q", "", "only the lessons these words would give its mind")
	charactersAnswersCmd.Flags().StringVarP(&lessonsQuery, "query", "q", "", "only the answers a turn on these words is given")
	charactersAnswersCmd.Flags().IntVarP(&answersCount, "number", "n", 20, "how many of the latest")
	charactersMindCmd.Flags().StringArrayVar(&mindParams, "param", nil, "the mind's parameter, key=value (model=gemma4:12b, cwd=~/work/repo …)")
	CharactersCmd.AddCommand(charactersTeachCmd, charactersLessonsCmd, charactersForgetCmd, charactersAnswersCmd, charactersMindCmd)
}
