package commands

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"mywant/client"
)

// What a want remembers of the characters it has met: how often each came to
// it, looked at it, looked after it — the bond between them, grown and never
// let go (engine/server/want_context.go).
//
//	mywant wants context weather-28516              every character it knows
//	mywant wants context weather-28516 -c Claude    one bond, as its voice is handed it
var contextWantCmd = &cobra.Command{
	Use:               "context <name-or-id>",
	Short:             "Show what a want remembers of each character: visits, looks, care, and the bond between them",
	Args:              cobra.ExactArgs(1),
	ValidArgsFunction: completeWantIDs,
	Run: func(cmd *cobra.Command, args []string) {
		c := client.NewClient(viper.GetString("server"))
		character, _ := cmd.Flags().GetString("character")
		output, _ := cmd.Flags().GetString("output")
		if character != "" {
			character = resolveCharacter(c, character)
		}
		out, err := c.GetWantContext(resolveRef(c, args[0]), character)
		if err != nil {
			fmt.Printf("Error: %v\n", err)
			os.Exit(1)
		}
		if output == "json" || character != "" {
			data, _ := json.MarshalIndent(out, "", "  ")
			fmt.Println(string(data))
			return
		}
		fmt.Printf("%s (%v)\n", orDash(fmt.Sprint(out["name"])), out["type"])
		chars, _ := out["characters"].(map[string]any)
		if len(chars) == 0 {
			fmt.Println("  no one has come to it yet")
			return
		}
		ids := make([]string, 0, len(chars))
		for id := range chars {
			ids = append(ids, id)
		}
		score := func(id string) float64 {
			b, _ := chars[id].(map[string]any)
			f, _ := b["score"].(float64)
			return f
		}
		sort.Slice(ids, func(i, j int) bool { return score(ids[i]) > score(ids[j]) })
		for _, id := range ids {
			b, _ := chars[id].(map[string]any)
			who := id
			if n, ok := b["name"].(string); ok && n != "" {
				who = n + " (" + id + ")"
			}
			fmt.Printf("\n  %s — %v（%v）\n", who, b["stage_label"], b["stage"])
			fmt.Printf("    visits %v · looks %v · cares %v · notes %v · heard %v · together %v min\n",
				num(b["visits"]), num(b["looks"]), num(b["cares"]), num(b["notes"]), num(b["heard"]), num(b["time_together_min"]))
			fmt.Printf("    known %v days · away %v days", num(b["days_known"]), num(b["days_away"]))
			if p, ok := b["usual_part"].(string); ok && p != "" {
				fmt.Printf(" · usually %s", p)
			}
			fmt.Println()
			if shared, ok := b["shared"].([]any); ok && len(shared) > 0 {
				var says []string
				for _, s := range shared {
					if m, ok := s.(map[string]any); ok {
						says = append(says, fmt.Sprint(m["say"]))
					}
				}
				fmt.Printf("    moved by: %s\n", clip(strings.Join(says, " / "), 120))
			}
		}
	},
}

func num(v any) any {
	if v == nil {
		return 0
	}
	return v
}

func init() {
	contextWantCmd.Flags().StringP("character", "c", "", "one character's bond (id or name), as the want's voice is handed it")
	contextWantCmd.Flags().StringP("output", "o", "", "json for the whole context as the server tells it")
	WantsCmd.AddCommand(contextWantCmd)
}
