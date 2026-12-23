package history

import (
	"fmt"
	"strings"
)

// LogCommand is a command typed in a log and the line it is on.
type LogCommand struct {
	Name string `json:"name"`
	Line int    `json:"line"` // 1-based
}

// LogCommands lists the commands typed in a log, in the order typed, for
// the log window's 「コマンドへ移動」: the prompt lines the comparison
// window's command list goes by (promptParts). A command typed again is
// listed again, numbered ("show version (2)"); at most maxJumps.
func LogCommands(text string) []LogCommand {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	var out []LogCommand
	seen := map[string]int{}
	for i, line := range strings.Split(text, "\n") {
		m := promptParts(strings.TrimRight(line, " \t"))
		if m == nil {
			continue
		}
		cmd := strings.Join(strings.Fields(m[2]), " ")
		if cmd == "" {
			continue
		}
		if len(out) >= maxJumps {
			break
		}
		seen[cmd]++
		name := cmd
		if n := seen[cmd]; n > 1 {
			name = fmt.Sprintf("%s (%d)", cmd, n)
		}
		out = append(out, LogCommand{Name: name, Line: i + 1})
	}
	return out
}
