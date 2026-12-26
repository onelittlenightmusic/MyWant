package types

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	. "mywant/engine/core"
	"mywant/engine/usage"
)

// Working out what to do, here, where the board is.
//
// The on-device agent was being asked to do the whole job: understand the
// sentence, know the CLI, choose the order, fill the arguments, notice what
// came back, and stop at the right moment. It is a model with an 8k window and
// a hundred commands to choose from, and it showed: asked to delete one want it
// called `gui tile set` forty-eight times and then offered to drop a character.
//
// The knowledge it has that nothing here has is language. Everything else — the
// command list, what each one costs, what came back, whether to go on — belongs
// to this side, so that is where it lives now. The loop below asks the model one
// short question at a time ("what next?"), and every answer is checked against
// the CLI's own catalogue before anything runs.
//
// Three rules the loop keeps, all of them learned the hard way:
//
//   - A command that is not in the catalogue does not run. The model invents
//     plausible ones.
//   - A command that destroys is never run by this loop. It is written down and
//     the want waits for a person (phase: waiting_confirmation).
//   - The loop stops. max_steps, and a step whose command repeats the one before
//     it with the same arguments, both end it — a model that is stuck says the
//     same thing forever, cheerfully.

const freeGoalAgentName = "agent_free_goal"

func init() {
	RegisterWithInit(func() {
		RegisterDoAgent(freeGoalAgentName, executeFreeGoal)
	})
}

// freeGoalStep is one command and what it printed.
type freeGoalStep struct {
	Command string `json:"command"`
	Args    string `json:"args,omitempty"`
	Why     string `json:"why,omitempty"`
	Output  string `json:"output,omitempty"`
	Failed  bool   `json:"failed,omitempty"`
}

// freeGoalOutputLimit is how much of a command's output is kept and shown to
// the model. A want list is tens of KB; the model's whole world is 8k tokens.
const freeGoalOutputLimit = 1200

// freeGoalAsking puts one question to the model and, when the goal was asked
// to show its working, keeps it.
//
// Every question goes through here — the step question, the want type, the
// parameters, the offer — so "what did you actually send?" has one answer and
// not four places to look. Kept on the want rather than logged: the goal is
// the record of itself, and `mywant do --show-prompts` reads it back.
func freeGoalAsking(want *Want, agent *fmServer, label, prompt string, timeout time.Duration) (fmReply, error) {
	reply, err := agent.askPlain(prompt, "", timeout)
	if !GetCurrent(want, "show_prompts", false) {
		return reply, err
	}
	answer := reply.Text
	if err != nil {
		answer = "(no answer: " + err.Error() + ")"
	}
	prompts := GetCurrent(want, "prompts", []any{})
	want.SetCurrent("prompts", append(prompts, map[string]any{
		"asked":  label,
		"prompt": prompt,
		"answer": strings.TrimSpace(answer),
	}))
	return reply, err
}

// freeGoalScratchKeys are the state keys the loop writes.
//
// A want made by the server knows its own state definition (free_goal.yaml)
// and every key below is declared there with label `current`. A scratch want
// (see runGoalInline) has no definition behind it, so it is told the same
// thing here — otherwise every write warns about an undeclared key and counts
// as a governance violation, which is the right complaint about a real want
// and noise about this one.
var freeGoalScratchKeys = []string{
	"request", "asked_by", "goal_context", "max_steps", "dry_run", "phase",
	"show_prompts", "prompts", "steps", "pending_reason", "pending_command",
	"answer", "error",
}

// runGoalInline carries out one request the way a free_goal want does, without
// being one.
//
// The loop below is written against a Want because that is where a goal keeps
// what it is doing — the steps, the questions it put to the model, the answer
// it arrived at. It does not need that want to be ON the board. Asked for in
// the middle of a conversation with the robot, a goal is a way of answering a
// question, not a thing somebody wanted kept: one tile per question buried the
// board in the robot's working, and every one of them a want that has to be
// deleted by hand.
//
// So the want here is a scratch one, alive for the length of the request, and
// what it arrives at goes back into the conversation. `mywant do` still makes
// a real want — asked for from a terminal, a goal with no chat around it is
// the only record there is.
//
// `report` is called with each command as it is run, so the person watching
// the robot think sees the same steps the want would have shown.
func runGoalInline(ctx context.Context, request string, report func(string)) (answer, pending string) {
	usage.Note("way: goal loop, in the robot's talk", false)
	scratch := &Want{}
	scratch.Metadata.Name = "goal"
	scratch.Metadata.Type = "free_goal"
	for _, key := range freeGoalScratchKeys {
		scratch.StateLabels.Set(key, LabelCurrent)
	}
	scratch.SetCurrent("request", request)
	scratch.SetCurrent("phase", "planning")

	done := make(chan struct{})
	if report != nil {
		// Read off the want rather than threaded through the loop: the steps
		// are already written there as they happen (see freeGoalStore), and a
		// reporter passed down would have to be carried through every function
		// that might run one.
		go func() {
			seen := 0
			tick := time.NewTicker(400 * time.Millisecond)
			defer tick.Stop()
			for {
				select {
				case <-done:
					return
				case <-tick.C:
					steps := GetCurrent(scratch, "steps", []any{})
					for i := seen; i < len(steps); i++ {
						step, ok := steps[i].(map[string]any)
						if !ok {
							continue
						}
						if command, _ := step["command"].(string); command != "" {
							report("mywant " + command)
						}
					}
					if len(steps) > seen {
						seen = len(steps)
					}
				}
			}
		}()
	}
	err := executeFreeGoal(ctx, scratch)
	close(done)
	if err != nil {
		return "", ""
	}
	answer = strings.TrimSpace(GetCurrent(scratch, "answer", ""))
	if answer == "" {
		answer = strings.TrimSpace(GetCurrent(scratch, "error", ""))
	}
	return answer, strings.TrimSpace(GetCurrent(scratch, "pending_command", ""))
}

