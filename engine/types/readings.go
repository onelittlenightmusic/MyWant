package types

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
)

// JapaneseReadings is how each line's words are read, by the system's Japanese
// dictionary (fmtool --readings): per line, its words in order, each its
// surface and its reading in Latin letters (中野 → nakano, 新橋 → shinbashi).
// False where there is no fmtool (not a Mac) or it did not answer.
func JapaneseReadings(ctx context.Context, lines []string) ([][][2]string, bool) {
	binary, ok := fmToolPath()
	if !ok || len(lines) == 0 {
		return nil, false
	}
	in := make([]string, len(lines))
	for i, l := range lines {
		in[i] = strings.ReplaceAll(l, "\n", " ")
	}
	cmd := exec.CommandContext(ctx, binary, "--readings")
	cmd.Stdin = strings.NewReader(strings.Join(in, "\n") + "\n")
	out, err := cmd.Output()
	if err != nil {
		return nil, false
	}
	var res struct {
		Lines [][][]string `json:"lines"`
	}
	if err := json.Unmarshal(out, &res); err != nil || len(res.Lines) != len(lines) {
		return nil, false
	}
	words := make([][][2]string, len(res.Lines))
	for i, line := range res.Lines {
		for _, w := range line {
			if len(w) == 2 {
				words[i] = append(words[i], [2]string{w[0], w[1]})
			}
		}
	}
	return words, true
}
