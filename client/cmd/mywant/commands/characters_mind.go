package commands

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

// The model that answers for a character, changed: its contexts go on
// (mywant contexts).
var mindParams []string

var charactersMindCmd = &cobra.Command{
	Use:   "mind <name-or-id> <mind|none>",
	Short: "Change the model that answers for a character — its contexts go on with the new one",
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

func init() {
	charactersMindCmd.Flags().StringArrayVar(&mindParams, "param", nil, "the mind's parameter, key=value (model=gemma4:12b, cwd=~/work/repo …)")
	CharactersCmd.AddCommand(charactersMindCmd)
}