// executeFreeGoal carries out one request, step by step.
func executeFreeGoal(ctx context.Context, want *Want) error {
	request := GetCurrent(want, "request", "")
	if request == "" {
		return nil
	}
	// Once only. A do agent can be asked to run again — a later cycle, a
	// restart, a want being re-executed — and a goal is not a query: running it
	// twice moved a tile twice and wrote two undo entries for one move, the
	// second of which "restored" the tile to where it already was. A goal that
	// has started, finished, or is waiting for a person has nothing more to do
	// here.
	if phase := GetCurrent(want, "phase", "planning"); phase != "planning" {
		want.StoreLog("[FREE_GOAL] already %s, not running again", phase)
		return nil
	}
	usage.Note("way: goal loop", false)
	binary, ok := fmToolPath()
	if !ok {
		// No on-device model here (a Linux server, or nothing installed). The
		// want says so rather than sitting at "planning" forever.
		want.SetCurrent("phase", "failed")
		want.SetCurrent("error", "このマシンには on-device モデルがないので、手順を立てられません")
		return nil
	}
	catalogue, wholeCLI, err := freeGoalCatalogues()
	if err != nil || len(catalogue) == 0 {
		want.SetCurrent("phase", "failed")
		want.SetCurrent("error", fmt.Sprintf("mywant のコマンド一覧を読めませんでした: %v", err))
		return nil
	}

	maxSteps := GetCurrent(want, "max_steps", 4)
	if maxSteps <= 0 {
		maxSteps = 4
	}
	dryRun := GetCurrent(want, "dry_run", false)
	agent := fmServerFor(binary)
	timeout := time.Duration(fmDefaultTimeoutSeconds) * time.Second

	want.SetCurrent("phase", "running")
	want.StoreLog("[FREE_GOAL] %s", request)

	// No plan is asked for, and that is a measurement rather than a
	// preference.
	//
	// Asked to lay out the steps first, this model plans confidently and
	// wrongly, and then follows its own plan: told to move a tile it planned
	// around `gui i set` and spent every step there, where the same model with
	// no plan picks `thing pin` and is done in one. Same for handing it the
	// board's contents up front — it planned around the nearest familiar name
	// rather than the one in the request. An 8k on-device model does better
	// answering the small question in front of it than the large one about
	// what it is going to do.
	//
	// What that costs is the multi-step goal: "know X" where X does not exist
	// yet needs a look, a create and a read, and it will do the look and stop.
	// Ask for the create in so many words and it does that in one step. The
	// trade is deliberate — see the commit that removed the planning call.

	var steps []freeGoalStep
	emptyTurns := 0
	// Which list is in front of the model: the board's commands, or the whole
	// CLI. It starts with the board and widens only when the model asks (see
	// freeGoalMoreCommand), because the administration of the server is not
	// what a goal about the board is usually reaching for.
	offered := catalogue
	for len(steps) < maxSteps {
		prompt := freeGoalPrompt(want, request, offered, steps)
		reply, err := freeGoalAsking(want, agent, fmt.Sprintf("step %d", len(steps)+1), prompt, timeout)
		if err != nil {
			want.SetCurrent("phase", "failed")
			want.SetCurrent("error", fmt.Sprintf("モデルが答えませんでした: %v", err))
			freeGoalStore(want, steps)
			return nil
		}
		command, args, answer := freeGoalParse(reply.Text, offered)
		if command == "" && mentionsMore(reply.Text) && len(offered) < len(wholeCLI) {
			// Nothing above fits: show everything and ask again. A turn, not a
			// step — widening the list is not work on the board.
			offered = wholeCLI
			want.StoreLog("[FREE_GOAL] widened to the whole CLI")
			continue
		}
		if command == "" && strings.TrimSpace(answer) == "" {
			answer = strings.TrimSpace(reply.Text)
		}
		// An answer before anything has been looked at is not an answer.
		//
		// Asked "荻窪はどの星座？" this model will happily reply "荻窪は北辰座
		// です" — a constellation it made up — without running a command,
		// because it is a language model and the question sounds answerable.
		// Nothing here says which command to run; it says that a first turn
		// has to run one. What is on this board is not in the model.
		if command == "" && len(steps) == 0 {
			answer = ""
		}
		if command == "" && strings.TrimSpace(answer) == "" {
			// Nothing usable came back. Ask again — twice — rather than
			// ending a request on an unreadable reply.
			emptyTurns++
			if emptyTurns < 3 {
				continue
			}
			if next, nextArgs := freeGoalPropose(want, agent, request, offered, steps, timeout); next != "" {
				// A proposal that only looks is not something to ask
				// permission for: "Run `wants point X`? [y/N]" is a question
				// about a robot walking somewhere, put to the person who
				// asked where something was.
				if offered[next].Risk == "read" {
					command, args, answer = next, nextArgs, ""
				} else {
					freeGoalAsk(want, steps, next, nextArgs, "missing")
					return nil
				}
			} else {
				freeGoalFinish(want, steps, freeGoalSummary(steps))
				return nil
			}
		}
		emptyTurns = 0
		if command == "" {
			// It said something instead of running something. If anything has
			// worked, that sentence is the answer and the job is done.
			//
			// If nothing has, the sentence is an apology — "値は未知的です" —
			// and an apology is the wrong last word when there is a command
			// that would have worked. Offer that instead and wait for a
			// person: see freeGoalPropose, and freeGoalAsk for the waiting.
			if !anyStepWorked(steps) {
				if next, nextArgs := freeGoalPropose(want, agent, request, offered, steps, timeout); next != "" {
					if offered[next].Risk == "read" {
						command, args, answer = next, nextArgs, ""
					} else {
						freeGoalAsk(want, steps, next, nextArgs, "missing")
						return nil
					}
				}
			}
			freeGoalFinish(want, steps, answer)
			return nil
		}

		entry := offered[command]
		// The name it acts on has to be a name that exists, and preferably one
		// the request actually used. See freeGoalFixName: asked "tokyo thingは
		// ある？" the model ran `thing get weather`, a word from nowhere.
		args = freeGoalFixName(entry, request, args)
		// A want type is a hundred-odd names this model has never seen, and it
		// guesses: asked for a weather want it wrote `--type aura`, which is a
		// real type and the wrong one, and the board got an aura called
		// "NakanoのWeather". The names are knowable, so they are looked up and
		// the choice is put as its own small question rather than left to
		// memory. See freeGoalFixType.
		if strings.HasPrefix(command, "wants ") && flagNeedsWantType(entry) {
			args = freeGoalFixType(want, agent, request, args, timeout)
			// A want that is made without its parameters is made for nowhere:
			// a weather want with no `at` reads Tokyo, whatever was asked for.
			// The type declares what it takes, so the values are the only part
			// worth asking about — one question, one line per parameter.
			args = freeGoalFillParams(want, agent, request, args, timeout)
		}
		step := freeGoalStep{Command: command, Args: args}
		if entry.Risk == "destroy" {
			// Written down, not run. What is waiting is a sentence a person
			// can read and agree to, which is the only form of consent worth
			// having.
			freeGoalAsk(want, steps, command, args, "destroy")
			return nil
		}
		if repeatsLastStep(steps, step) {
			// The same command with the same arguments twice running means the
			// model has stopped learning from the answers.
			freeGoalFinish(want, steps, firstNonEmpty(answer, freeGoalSummary(steps)))
			return nil
		}
		if dryRun {
			step.Why = "dry_run: 実行していません"
			steps = append(steps, step)
			freeGoalFinish(want, steps, "計画だけ立てました (dry_run)")
			return nil
		}

		out, failed := freeGoalRun(ctx, command, args)
		// A want that was just made is not finished being made. `wants create`
		// answers the moment the want exists, and the thing it was created for
		// — the weather, the unread count — arrives seconds later. Asked to
		// KNOW something, a goal that stopped here would report having made a
		// want and never say what it found out.
		if !failed && command == "wants create" {
			if result := freeGoalAwaitResult(ctx, args); result != "" {
				out += "\n" + result
			}
		}
		step.Output, step.Failed = out, failed
		steps = append(steps, step)
		freeGoalStore(want, steps)
		want.StoreLog("[FREE_GOAL] ran %s %s -> %s", command, args, truncateRunes(out, 120))
	}

	// Out of steps. If none of them worked, the useful last word is not a
	// list of failures but the command that would have done it — put to the
	// person, who can say yes.
	if !anyStepWorked(steps) {
		if next, nextArgs := freeGoalPropose(want, agent, request, offered, steps, timeout); next != "" {
			if offered[next].Risk == "read" {
				out, failed := freeGoalRun(ctx, next, nextArgs)
				steps = append(steps, freeGoalStep{Command: next, Args: nextArgs, Output: out, Failed: failed})
			} else {
				freeGoalAsk(want, steps, next, nextArgs, "missing")
				return nil
			}
		}
	}
	freeGoalFinish(want, steps, freeGoalSummary(steps))
	return nil
}

