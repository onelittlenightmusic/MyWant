package commands

// traces.go — `mywant traces list|get`: what happened, as kept by the server
// (engine/core/trace_store.go) — spans (what took time) and logs (moments),
// joined by trace. Sent on to an OpenTelemetry receiver only when one is set
// (docs/tracing.md).

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"mywant/client"

	"github.com/spf13/cobra"
)

var TracesCmd = &cobra.Command{
	Use:     "traces",
	Aliases: []string{"trace"},
	Short:   "What happened, kept as traces — an errand, a want's saying and what came of it",
}

var tracesListCmd = &cobra.Command{
	Use:   "list",
	Short: "List traces, newest first",
	Long: `List the traces kept: each one thing that happened — a character's errand,
a want's saying (its murmur, notice, the questions it raised, who read it),
a mind's turn, a request.

Examples:
  mywant traces list
  mywant traces list --since 2h --want <want-id>
  mywant traces list --character chr-abc -o yaml`,
	Run: func(cmd *cobra.Command, args []string) {
		c := memoClient()
		q := client.TraceQuery{}
		q.Since, _ = cmd.Flags().GetString("since")
		q.Until, _ = cmd.Flags().GetString("until")
		q.Want, _ = cmd.Flags().GetString("want")
		q.Character, _ = cmd.Flags().GetString("character")
		q.Limit, _ = cmd.Flags().GetInt("limit")
		list, on, err := c.ListTraces(q)
		if err != nil {
			exitErr("listing traces", err)
		}
		if listOutput(cmd) {
			printDoc(cmd, map[string]any{"traces": list})
			return
		}
		if len(list) == 0 {
			if !on {
				fmt.Println("The server keeps no traces (MYWANT_TRACE=off).")
			} else {
				fmt.Println("No traces for that time.")
			}
			return
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(w, "TRACE\tSTART\tTOOK\tNAME\tSPANS\tLOGS\tWANTS\tCHARACTERS")
		for _, t := range list {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%d\t%s\t%s\n", t.TraceID, t.Start.Local().Format("01-02 15:04:05"),
				took(t.End.Sub(t.Start)), t.Name, t.Spans, t.Logs, orDash(clip(strings.Join(t.Wants, ","), 30)), orDash(strings.Join(t.Characters, ",")))
		}
		w.Flush()
	},
}

var tracesGetCmd = &cobra.Command{
	Use:   "get <trace-id | traceparent>",
	Short: "Show a trace: its spans as a tree, its logs where they happened",
	Args:  cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		d, err := memoClient().GetTrace(args[0])
		if err != nil {
			exitErr("reading the trace", err)
		}
		if listOutput(cmd) {
			printDoc(cmd, d)
			return
		}
		printTraceTree(d)
	},
}

func took(d time.Duration) string {
	switch {
	case d <= 0:
		return "-"
	case d < time.Second:
		return fmt.Sprintf("%dms", d.Milliseconds())
	case d < time.Minute:
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return d.Round(time.Second).String()
}

// printTraceTree prints the spans by parent, each span's logs under it.
func printTraceTree(d *client.TraceDetail) {
	byParent := map[string][]client.TraceSpan{}
	ids := map[string]bool{}
	for _, s := range d.Spans {
		ids[s.SpanID] = true
	}
	for _, s := range d.Spans {
		p := s.ParentID
		if !ids[p] {
			p = "" // its parent is not here (a link, or outside): a root
		}
		byParent[p] = append(byParent[p], s)
	}
	logsOf := map[string][]client.TraceLog{}
	for _, l := range d.Logs {
		k := l.SpanID
		if !ids[k] {
			k = ""
		}
		logsOf[k] = append(logsOf[k], l)
	}
	start := time.Time{}
	for _, s := range d.Spans {
		if start.IsZero() || s.Start.Before(start) {
			start = s.Start
		}
	}
	for _, l := range d.Logs {
		if start.IsZero() || l.At.Before(start) {
			start = l.At
		}
	}
	fmt.Printf("trace %s  %s\n", d.TraceID, start.Local().Format("2006-01-02 15:04:05"))
	printLogs := func(ls []client.TraceLog, indent string) {
		for _, l := range ls {
			fmt.Printf("%s· +%s %s%s\n", indent, took(l.At.Sub(start)), l.Event, attrText(l.Attrs))
		}
	}
	var walk func(parent, indent string)
	walk = func(parent, indent string) {
		kids := byParent[parent]
		sort.Slice(kids, func(i, j int) bool { return kids[i].Start.Before(kids[j].Start) })
		for _, s := range kids {
			mark := ""
			if s.Status == 2 {
				mark = "  ✗ " + s.Error
			}
			fmt.Printf("%s▸ %s  +%s  %s%s%s\n", indent, s.Name, took(s.Start.Sub(start)), took(time.Duration(s.Millis*float64(time.Millisecond))), attrText(s.Attrs), mark)
			printLogs(logsOf[s.SpanID], indent+"   ")
			walk(s.SpanID, indent+"   ")
		}
	}
	printLogs(logsOf[""], "")
	walk("", "")
}

// attrText is the attributes worth a line: who and what, not the words said.
func attrText(a map[string]any) string {
	var parts []string
	for _, k := range []string{"actor.kind", "actor.id", "target.kind", "target.id", "slot", "slot.sent", "errand.verdict", "read.how", "push", "push.held_by", "http.response.status_code"} {
		if v, ok := a[k]; ok && fmt.Sprint(v) != "" {
			parts = append(parts, k+"="+fmt.Sprint(v))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return "  [" + strings.Join(parts, " ") + "]"
}

func init() {
	tracesListCmd.Flags().String("since", "", "From when: RFC 3339, or a duration back (2h, 7d); default 24h")
	tracesListCmd.Flags().String("until", "", "Until when (default now)")
	tracesListCmd.Flags().String("want", "", "Only traces about this want (id)")
	tracesListCmd.Flags().String("character", "", "Only traces about this character (id)")
	tracesListCmd.Flags().Int("limit", 50, "At most this many")
	tracesListCmd.Flags().StringP("output", "o", "", "yaml or json: the list, not the table")
	tracesGetCmd.Flags().StringP("output", "o", "", "yaml or json: the spans and logs, not the tree")
	TracesCmd.AddCommand(tracesListCmd, tracesGetCmd)
}
