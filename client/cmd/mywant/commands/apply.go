package commands

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"mywant/client"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"gopkg.in/yaml.v3"
)

// apply / get / delete, as kubectl's: each document goes where its kind lives
// on the server (GET /api/v1/kinds); the server lays it over the one there.

var ApplyCmd = &cobra.Command{
	Use:   "apply -f <file|dir|->",
	Short: "Apply documents of any kind: each laid over the one of its name, or made",
	Long: `Apply YAML or JSON documents (several in a file, "---" between them; a
directory's .yaml/.yml/.json files; - for standard input). Each goes where its
kind lives: Want, WantType, Recipe, Thing, Constellation, Character,
CharacterSkill, Agent, Capability.

Each is laid over the one there of its id, else its name: a field written is
put, a field left out is kept, a field written null is taken away, a list is
put whole. status is not applied. When nothing would change, nothing is
written. With none there, one is made.

Murmur, Act and Plan are made once and never changed: apply refuses them and
says what to use instead (murmurs create -f, acts create -f, plans create -f).`,
	Example: `  mywant get want my-golf -o yaml > golf.yaml   # change it, then
  mywant apply -f golf.yaml
  mywant apply -f ./board/ --dry-run
  cat caddie.yaml | mywant apply -f -`,
	Args: cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		docs := documentsGiven(cmd)
		kinds := kindsOf(c)
		dry, _ := cmd.Flags().GetBool("dry-run")
		failed := 0
		for _, d := range docs {
			k, err := applyableKind(kinds, d)
			if err == nil {
				var res client.ApplyResult
				if res, err = c.Apply(k, d, dry); err == nil {
					suffix := ""
					if dry {
						suffix = " (dry run)"
					}
					fmt.Printf("%s/%s %s%s\n", strings.ToLower(k.Kind), nameOr(res.Name, d.Key), res.Result, suffix)
					continue
				}
			}
			failed++
			fmt.Fprintf(os.Stderr, "%s (%s %s): %v\n", d.Source, d.Kind, d.Key, err)
		}
		if failed > 0 {
			os.Exit(1)
		}
	},
}

var GetCmd = &cobra.Command{
	Use:   "get <kind> <name-or-id>",
	Short: "Write one of any kind as a document, to change and apply again",
	Long: `Write the document of one of a kind, found by its name or id, as apply lays
a document over it: no status. <kind> is its name in any case, or where it
lives (want, Want, wants; wanttype, want-types; character; recipe; thing;
constellation; characterskill; agent; capability).`,
	Example: `  mywant get want my-golf > golf.yaml
  mywant get character キャディ -o json`,
	Args: cobra.ExactArgs(2),
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		k, ok := client.FindKind(kindsOf(c), args[0])
		if !ok {
			exitErr("finding the kind", fmt.Errorf("no kind %q: %s", args[0], kindNames(kindsOf(c))))
		}
		if !k.Applyable {
			exitErr("getting "+k.Kind, fmt.Errorf("%s", k.Instead))
		}
		doc, err := c.AppliedDocument(k, args[1])
		if err != nil {
			exitErr("getting "+k.Kind+" "+args[1], err)
		}
		if out, _ := cmd.Flags().GetString("output"); out == "json" {
			b, _ := json.MarshalIndent(doc, "", "  ")
			fmt.Println(string(b))
			return
		}
		b, err := yaml.Marshal(doc)
		if err != nil {
			exitErr("writing YAML", err)
		}
		fmt.Print(string(b))
	},
}

var DeleteCmd = &cobra.Command{
	Use:   "delete -f <file|dir|->",
	Short: "Delete what the documents in a file name — those only",
	Long: `Delete each one the documents name, by its id, else its name: only what is in
the file, nothing else. One not there is said, and the rest go on.`,
	Example: `  mywant delete -f golf.yaml`,
	Args:    cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		docs := documentsGiven(cmd)
		kinds := kindsOf(c)
		failed := 0
		for _, d := range docs {
			k, err := applyableKind(kinds, d)
			if err == nil {
				var name string
				if name, err = c.DeleteDocument(k, d); err == nil {
					fmt.Printf("%s/%s deleted\n", strings.ToLower(k.Kind), name)
					continue
				}
			}
			failed++
			fmt.Fprintf(os.Stderr, "%s (%s %s): %v\n", d.Source, d.Kind, d.Key, err)
		}
		if failed > 0 {
			os.Exit(1)
		}
	},
}

func init() {
	for _, cmd := range []*cobra.Command{ApplyCmd, DeleteCmd} {
		cmd.Flags().StringArrayP("file", "f", nil, "a file, a directory of them, or - for standard input (repeatable)")
		_ = cmd.MarkFlagRequired("file")
	}
	ApplyCmd.Flags().Bool("dry-run", false, "say what each would do, and do nothing")
	GetCmd.Flags().StringP("output", "o", "yaml", "yaml or json")
}

// applyableKind is where d goes — or why it does not.
func applyableKind(kinds map[string]client.KindInfo, d client.Document) (client.KindInfo, error) {
	k, ok := kinds[d.Kind]
	if !ok {
		return k, fmt.Errorf("the server knows no kind %q (%s)", d.Kind, kindNames(kinds))
	}
	if !k.Applyable {
		return k, fmt.Errorf("%s is not applied or deleted by a file: %s", d.Kind, k.Instead)
	}
	return k, nil
}

func kindsOf(c *client.Client) map[string]client.KindInfo {
	kinds, err := c.Kinds()
	if err != nil {
		exitErr("asking the server for its kinds ("+viper.GetString("server")+")", err)
	}
	return kinds
}

func kindNames(kinds map[string]client.KindInfo) string {
	var names []string
	for name, k := range kinds {
		if k.Applyable {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return "it applies " + strings.Join(names, ", ")
}

// documentsGiven reads every -f: files, directories (their .yaml, .yml, .json), -.
func documentsGiven(cmd *cobra.Command) []client.Document {
	files, _ := cmd.Flags().GetStringArray("file")
	var docs []client.Document
	read := func(data []byte, source string) {
		ds, err := client.ReadDocuments(data, source)
		if err != nil {
			exitErr("reading documents", err)
		}
		docs = append(docs, ds...)
	}
	for _, f := range files {
		if f == "-" {
			data, err := io.ReadAll(os.Stdin)
			if err != nil {
				exitErr("reading standard input", err)
			}
			read(data, "stdin")
			continue
		}
		info, err := os.Stat(f)
		if err != nil {
			exitErr("reading "+f, err)
		}
		paths := []string{f}
		if info.IsDir() {
			paths = nil
			entries, _ := os.ReadDir(f)
			for _, e := range entries {
				switch strings.ToLower(filepath.Ext(e.Name())) {
				case ".yaml", ".yml", ".json":
					if !e.IsDir() {
						paths = append(paths, filepath.Join(f, e.Name()))
					}
				}
			}
		}
		for _, p := range paths {
			data, err := os.ReadFile(p)
			if err != nil {
				exitErr("reading "+p, err)
			}
			read(data, p)
		}
	}
	if len(docs) == 0 {
		exitErr("reading documents", fmt.Errorf("no documents in %s", strings.Join(files, ", ")))
	}
	return docs
}

func nameOr(name, or string) string {
	if name != "" {
		return name
	}
	return or
}