// freeGoalPrompt asks for one thing: the next command, or an answer.
//
// The whole question every time — menu, what has been run, the request. The
// planning call is answered by the model alone, on a session made and dropped
// for that one question (see askPlain), so nothing carries over between steps:
// the first version sent the command list only in the first prompt, and from
// the second step the model was choosing from a list it could no longer see. It
// did the only thing it could and repeated the command it had just run.
func freeGoalPrompt(want *Want, request string, catalogue map[string]freeGoalCommand, steps []freeGoalStep) string {
	var b strings.Builder
	b.WriteString("You are carrying out one request on a MyWant board, one command at a time.\n\n")
	b.WriteString("Commands you may use:\n")
	b.WriteString(freeGoalMenu(catalogue))
	if _, widened := catalogue["config get"]; !widened {
		b.WriteString("  " + freeGoalMoreCommand + "  — ask for the rest of this CLI (agents, recipes, config, logs, …)\n" +
			"        only if nothing above can do it\n")
	}

	if len(steps) > 0 {
		b.WriteString("\nWhat has been run so far:\n")
		for _, s := range steps {
			b.WriteString("- mywant " + strings.TrimSpace(s.Command+" "+s.Args) + "\n")
			// Said in a word, because the model reads a failure as a result
			// otherwise: it ran a create that the CLI refused for a missing
			// flag, was shown the refusal, and reported the want as made.
			mark := "  -> "
			if s.Failed {
				mark = "  -> FAILED: "
			}
			b.WriteString(mark + freeGoalRelevantOutput(s.Output, request, 400) + "\n")
		}
	}

	if context := GetCurrent(want, "goal_context", ""); context != "" {
		b.WriteString("\nWhere the person is: " + context + "\n")
	}
	b.WriteString("\nRequest: " + request + "\n\n")

	// What this board is, said plainly, because it is the part a model cannot
	// infer from a command list: MyWant answers questions by HAVING wants. A
	// weather want for a place holds that place's weather and keeps it
	// current. So "I want to know X" and "I want to make a thing that knows X"
	// are the same request here, and the only difference is whether the want
	// already exists.
	b.WriteString("How this board works: a want holds an answer and keeps it up to date — a weather want\n")
	b.WriteString("for a place holds that place's weather. So wanting to KNOW something and wanting to MAKE\n")
	b.WriteString("the want that knows it are the same request: look for a want that already provides it\n")
	b.WriteString("('board' / 'wants list'), read its value with 'wants get' if there is one, and create it\n")
	b.WriteString("with 'wants create' if there is not. Answer with the value, not with what you ran.\n")
	b.WriteString("'wants get <name>' is how you read what a want holds. 'point' only shows WHERE something\n")
	b.WriteString("stands — it never tells you what it knows, so it is no use for a question about a value.\n\n")

	if len(steps) == 0 {
		// The first step is always a command, never an answer. Left free to
		// choose, the model answered "荻窪は丙座です" — a constellation that does
		// not exist, about a board it had not looked at. It knows nothing about
		// this board; everything it can truthfully say has to be read first.
		b.WriteString("Answer with ONE line and nothing else:\n")
		b.WriteString("  RUN <command path> | <arguments>\n")
		b.WriteString("You know nothing about this board yet, so you cannot answer yet: choose the command\n")
		b.WriteString("that finds out, or the one that does what was asked.\n")
	} else {
		b.WriteString("Answer with ONE line and nothing else:\n")
		b.WriteString("  RUN <command path> | <arguments>   — if anything still has to be done or looked up\n")
		b.WriteString("  ANSWER <what to tell the person, in their language>   — only once it is done\n")
		// Two kinds of failure, and they call for opposite things. The first
		// version said only "run it again, corrected", which told a goal that
		// had just learned a want does not exist to go and look for it a
		// second time — instead of creating it, which was the whole request.
		b.WriteString("A command that FAILED because its arguments were wrong (usage, unknown flag, missing\n")
		b.WriteString("value) should be run again, corrected — not repeated unchanged, not abandoned.\n")
		// No sentence in quotes here, ever. This model reads a quoted example
		// as a thing to say: given one, it answered "it is not there" to a
		// question about constellations, to a request to move a tile, and to
		// a want whose weather it had already read. Rules, not phrasings.
		b.WriteString("A command that FAILED because what it looked for does not exist has answered you:\n")
		b.WriteString("do not look for it again.\n")
		b.WriteString("Otherwise never repeat a command that has already been run above.\n")
		b.WriteString("ANSWER reports what has been DONE. If the request asked for something to be made,\n")
		b.WriteString("moved, connected or removed and no command above has done it, you have not finished:\n")
		b.WriteString("RUN the command that does it, using the exact names the output above showed.\n")
	}
	b.WriteString("Arguments are only what the command needs — a name, numbers, or its flags.\n")
	b.WriteString("A flag is written --name value, one you actually need; never copy a command's whole\n")
	b.WriteString("flag list from the menu.\n")
	b.WriteString("Say only what the output above actually shows; do not invent names. The names of things\n")
	b.WriteString("and wants on the board come from 'board'; the names of want TYPES come from 'types list'.\n")
	return b.String()
}

// freeGoalRelevantOutput is as much of a command's output as fits, chosen so
// that the part about the request is in it.
//
// `board` prints forty lines and the first four hundred characters are the
// first two of them. Asked "荻窪はどの星座？" the model was shown a board whose
// visible part began with Kokubunji and 国分寺, and answered 国分寺 — a real
// station, the wrong one, and the only one it could see.
//
// So the lines that name what the request named come first. The head follows,
// because context helps, and a count of what was left out follows that, so
// nothing silently disappears.
func freeGoalRelevantOutput(output, request string, limit int) string {
	text := strings.TrimSpace(output)
	if len([]rune(text)) <= limit {
		return text
	}
	lines := strings.Split(text, "\n")

	var wanted []string
	lowerRequest := strings.ToLower(request)
	for _, name := range freeGoalBoardNames() {
		if name == "" || !strings.Contains(lowerRequest, strings.ToLower(name)) {
			continue
		}
		for _, line := range lines {
			if strings.Contains(strings.ToLower(line), strings.ToLower(name)) {
				wanted = append(wanted, line)
			}
		}
	}

	var kept []string
	used := 0
	add := func(line string) bool {
		if used+len([]rune(line)) > limit {
			return false
		}
		for _, already := range kept {
			if already == line {
				return true
			}
		}
		kept = append(kept, line)
		used += len([]rune(line))
		return true
	}
	for _, line := range wanted {
		if !add(line) {
			break
		}
	}
	for _, line := range lines {
		if !add(line) {
			break
		}
	}
	left := len(lines) - len(kept)
	out := strings.Join(kept, "\n")
	if left > 0 {
		out += fmt.Sprintf("\n     …(%d more lines)", left)
	}
	return out
}

// freeGoalParse reads the model's line: a command to run, or an answer.
//
// Lenient on purpose. The model wraps its line in politeness, backticks and
// occasionally a numbered list, and the useful part is still in there: the
// longest command path from the catalogue that the text actually contains.
func freeGoalParse(text string, catalogue map[string]freeGoalCommand) (command, args, answer string) {
	trimmed := strings.TrimSpace(text)
	for _, line := range strings.Split(trimmed, "\n") {
		line = strings.TrimSpace(strings.Trim(strings.TrimSpace(line), "`*-# "))
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "RUN "):
			rest := strings.TrimSpace(line[4:])
			path, rest := longestCommandIn(rest, catalogue)
			if path == "" {
				continue
			}
			return path, fitArgs(path, cleanArgs(rest), catalogue), ""
		case strings.HasPrefix(upper, "ANSWER"):
			return "", "", strings.TrimSpace(strings.TrimPrefix(line[6:], ":"))
		}
	}
	// No form at all: if a command path is in there somewhere, take it; the
	// model often answers "I will run wants list" and means it.
	if path, rest := longestCommandIn(trimmed, catalogue); path != "" {
		return path, fitArgs(path, cleanArgs(rest), catalogue), ""
	}
	return "", "", trimmed
}

// longestCommandIn finds the catalogue command a line names, and returns what
// follows it.
//
// From the front, not from anywhere in the line. Searching anywhere read
// "RUN board | i char set <characterId> <x> <y>" — a line meaning `gui i char
// set`, with the menu's own usage text copied in after it — as the command
// `board` with arguments "i char set …", and ran that. The command is the first
// thing on the line; the longest path it starts with is which one.
func longestCommandIn(line string, catalogue map[string]freeGoalCommand) (string, string) {
	rest := strings.TrimSpace(line)
	rest = strings.TrimPrefix(rest, "mywant ")
	rest = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rest), "|"))

	best := ""
	for path := range catalogue {
		if !strings.HasPrefix(rest, path) {
			continue
		}
		// A prefix has to end where a word ends: "wants list" must not match a
		// line beginning "wants listen".
		after := rest[len(path):]
		if after != "" && !strings.ContainsAny(after[:1], " |\t") {
			continue
		}
		if len(path) > len(best) {
			best = path
		}
	}
	if best == "" {
		return "", ""
	}
	return best, rest[len(best):]
}

