package types

import (
	"context"
	"strings"

	. "mywant/engine/core"
)

// The one place a command from the robot is judged (the agent only asks: Broker.swift,
// readReply): not a command → refused; read/change → run; destroy → written down for a
// person's yes (answerPending). The model is never asked whether the person agreed.

// fmEveryCommand is the whole CLI, destroying included, indexed by path.
//
// Not freeGoalCatalogue: that one is the goal loop's menu and leaves out what
// cannot be undone, because the loop is never allowed to choose it. Here the
// destructive commands have to be recognised — refusing them as unknown would
// tell the model to go and find another way to delete something.
var fmEveryCache map[string]freeGoalCommand

func fmEveryCommand() (map[string]freeGoalCommand, error) {
	if fmEveryCache != nil {
		return fmEveryCache, nil
	}
	all, err := freeGoalAllCommands()
	if err != nil {
		return nil, err
	}
	every := make(map[string]freeGoalCommand, len(all))
	for _, c := range all {
		if c.Path != "" {
			every[c.Path] = c
		}
	}
	fmEveryCache = every
	return every, nil
}

// fmBrokerRun carries out one command the agent asked for, or says why it did
// not. `request` is what the person actually said, which is what a misspelled
// name is checked against.
func fmBrokerRun(ctx context.Context, want *Want, request, command string, args []string) (ran, ok bool, output string) {
	catalogue, err := fmEveryCommand()
	if err != nil {
		return false, false, "NOT RUN — mywant could not read its own command list."
	}
	entry, known := catalogue[command]
	if !known {
		return false, false, "NOT RUN — mywant has no command '" + command + "'. " +
			"Choose one from the list you were given."
	}

	// The command's own name, handed back as its argument.
	//
	// The model writes the whole line into `args` often enough that
	// `mywant wants list wants list` is a normal sight. The CLI shrugs at the
	// extra words, so it went unnoticed — until a command that takes a name got
	// its own name as the name and looked for a want called "wants".
	args = fmDropEcho(command, args)

	// The board's own spelling, when the argument is a near miss for it.
	//
	// Asked to delete "NakanoのWeather" the model wrote "Nakanoのweather", and a
	// confirmation was offered for a want that does not exist: the person would
	// have said yes to nothing. Corrected rather than refused, since the
	// difference is usually a capital — and left alone when nothing matches,
	// because an id is a perfectly good thing to name and is on no such list.
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		if name := fmBoardName(args[0]); name != "" {
			args = append([]string{name}, args[1:]...)
		}
	}
	sentence := strings.TrimSpace("mywant " + command + " " + strings.Join(args, " "))

	// Nothing named, nothing to offer: asked to confirm "delete a want", the
	// person has no way to know which, and neither has this. Said before
	// anything is written down, so a confirmation for a command that names
	// nothing never reaches the screen.
	if entry.Risk == "destroy" && strings.ContainsAny(entry.Use, "<[") && len(args) == 0 {
		return false, false, "NOT RUN — '" + command + "' has to be told which one, and `args` was empty. " +
			"Look the name up with 'board' if you do not have it, then call '" + command + "' again with " +
			"`args` holding that name alone."
	}

	if entry.Risk == "destroy" {
		// Written down, not run. What waits is a sentence a person can read
		// and agree to, which is the only form of consent worth having.
		//
		// One key: what the board's confirmation overlay shows IS what a yes
		// carries out: the sentence on the screen and the sentence that runs
		// have one author.
		want.SetCurrent("pending_command", sentence)
		RecordCCActivity(want, CCActivityNote, truncateRunes(sentence, 90))
		want.StoreLog("[FM_BROKER] waiting for a yes: %s", sentence)
		// Worded so it cannot be read as a failure. "It cannot be undone" came
		// back to the person as "the want cannot be deleted" — the model
		// paraphrased a warning into an impossibility, and the person believed
		// it and stopped.
		return false, false, "NOT RUN, and nothing failed. A person is being asked first. " +
			"Tell them, in their language, that `" + sentence + "` is waiting and that it is permanent. " +
			"Do not say it failed, do not say it is impossible, and do not ask them to repeat themselves — " +
			"their answer arrives by itself."
	}

	RecordCCActivity(want, CCActivityTool, truncateRunes(sentence, 90))
	text, failed := freeGoalRunArgv(ctx, command, args)
	want.StoreLog("[FM_BROKER] ran %s -> %s", sentence, truncateRunes(text, 120))
	return true, !failed, text
}

// fmBoardName is what the board calls something, when it calls anything that.
//
// Exactly first, then ignoring case — "Nakanoのweather" and "NakanoのWeather"
// are the same want and only one of them exists — then by containment, which
// catches a name given in part. Empty when nothing is close enough: the
// argument then stands as the model wrote it.
func fmBoardName(given string) string {
	wanted := strings.TrimSpace(given)
	if wanted == "" {
		return ""
	}
	names := freeGoalBoardNames()
	for _, name := range names {
		if name == wanted {
			return name
		}
	}
	for _, name := range names {
		if strings.EqualFold(name, wanted) {
			return name
		}
	}
	var near []string
	lower := strings.ToLower(wanted)
	for _, name := range names {
		if name == "" {
			continue
		}
		if strings.Contains(strings.ToLower(name), lower) || strings.Contains(lower, strings.ToLower(name)) {
			near = append(near, name)
		}
	}
	if len(near) == 1 {
		return near[0]
	}
	return ""
}

// fmDropEcho takes the command's own words back off the front of its arguments.
func fmDropEcho(command string, args []string) []string {
	if len(args) == 0 {
		return args
	}
	// The whole path written as one argument, or word by word.
	if len(args) == 1 && strings.TrimSpace(args[0]) == command {
		return nil
	}
	words := strings.Fields(command)
	if len(args) < len(words) {
		return args
	}
	for i, word := range words {
		if args[i] != word {
			return args
		}
	}
	return args[len(words):]
}
