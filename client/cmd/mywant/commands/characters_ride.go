package commands

import (
	"fmt"

	"github.com/spf13/cobra"
)

var charactersRideCmd = &cobra.Command{
	Use:   "ride <name-or-id> <piggyback|sled|car|golf_cart>",
	Short: "Choose the vehicle a person rides with a character in (piggyback: on their shoulders)",
	Args:  cobra.ExactArgs(2),
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		ch := findCharacter(c, args[0])
		if _, err := c.SetCharacterRide(ch.ID, args[1]); err != nil {
			exitErr("changing the vehicle", err)
		}
		fmt.Printf("%s now carries people by %s\n", ch.Name, args[1])
	},
}

func init() { CharactersCmd.AddCommand(charactersRideCmd) }