// cleanArgs takes the arguments out of whatever the line wrapped them in.
func cleanArgs(rest string) string {
	out := strings.TrimSpace(rest)
	out = strings.TrimPrefix(out, "|")
	out = strings.Trim(out, " `\"'")
	// Parentheses and commas are how a person writes a cell — "(9, -9)" — and
	// the CLI wants two words. Only the punctuation goes; the numbers stay.
	out = strings.NewReplacer("(", " ", ")", " ", "（", " ", "）", " ", ",", " ", "、", " ").Replace(out)
	return strings.Join(strings.Fields(out), " ")
}

// fitArgs keeps only the arguments the command actually takes.
//
// The menu lists each command with its usage, and the model copies from it:
// asked to move something it answered "RUN board | i char set <characterId> <x>
// <y>" — the command it chose, followed by a different command's usage — and
// `board` was run with four words it has no use for. The usage line says how
// many values a command names, so anything past that, and anything still
// wearing its angle brackets, is not an argument.
func fitArgs(command, args string, catalogue map[string]freeGoalCommand) string {
	if args == "" {
		return ""
	}
	entry := catalogue[command]
	placeholders := strings.Count(entry.Use, "<") + strings.Count(entry.Use, "[")
	flags := entry.flagsByName()

	var kept []string
	values := 0
	expectFlagValue := false
	for _, token := range strings.Fields(args) {
		if strings.ContainsAny(token, "<>") {
			continue // usage text, not a value
		}
		// Words out of the prompt rather than out of the request: the step
		// list marks a failure with "FAILED:", and that word came back as an
		// argument the very next turn.
		if strings.Contains(token, "FAILED") || strings.Trim(token, "-—–>|:") == "" {
			continue
		}
		// The word after a flag that takes one belongs to it: "--param
		// at=Nakano" is a flag and its value, and counting that value against
		// the command's positional arguments threw it away — `wants create`
		// names none, so the parameter went missing and a weather want was
		// created for nowhere.
		if expectFlagValue {
			kept = append(kept, token)
			expectFlagValue = false
			continue
		}
		if strings.HasPrefix(token, "--") {
			name := strings.TrimPrefix(strings.SplitN(token, "=", 2)[0], "--")
			f, known := flags[name]
			// A flag the command does not have is not an argument, it is
			// something the model read somewhere else: "--type]" came out of
			// the menu's own punctuation and the CLI refused the whole line
			// for it.
			if !known {
				continue
			}
			kept = append(kept, token)
			if f.Type != "bool" && !strings.Contains(token, "=") {
				expectFlagValue = true
			}
			continue
		}
		if values >= placeholders {
			continue
		}
		kept = append(kept, token)
		values++
	}
	return strings.Join(kept, " ")
}

// flagNeedsWantType reports whether this command takes a --type that means a
// want type.
func flagNeedsWantType(entry freeGoalCommand) bool {
	_, ok := entry.flagsByName()["type"]
	return ok
}

// freeGoalFixType makes sure a --type is one the server actually has.
//
// Asked as its own question, with the whole list in front of the model and
// nothing else in the prompt: choosing one name from a list is the kind of
// thing a small model is good at, and composing a command line while
// remembering a hundred type names is not.
func freeGoalFixType(want *Want, agent *fmServer, request, args string, timeout time.Duration) string {
	types := freeGoalWantTypes()
	if len(types) == 0 {
		return args
	}
	known := map[string]bool{}
	for _, t := range types {
		known[t] = true
	}

	fields := strings.Fields(args)
	current, at := "", -1
	for i, token := range fields {
		if token == "--type" && i+1 < len(fields) {
			current, at = fields[i+1], i+1
		}
	}
	if current != "" && known[current] {
		return args
	}

	prompt := "Which want type does this request need? Answer with ONE name from this list and nothing else.\n\n" +
		strings.Join(types, ", ") + "\n\nRequest: " + request + "\n"
	reply, err := freeGoalAsking(want, agent, "which want type", prompt, timeout)
	if err != nil {
		return args
	}
	chosen := ""
	for _, word := range strings.Fields(strings.ToLower(reply.Text)) {
		word = strings.Trim(word, "`\"'.,:;()[]")
		if known[word] {
			chosen = word
			break
		}
	}
	if chosen == "" {
		return args
	}
	if at >= 0 {
		fields[at] = chosen
		return strings.Join(fields, " ")
	}
	return strings.TrimSpace(args + " --type " + chosen)
}

// freeGoalParam is one parameter a want type declares.
type freeGoalParam struct {
	Name        string `json:"name"`
	SubType     string `json:"subType"`
	Description string `json:"description"`
	Required    bool   `json:"required"`
}

// freeGoalFillParams gives a new want the values it is being made for.
//
// The type says what it takes; the request says what it is for. Neither is
// something to guess at, so the question put to the model is small and
// closed: here are the parameters this type declares, here is what was asked
// for, what is each one? Secrets are never asked about — they come from the
// environment, and a model inventing an API key would be worse than an empty
// one.
func freeGoalFillParams(want *Want, agent *fmServer, request, args string, timeout time.Duration) string {
	fields := strings.Fields(args)
	wantType := ""
	for i, token := range fields {
		if token == "--type" && i+1 < len(fields) {
			wantType = fields[i+1]
		}
	}
	if wantType == "" || strings.Contains(args, "--param") {
		return args
	}
	params := freeGoalTypeParams(wantType)
	var askable []freeGoalParam
	for _, p := range params {
		if p.SubType == "secret" || p.Name == "" {
			continue
		}
		askable = append(askable, p)
	}
	if len(askable) == 0 {
		return args
	}

	var b strings.Builder
	// The form is shown with the real names filled in, because "answer as
	// name=value" was read as literally that: the model replied
	// "name=荻窪のWeather", the line was discarded, and the want was created
	// with no parameters and read Tokyo's weather under the name 荻窪のWeather.
	b.WriteString("A want of type \"" + wantType + "\" is being created for this request:\n")
	b.WriteString(request + "\n\nFill in the lines below, one per line, and write nothing else.\n")
	b.WriteString("Use only what the request actually says; delete any line it says nothing about.\n\n")
	for _, p := range askable {
		b.WriteString("  " + p.Name + "=       (" + truncateRunes(strings.TrimSpace(p.Description), 80) + ")\n")
	}
	declared := map[string]bool{}
	for _, p := range askable {
		declared[p.Name] = true
	}

	// Twice, if the first answer parses to nothing. A want is created once and
	// then the name is taken: the first attempt at this came back as prose,
	// the want was made for Tokyo, and the correction could only fail with
	// "already exists". A second question costs three seconds and is asked
	// before anything exists.
	for attempt := 0; attempt < 2; attempt++ {
		reply, err := freeGoalAsking(want, agent, "parameters", b.String(), timeout)
		if err != nil {
			return args
		}
		out := args
		for _, line := range strings.Split(reply.Text, "\n") {
			line = strings.TrimSpace(strings.Trim(strings.TrimSpace(line), "`*-• "))
			// "at=荻窪" was asked for and "at: 荻窪" came back, which was
			// dropped for want of an equals sign — so the want was created
			// with no parameters at all and read Tokyo's weather under the
			// name 荻窪のWeather. Either separator; the answer is the same.
			name, value, found := strings.Cut(line, "=")
			if !found {
				name, value, found = strings.Cut(line, ":")
			}
			// A bare value, when there is only one thing it could be. Shown
			// the line "at=" to fill in, the model answers "荻窪" — which is
			// the whole of what was asked for, and was thrown away for not
			// repeating the name back.
			if !found && len(askable) == 1 && line != "" && len([]rune(line)) <= 60 {
				name, value, found = askable[0].Name, line, true
			}
			name, value = strings.TrimSpace(name), strings.Trim(strings.TrimSpace(value), "\"'")
			if !found || !declared[name] || value == "" || strings.ContainsAny(value, " <>") {
				continue
			}
			out += " --param " + name + "=" + freeGoalKnownThing(value)
		}
		if out != args {
			return out
		}
	}
	return args
}

