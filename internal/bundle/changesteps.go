package bundle

import (
	"fmt"
	"strings"
	"sync"

	"github.com/kojio145/palaterm/internal/guard"
	"github.com/kojio145/palaterm/internal/profile"
)

// ChangeSteps lists the steps of p whose typed text reads as a change to
// the device by guard.Check ("ログイン手順 3: write memory（設定の保存）"):
// the lines an OS profile types at login, for the pager, at the disconnect
// or as an answer go out on every run, with no 変更コマンドの確認 and no
// 予約 refusal of their own, so a shared profile could carry one unseen
// (review 2026-12-10). Shown on the import screen for a look first, like
// SecretSteps; what the steps do is not changed. A line a built-in
// profile types itself (Comware's system-view, FortiOS's config system
// console, IX's svintr-config, Yamaha's administrator) is no news and is
// not listed, or every bundle with such a profile would warn (review
// 2026-12-10 diff review).
func ChangeSteps(p profile.Profile) []string {
	builtin := builtinStepTexts()
	var out []string
	lists := []struct {
		label string
		steps []profile.Step
	}{{"ログイン手順", p.Login}, {"ページ送り手順", p.Pager}, {"切断手順", p.Disconnect}, {"応答", p.Answers}}
	for _, l := range lists {
		for i, st := range l.steps {
			for _, text := range stepTexts(st) {
				if builtin[text] {
					continue
				}
				if hits := guard.Check([]string{text}); len(hits) > 0 {
					out = append(out, fmt.Sprintf("%s %d: %s（%s）", l.label, i+1, hits[0].Text, hits[0].Reason))
					break
				}
			}
		}
	}
	return out
}

// stepTexts is what a step types, as command lines: Send as written, and
// SendRaw cut at its line ends (a raw "conf t\rwrite\r" is two lines),
// then also at every other control character but the tab: a raw
// "\x03reload\r" or "show clock\x15reload\r" types "reload" on a line of
// its own, and read with the key in front it was not listed (review
// 2026-12-10, sixth). The lines as cut at the line ends alone stay: a
// device that drops a stray control character reads them whole.
func stepTexts(st profile.Step) []string {
	var out []string
	if s := strings.TrimSpace(st.Send); s != "" {
		out = append(out, s)
	}
	seen := map[string]bool{}
	add := func(lines []string) {
		for _, line := range lines {
			if s := strings.TrimSpace(line); s != "" && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	add(strings.FieldsFunc(st.SendRaw, func(r rune) bool { return r == '\r' || r == '\n' }))
	add(strings.FieldsFunc(st.SendRaw, func(r rune) bool { return r < 0x20 && r != '\t' || r == 0x7f }))
	return out
}

var builtinTexts = sync.OnceValue(func() map[string]bool {
	m := map[string]bool{}
	for _, p := range profile.Defaults() {
		for _, steps := range [][]profile.Step{p.Login, p.Pager, p.Disconnect, p.Answers, profile.DefaultAnswers(p.Key)} {
			for _, st := range steps {
				for _, text := range stepTexts(st) {
					m[text] = true
				}
			}
		}
	}
	return m
})

// builtinStepTexts is every line the built-in profiles type.
func builtinStepTexts() map[string]bool { return builtinTexts() }