// freeGoalThingValues is every remembered value, whether or not it stands on
// the canvas.
//
// Every one, because a name is a name wherever it is filed: Tokyo is a thing
// this board remembers and does not draw, and taking the names from `board`
// meant a request that said "tokyo" matched nothing — so an invented argument
// went uncorrected and `thing get weather` ran.
func freeGoalThingValues() []string {
	binary, err := mywantBinaryPath()
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, binary, "thing", "list", "--json").Output()
	if err != nil {
		return nil
	}
	var things []struct {
		Value string `json:"value"`
	}
	if err := json.Unmarshal(out, &things); err != nil {
		return nil
	}
	var values []string
	for _, t := range things {
		if t.Value != "" {
			values = append(values, t.Value)
		}
	}
	return values
}

// freeGoalKnownThing answers with the board's own spelling of a value.
//
// "NakanoのWeather" gives "Nakano"; the board has been calling that place
// "nakano" since somebody typed it that way. Same word, two spellings, and the
// canvas draws a road between a want and a thing only when they match — so a
// new want would stand next to the place it is about, unconnected.
func freeGoalKnownThing(value string) string {
	binary, err := mywantBinaryPath()
	if err != nil {
		return value
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, binary, "board", "--json").Output()
	if err != nil {
		return value
	}
	var entries []struct {
		Name string `json:"name"`
		Kind string `json:"kind"`
	}
	if err := json.Unmarshal(out, &entries); err != nil {
		return value
	}
	for _, e := range entries {
		if e.Kind == "thing" && strings.EqualFold(e.Name, value) {
			return e.Name
		}
	}
	return value
}

// freeGoalTypeParams is what one want type declares it takes.
func freeGoalTypeParams(wantType string) []freeGoalParam {
	builder := GetGlobalChainBuilder()
	if builder == nil {
		return nil
	}
	def := builder.GetWantTypeDefinition(wantType)
	if def == nil {
		return nil
	}
	var params []freeGoalParam
	for _, p := range def.Parameters {
		params = append(params, freeGoalParam{
			Name:        p.Name,
			SubType:     p.SubType,
			Description: p.Description,
			Required:    p.Required,
		})
	}
	return params
}

// freeGoalWantTypes is every want type the server knows.
//
// From the running builder, not from a subprocess: this agent runs inside the
// server that loaded them.
func freeGoalWantTypes() []string {
	builder := GetGlobalChainBuilder()
	if builder == nil {
		return nil
	}
	var names []string
	for name := range builder.AllWantTypeDefinitions() {
		names = append(names, name)
	}
	sortStrings(names)
	return names
}

// freeGoalAwaitResult waits a little for a newly created want to have
// something to say, and reports it.
//
// A little: long enough for the things a want does by itself (a weather fetch
// took five seconds), short enough that a goal does not sit on a want that
// waits for a person.
func freeGoalAwaitResult(ctx context.Context, args string) string {
	name := ""
	fields := strings.Fields(args)
	for i, token := range fields {
		if token == "--name" && i+1 < len(fields) {
			name = fields[i+1]
		}
	}
	if name == "" {
		return ""
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return ""
		case <-time.After(2 * time.Second):
		}
		builder := GetGlobalChainBuilder()
		if builder == nil {
			return ""
		}
		for _, want := range builder.GetAllWantStates() {
			if want == nil || want.Metadata.Name != name {
				continue
			}
			// final_result is where a want puts what it is for — see
			// FinalResultField in the want type.
			if result := strings.TrimSpace(fmt.Sprint(want.GetAllState()["final_result"])); result != "" && result != "<nil>" {
				return "The want " + name + " now holds: " + truncateRunes(result, 200)
			}
		}
	}
	return ""
}

// freeGoalRun runs one command through the CLI, and reports whether it failed.
func freeGoalRun(ctx context.Context, command, args string) (string, bool) {
	return freeGoalRunArgv(ctx, command, strings.Fields(args))
}

// freeGoalRunArgv is the same with the arguments already separated.
//
// Which matters for one caller: the on-device agent decides where the spaces
// in its arguments are, and a want called "transit search" is one of them
// (see fm_broker.go). Splitting it again here made the CLI refuse a command
// that named something real.
func freeGoalRunArgv(ctx context.Context, command string, args []string) (string, bool) {
	binary, err := mywantBinaryPath()
	if err != nil {
		return fmt.Sprintf("mywant が見つかりません: %v", err), true
	}
	argv := append(strings.Fields(command), args...)
	runCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	out, err := exec.CommandContext(runCtx, binary, argv...).CombinedOutput()
	text := strings.TrimSpace(string(out))
	if len(text) > freeGoalOutputLimit {
		text = text[:freeGoalOutputLimit] + "\n...(truncated)"
	}
	if err != nil {
		if text == "" {
			text = err.Error()
		}
		return text, true
	}
	return text, false
}

// freeGoalCommand is one command as the CLI describes it.
type freeGoalCommand struct {
	Path   string         `json:"path"`
	Short  string         `json:"short"`
	Use    string         `json:"use"`
	Risk   string         `json:"risk"`
	Kind   string         `json:"kind"`
	Canvas bool           `json:"canvas"`
	Flags  []freeGoalFlag `json:"flags"`
}

// freeGoalFlag is one option a command takes. The type matters: a boolean flag
// stands alone, and every other kind swallows the word after it.
type freeGoalFlag struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// flagsByName indexes a command's flags for the argument fitting below.
func (c freeGoalCommand) flagsByName() map[string]freeGoalFlag {
	out := make(map[string]freeGoalFlag, len(c.Flags))
	for _, f := range c.Flags {
		out[f.Name] = f
	}
	return out
}

// The groups a goal on this board has business in. Reads are all allowed;
// writing is confined to what the board is made of, because the same CLI also
// installs plugins and rewrites config, and neither is canvas work.
// What a goal is offered first is what the CLI says is about the canvas.
//
// Each command now declares two things about itself (see the CLI's own
// `commands --json`): whether it observes or controls, and whether it concerns
// what is drawn — the tiles, the things, where they stand — or the server
// behind it. A goal is work on the board, so the board's commands are the ones
// in front of it, and the rest is a question away.
//
// This replaces a list of group names kept here, which was the same judgement
// made in the wrong place: the CLI knows what its commands are for, and a copy
// of that knowledge in another repository goes stale the day a command moves.

// freeGoalCatalogueCache is the board's own commands, read once per process.
var freeGoalCatalogueCache map[string]freeGoalCommand

// freeGoalCatalogues returns what a goal is offered first — the board's own
// commands — and everything else the CLI has, for when none of them fit.
//
// The second list is not in the first question. Printing the prompt showed why:
// with every read command in it, the menu opened with achievements, agents,
// capabilities, config and custom, and the board's commands were somewhere in
// the middle of a list of server administration. So the board comes first and
// the rest is one line away — see the "more" entry in freeGoalMenu, and the
// drill-down in the loop.
func freeGoalCatalogues() (board, whole map[string]freeGoalCommand, err error) {
	board, err = freeGoalCatalogue()
	if err != nil {
		return nil, nil, err
	}
	whole, err = freeGoalWholeCLI()
	if err != nil {
		return board, board, nil
	}
	return board, whole, nil
}

// freeGoalMoreCommand is the menu entry that asks for the rest of the CLI. It
// is not a command; choosing it re-asks the same question with everything in
// it, and costs a turn rather than a step.
const freeGoalMoreCommand = "more"

// freeGoalWholeCLI is every command, read or reversible, wherever it lives.
var freeGoalWholeCache map[string]freeGoalCommand

func freeGoalWholeCLI() (map[string]freeGoalCommand, error) {
	if freeGoalWholeCache != nil {
		return freeGoalWholeCache, nil
	}
	all, err := freeGoalAllCommands()
	if err != nil {
		return nil, err
	}
	whole := map[string]freeGoalCommand{}
	for _, c := range all {
		if c.Path == "commands" || c.Path == "" || c.Risk == "destroy" {
			continue
		}
		whole[c.Path] = c
	}
	freeGoalWholeCache = whole
	return whole, nil
}

func freeGoalCatalogue() (map[string]freeGoalCommand, error) {
	if freeGoalCatalogueCache != nil {
		return freeGoalCatalogueCache, nil
	}
	all, err := freeGoalAllCommands()
	if err != nil {
		return nil, err
	}
	catalogue := map[string]freeGoalCommand{}
	for _, c := range all {
		if c.Path == "commands" || c.Path == "" || !c.Canvas {
			continue
		}
		// `do` is board work — the CLI says so, and the on-device agent needs
		// it — but not for a goal: `do` makes a goal, and a goal that can ask
		// for one can spend the afternoon making them.
		if c.Path == "do" {
			continue
		}
		// Destroying is never offered in the list: it goes through the offer,
		// where a person says yes (see freeGoalAsk).
		if c.Risk == "destroy" {
			continue
		}
		catalogue[c.Path] = c
	}
	freeGoalCatalogueCache = catalogue
	return catalogue, nil
}

// freeGoalAllCommands asks the CLI what it can do, once per process.
var freeGoalAllCache []freeGoalCommand

func freeGoalAllCommands() ([]freeGoalCommand, error) {
	if freeGoalAllCache != nil {
		return freeGoalAllCache, nil
	}
	binary, err := mywantBinaryPath()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, binary, "commands", "--json").Output()
	if err != nil {
		return nil, err
	}
	var all []freeGoalCommand
	if err := json.Unmarshal(out, &all); err != nil {
		return nil, err
	}
	freeGoalAllCache = all
	return all, nil
}

// freeGoalMenu is the catalogue as the model sees it: the path, what it takes,
// and what it is for. Sorted, so two runs read the same.
//
// With the descriptions, because without them it is a list of words: asked to
// move a thing, a model given only paths read `thing pin` as unrelated and
// replied that an album "is not a location that can be physically moved". The
// descriptions cost about a quarter of the window in a question that is asked
// once and answered without tools — the room is there, and this is what it is
// for.
func freeGoalMenu(catalogue map[string]freeGoalCommand) string {
	paths := make([]string, 0, len(catalogue))
	for path := range catalogue {
		paths = append(paths, path)
	}
	sortStrings(paths)

	// In two halves, the way the CLI labels them: the commands that tell you
	// something, and the commands that change something. A request is nearly
	// always one or the other, and a flat alphabetical list made the model
	// read every line to find out which was which.
	var b strings.Builder
	for _, kind := range []string{"observe", "control"} {
		heading := "To find something out:\n"
		if kind == "control" {
			heading = "To change something:\n"
		}
		written := false
		for _, path := range paths {
			if catalogue[path].Kind != kind {
				continue
			}
			if !written {
				b.WriteString(heading)
				written = true
			}
			b.WriteString(freeGoalMenuLine(catalogue[path]))
		}
	}
	// Anything the CLI did not label falls in at the end rather than going
	// missing.
	for _, path := range paths {
		if k := catalogue[path].Kind; k != "observe" && k != "control" {
			b.WriteString(freeGoalMenuLine(catalogue[path]))
		}
	}
	return b.String()
}

// freeGoalMenuLine is one command as the model sees it.
func freeGoalMenuLine(c freeGoalCommand) string {
	var b strings.Builder
	{
		path := c.Path
		b.WriteString("  " + path)

		// What it takes: the placeholders from its usage line, or — for a
		// command that names none and is driven entirely by flags — the flag
		// names. `wants create` is the second kind: a line showing only its
		// name says nothing about --type or --param, and a goal asking for a
		// weather want could not have expressed it.
		//
		// Flags only where they ARE the command, because on every line they
		// doubled the menu's length, and a longer menu measurably costs picks.
		// Named, not written out as "[--type --param …]": shown that way the
		// model pasted the bracket into its arguments and ran `wants create
		// --type]`.
		if fields := strings.Fields(c.Use); len(fields) > 1 {
			b.WriteString(" " + strings.Join(fields[1:], " "))
		} else {
			var options []string
			for _, f := range c.Flags {
				if f.Name == "json" || f.Name == "help" || len(options) >= 8 {
					continue
				}
				options = append(options, f.Name)
			}
			if len(options) > 0 {
				b.WriteString(" (flags: " + strings.Join(options, ", ") + ")")
			}
		}

		if short := truncateRunes(strings.TrimSpace(c.Short), 64); short != "" {
			b.WriteString("  — " + short)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// mentionsMore reports whether the model asked for the rest of the CLI.
func mentionsMore(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(strings.ToLower(strings.Trim(strings.TrimSpace(line), "`*-• ")))
		for i, word := range fields {
			if word == freeGoalMoreCommand && (i == 0 || fields[i-1] == "run") {
				return true
			}
		}
	}
	return false
}

// mywantBinaryPath finds this CLI: the process that is running, then an
// explicit one, then PATH, then where `make install` puts it.
//
// This process first, because the server and the CLI are one binary — `mywant
// start` is a subcommand of the same tree every other command lives in. The
// build that is running is therefore the build that should answer, and looking
// on PATH ahead of it found a different one: measured on the machine this was
// written on, the server was running v0.7.0 out of the project's bin/ while
// every command it ran went through a v0.6.0 install in ~/.local/bin — which
// is also where the command list the robot chooses from was coming from. The
// two agreed that day by luck, and the next command added to the CLI would
// have ended that.
//
// The comment here used to say it worked this way. The code did not.
//
// Matched by name, because this is also reached from a test binary, and
// exec'ing THAT with "commands --json" is not a command list. A CLI renamed to
// something else falls through to the search below, as before.
func mywantBinaryPath() (string, error) {
	if custom := strings.TrimSpace(os.Getenv("MYWANT_BIN")); custom != "" {
		if info, err := os.Stat(custom); err == nil && !info.IsDir() {
			return custom, nil
		}
	}
	if self, err := os.Executable(); err == nil && filepath.Base(self) == "mywant" {
		return self, nil
	}
	if found, err := exec.LookPath("mywant"); err == nil {
		return found, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	candidate := filepath.Join(home, ".local", "bin", "mywant")
	if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
		return candidate, nil
	}
	return "", fmt.Errorf("mywant not found on PATH")
}

// freeGoalAsk stops the goal and puts one command to the person.
//
// Two things end a goal without finishing it, and both are answered the same
// way: a command that cannot be undone, and a request that cannot be carried
// out with what is on the board. Neither is a decision for a model or for this
// code — "「荻窪のWeather」はまだありません" is a fact, and "作りますか？" is a
// question — so the command is written down, the goal waits, and a person says.
func freeGoalAsk(want *Want, steps []freeGoalStep, command, args, why string) {
	sentence := strings.TrimSpace("mywant " + command + " " + args)
	want.SetCurrent("pending_command", sentence)
	want.SetCurrent("pending_reason", why)
	want.SetCurrent("phase", "waiting_confirmation")
	if why == "destroy" {
		want.SetCurrent("answer", fmt.Sprintf("`%s` は元に戻せません。実行しますか？", sentence))
	} else {
		want.SetCurrent("answer", fmt.Sprintf("まだありません。`%s` で作れます。実行しますか？", sentence))
	}
	freeGoalStore(want, steps)
	want.StoreLog("[FREE_GOAL] waiting for a yes (%s): %s", why, sentence)
}

// freeGoalPropose asks what would carry the request out, when nothing has.
//
// One question, asked only at the end: the goal has looked and come up empty,
// and the useful thing to say is not "no" but "this would do it — shall I?".
// The model names the command; it is checked against the catalogue and filled
// in like any other, and then it waits. Nothing is run.
func freeGoalPropose(want *Want, agent *fmServer, request string, catalogue map[string]freeGoalCommand, steps []freeGoalStep, timeout time.Duration) (string, string) {
	var b strings.Builder
	b.WriteString("A request on a MyWant board could not be carried out with what is already there.\n\n")
	b.WriteString("Request: " + request + "\n")
	if len(steps) > 0 {
		b.WriteString("\nWhat was tried:\n")
		for _, s := range steps {
			b.WriteString("- mywant " + strings.TrimSpace(s.Command+" "+s.Args) + "\n")
			b.WriteString("  -> " + truncateRunes(strings.TrimSpace(s.Output), 200) + "\n")
		}
	}
	b.WriteString("\nCommands:\n")
	b.WriteString(freeGoalMenu(catalogue))
	b.WriteString("\nName the ONE command that would carry the request out, as:\n")
	b.WriteString("  RUN <command path> | <arguments>\n")
	b.WriteString("Nothing will be run: it will be put to the person, who decides. If no command would\n")
	b.WriteString("help, write NONE.\n")

	// Twice at most, and never a command that has already been tried. Asked
	// what would carry the request out, the model's first answer was the
	// lookup that had just failed — an offer to do the thing that did not
	// work, which is worse than no offer.
	tried := map[string]bool{}
	for _, s := range steps {
		tried[strings.TrimSpace(s.Command+" "+s.Args)] = true
	}
	question := b.String()
	var command, args string
	for attempt := 0; attempt < 2; attempt++ {
		reply, err := freeGoalAsking(want, agent, "what would do it", question, timeout)
		if err != nil {
			return "", ""
		}
		command, args, _ = freeGoalParse(reply.Text, catalogue)
		fmt.Fprintf(os.Stderr, "[FREE_GOAL] proposal: %q -> %s %s\n", truncateRunes(reply.Text, 120), command, args)
		if command == "" {
			return "", ""
		}
		// An offer has to be actionable. "RUN wants get [name-or-id]" — the
		// usage line copied back — became the offer "mywant wants get
		// [name-or-id]", which is nothing anybody can say yes to.
		args = freeGoalFixName(catalogue[command], request, args)
		// Actionable, and about something that exists. "RUN wants get
		// [name-or-id]" became the offer "mywant wants get [name-or-id]", and
		// "wants connect Create an" was the command's own description read
		// back as its arguments. Neither is something a person can say yes to.
		if !tried[strings.TrimSpace(command+" "+args)] && offerIsActionable(catalogue[command], args) {
			break
		}
		question = b.String() + "\n'" + command + "' has already been tried and did not work.\n" +
			"Name a different command — the one that would make what is missing.\n"
		command = ""
	}
	if command == "" {
		// Nothing usable from the model. The situation itself says what is
		// missing: a lookup by name came back not-found, and what was asked
		// for is a want of that name. Offering it is not deciding to make it
		// — the offer is the point, and a person answers.
		if command, args = freeGoalMissingWant(steps, catalogue); command == "" {
			return "", ""
		}
	}
	// Never offer to create something the board already has under that name.
	// Asked "荻窪はどの星座？" a goal that had looked for a WANT called 荻窪 —
	// there is none; 荻窪 is a thing — offered to create a character_chat by
	// that name. The question was about a station that exists, and the offer
	// would have added a second 荻窪 of a different kind.
	if command == "wants create" {
		name := ""
		fields := strings.Fields(args)
		for i, token := range fields {
			if token == "--name" && i+1 < len(fields) {
				name = fields[i+1]
			}
		}
		for _, existing := range freeGoalBoardNames() {
			if name != "" && strings.EqualFold(existing, name) {
				return "", ""
			}
		}
	}

	entry := catalogue[command]
	if strings.HasPrefix(command, "wants ") && flagNeedsWantType(entry) {
		args = freeGoalFixType(want, agent, request, args, timeout)
		args = freeGoalFillParams(want, agent, request, args, timeout)
		// The want it would make may already be standing there. Asked
		// "Nakanoの天気は？" this offered to create a weather want reading
		// nakano — which is NakanoのWeather, made an hour earlier and holding
		// the answer. An offer to duplicate is not an offer; reading the one
		// that exists is the whole request.
		if existing := freeGoalExistingLike(args); existing != "" {
			return "wants get", existing
		}
	}
	return command, args
}

// freeGoalFixName replaces an invented name with one the request names.
//
// Asked "tokyo thingはある？" the model chose the right family of command and
// then filled its argument with "weather" — a word that is in neither the
// request nor the board. The board's names are knowable and the request's
// words are right there, so a first argument that is on neither list, when
// exactly one board name IS in the request, is replaced by that one.
//
// Only that case. Several matches, or none, are left alone: guessing between
// two names would be a worse error than passing through a wrong one, which at
// least fails loudly.
func freeGoalFixName(entry freeGoalCommand, request, args string) string {
	if args == "" || !strings.ContainsAny(entry.Use, "<[") {
		return args
	}
	fields := strings.Fields(args)
	if len(fields) == 0 || strings.HasPrefix(fields[0], "--") {
		return args
	}
	given := fields[0]

	names := freeGoalBoardNames()
	for _, name := range names {
		if strings.EqualFold(name, given) {
			return args // already a name the board has
		}
	}

	// Deduplicated, because one word can be two things: Tokyo is filed under
	// both cities and stations, and counting it twice made "exactly one match"
	// false for a request that names exactly one place.
	mentioned := map[string]string{}
	lowerRequest := strings.ToLower(request)
	for _, name := range names {
		if name == "" {
			continue
		}
		if strings.Contains(lowerRequest, strings.ToLower(name)) {
			mentioned[strings.ToLower(name)] = name
		}
	}
	if len(mentioned) != 1 {
		return args
	}
	for _, name := range mentioned {
		fields[0] = name
	}
	return strings.Join(fields, " ")
}

// offerIsActionable reports whether an offer names something real.
//
// A command that takes a name must have been given one, and it must be a name
// this board has — anything else is a sentence dressed as a command.
func offerIsActionable(entry freeGoalCommand, args string) bool {
	if !strings.ContainsAny(entry.Use, "<[") {
		return true
	}
	fields := strings.Fields(args)
	if len(fields) == 0 || strings.HasPrefix(fields[0], "--") {
		return false
	}
	for _, name := range freeGoalBoardNames() {
		if strings.EqualFold(name, fields[0]) {
			return true
		}
	}
	return false
}

// freeGoalBoardNames is every name the board answers to: the things it
// remembers and the wants standing on it.
func freeGoalBoardNames() []string {
	names := freeGoalThingValues()
	if builder := GetGlobalChainBuilder(); builder != nil {
		for _, w := range builder.GetAllWantStates() {
			if w == nil || w.Metadata.IsSystemWant || w.Metadata.Name == "" {
				continue
			}
			names = append(names, w.Metadata.Name)
		}
	}
	return names
}

// freeGoalMissingWant reads an offer out of a failed lookup.
//
// `wants get 中野坂上のWeather` → "want not found" is the whole situation: the
// thing the request is about does not exist, and it has a name. What TYPE it
// should be and what it should read are still the model's to say (see
// freeGoalFixType, freeGoalFillParams) — this only supplies the shape of the
// offer, and the offer is put to a person before anything happens.
func freeGoalMissingWant(steps []freeGoalStep, catalogue map[string]freeGoalCommand) (string, string) {
	if _, ok := catalogue["wants create"]; !ok {
		return "", ""
	}
	for i := len(steps) - 1; i >= 0; i-- {
		s := steps[i]
		if !s.Failed || s.Command != "wants get" || strings.TrimSpace(s.Args) == "" {
			continue
		}
		if !strings.Contains(strings.ToLower(s.Output), "not found") {
			continue
		}
		return "wants create", "--name " + strings.Fields(s.Args)[0]
	}
	return "", ""
}

// freeGoalStore keeps the steps where anybody can see them: the want's own
// state, which is what the card shows.
func freeGoalStore(want *Want, steps []freeGoalStep) {
	stored := make([]any, 0, len(steps))
	for _, s := range steps {
		stored = append(stored, map[string]any{
			"command": strings.TrimSpace(s.Command + " " + s.Args),
			"output":  truncateRunes(s.Output, 400),
			"failed":  s.Failed,
		})
	}
	want.SetCurrent("steps", stored)
}

// freeGoalFinish records the answer, says it out loud, and marks the goal done.
//
// Out loud when the goal says who asked for it: whoever set `asked_by` is a
// person standing on the board, and the answer belongs where they are looking.
// A goal from a terminal names nobody, and its answer is printed there instead.
// (Talking to the robot on the canvas is a conversation, not a goal — that goes
// to the robot's own want; see forwardToRobotIfAddressed.)
func freeGoalFinish(want *Want, steps []freeGoalStep, answer string) {
	// Stand where the answer came from.
	//
	// An answer read off a want is an answer with a place: "Nakanoの天気は？"
	// is held by a weather want sitting somewhere on the board, and saying the
	// value while the robot stands wherever it was last leaves the asker to
	// find it themselves. So the last thing a goal does is walk to whatever it
	// answered about — the want it read, or, when it only named a thing, the
	// want that reads that thing.
	subject := freeGoalPointAtAnswer(GetCurrent(want, "request", ""), steps)
	freeGoalStore(want, steps)
	answer = strings.TrimSpace(answer)
	// The want it walked to is holding something, and when the goal has
	// nothing better to say, that is the answer. "Nakanoの天気は？" ended on
	// the error from a lookup that used the wrong name, while the weather
	// want it had just pointed at held the weather.
	// The value it is holding goes in the answer, always: as the answer when
	// there is nothing else, and beside it otherwise. Left to its own words
	// the model said "13.5℃" about a want holding "Patchy rain nearby +24°C" —
	// a number from nowhere, stated plainly. What the board holds is not
	// something to paraphrase.
	if held := freeGoalHeldValue(subject); held != "" {
		switch {
		case answer == "" || !anyStepWorked(steps):
			answer = held
		case !strings.Contains(answer, held):
			answer = held + "（" + subject + "）\n" + answer
		}
	}
	want.SetCurrent("answer", answer)
	want.SetCurrent("phase", "done")
	want.StoreLog("[FREE_GOAL] done: %s", truncateRunes(answer, 160))
	if GetCurrent(want, "asked_by", "") != "" && answer != "" {
		freeGoalSay(answer)
	}
}

// freeGoalSay puts the answer over the robot's tile, through the same command
// anybody else would use.
func freeGoalSay(answer string) {
	binary, err := mywantBinaryPath()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, binary, "wants", "say", "robot", truncateRunes(answer, 300)).Run()
}

// freeGoalPointAtAnswer walks the robot to whatever the goal answered about.
//
// Quietly: it is a gesture, not a step, and a goal whose subject cannot be
// worked out simply does not move anything.
func freeGoalPointAtAnswer(request string, steps []freeGoalStep) string {
	subject := ""
	for i := len(steps) - 1; i >= 0 && subject == ""; i-- {
		s := steps[i]
		if s.Failed {
			continue
		}
		for _, token := range strings.Fields(s.Args) {
			if strings.HasPrefix(token, "-") {
				continue
			}
			subject = token
			break
		}
	}
	// A command that names nothing still leaves a subject: the one board name
	// the request itself used. "Nakanoの天気は？" answered off `board` — which
	// takes no argument — left nothing to walk to until the request was read
	// the same way an argument is.
	if subject == "" {
		mentioned := map[string]string{}
		lower := strings.ToLower(request)
		for _, name := range freeGoalBoardNames() {
			if name != "" && strings.Contains(lower, strings.ToLower(name)) {
				mentioned[strings.ToLower(name)] = name
			}
		}
		if len(mentioned) != 1 {
			return ""
		}
		for _, name := range mentioned {
			subject = name
		}
	}
	// A thing is named by wants, and the answer about a place is usually held
	// by one of them: nakano is a city, and what knows its weather is the
	// weather want that reads it. One such want is the place to stand; several
	// is a choice nobody asked this to make, so the thing itself will do.
	if named := freeGoalWantsNaming(subject); len(named) == 1 {
		subject = named[0]
	}
	binary, err := mywantBinaryPath()
	if err != nil {
		return subject
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, binary, "point", subject).Run()
	return subject
}

// freeGoalHeldValue is what a want is holding, by name, or "" for anything
// that is not a want or is holding nothing yet.
func freeGoalHeldValue(name string) string {
	if name == "" {
		return ""
	}
	builder := GetGlobalChainBuilder()
	if builder == nil {
		return ""
	}
	for _, w := range builder.GetAllWantStates() {
		if w == nil || !strings.EqualFold(w.Metadata.Name, name) {
			continue
		}
		result := strings.TrimSpace(fmt.Sprint(w.GetAllState()["final_result"]))
		if result == "" || result == "<nil>" {
			return ""
		}
		return truncateRunes(result, 200)
	}
	return ""
}

// freeGoalExistingLike finds a want that a proposed create would duplicate:
// same type, and every parameter the offer names already set to that value.
func freeGoalExistingLike(args string) string {
	fields := strings.Fields(args)
	wantType := ""
	params := map[string]string{}
	for i, token := range fields {
		switch {
		case token == "--type" && i+1 < len(fields):
			wantType = fields[i+1]
		case token == "--param" && i+1 < len(fields):
			if key, value, ok := strings.Cut(fields[i+1], "="); ok {
				params[key] = value
			}
		}
	}
	if wantType == "" || len(params) == 0 {
		return ""
	}
	builder := GetGlobalChainBuilder()
	if builder == nil {
		return ""
	}
	for _, w := range builder.GetAllWantStates() {
		if w == nil || w.Metadata.Type != wantType {
			continue
		}
		matches := true
		for key, value := range params {
			if got, ok := w.Spec.Params[key]; !ok || !strings.EqualFold(strings.TrimSpace(fmt.Sprint(got)), value) {
				matches = false
				break
			}
		}
		if matches {
			return w.Metadata.Name
		}
	}
	return ""
}

// freeGoalWantsNaming is the wants that name one thing, by want name.
func freeGoalWantsNaming(value string) []string {
	binary, err := mywantBinaryPath()
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, binary, "relations", value, "--json").Output()
	if err != nil {
		return nil
	}
	var doc struct {
		Relations []struct {
			Direction string `json:"direction"`
			Other     string `json:"other"`
			Kind      string `json:"kind"`
		} `json:"relations"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return nil
	}
	var names []string
	for _, r := range doc.Relations {
		if r.Direction == "named by" && r.Other != "" {
			names = append(names, r.Other)
		}
	}
	return names
}

// freeGoalSummary is the fallback answer: what was run, when the model never
// got around to saying it.
func freeGoalSummary(steps []freeGoalStep) string {
	if len(steps) == 0 {
		return "何もしませんでした"
	}
	var parts []string
	for _, s := range steps {
		parts = append(parts, strings.TrimSpace(s.Command+" "+s.Args))
	}
	return "実行しました: " + strings.Join(parts, " / ")
}

func anyStepWorked(steps []freeGoalStep) bool {
	for _, s := range steps {
		if !s.Failed {
			return true
		}
	}
	return false
}

func repeatsLastStep(steps []freeGoalStep, step freeGoalStep) bool {
	if len(steps) == 0 {
		return false
	}
	last := steps[len(steps)-1]
	return last.Command == step.Command && last.Args == step.Args
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}
