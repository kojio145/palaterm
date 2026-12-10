package history

import (
	"regexp"
	"strings"
)

// Comware's multi-line headers ("header motd %" … "%"), and the top level
// of a Comware / VRP listing.
//
// The text of a header is not a command: "undo <a line of the text>" would
// be typed to the device as one. And the comparison's tree cannot be
// trusted next to one: a line of the text at the left margin becomes the
// parent of the indented global lines that follow the header (Comware 5
// lists them one space in), so when the text gains or loses a line the
// same global line shows up as removed under the old parent and added
// under the new one. Written as commands that is "put back, then undo" of
// a setting nobody changed (review 2026-12-05, second pass).
//
// So the rows the tree hung under a header's line go back to the top
// level (comwareLift), where the same statement — or the same block,
// heading and lines — removed on one side and added on the other cancels
// out (comwareCancel). Only whole top-level rows cancel: a line inside a
// block is that block's, and is never written without its heading (third
// pass, A-1). What is left is a real difference. When a header's own
// lines changed it is still written as lines to check by hand, never as
// commands (the reviewers' call: the tree is not to be trusted there);
// otherwise it goes the usual way.

// cwHeaderHead: the first line of a Comware header whose text goes on
// over the next lines: the character after the kind is the delimiter, and
// the text ends with the line that ends on it.
var cwHeaderHead = regexp.MustCompile(`(?i)^header\s+(?:motd|login|shell|legal|incoming)\s+(\S)(.*)$`)

// vrpHeaderHead: VRP's form, the text in double quotes
// ("header login information "text…"); it ends with the line that ends
// on the closing quote.
var vrpHeaderHead = regexp.MustCompile(`(?i)^header\s+(?:login|shell)\s+information\s+"(.*)$`)

// cwHeaderMax: a header's text is a few lines; a "header" that does not
// close within this many lines is not read as one.
const cwHeaderMax = 100

const (
	sideA uint8 = 1
	sideB uint8 = 2
)

// The reasons on the lines left to check by hand.
const (
	whyHeader     = "複数行の header は手で入れ直す"
	whyNearHeader = "header の直後の行: 入れ直すか手で確認"
	whyNearDrop   = "header の直後の行: 消すか手で確認"
	whyNearBlock  = "header の直後のブロック: 中の差分を手で確認"
)

// cwHeaders is what a Comware comparison knows about its multi-line
// headers and its top level. One per GenerateCommands, shared with the
// writers of nested blocks.
type cwHeaders struct {
	head  map[int]string    // row → its header's first line, when a side of the row is a line of a header
	side  map[int]uint8     // which side(s) of the row are lines of a header
	dirty bool              // a header's own lines changed
	near  map[int]bool      // rows the comparison put right under a line of a header
	gone  map[int]uint8     // the sides of a top-level row cancelled against the same statement on the other side
	skip  map[*cnode]bool   // top-level blocks that cancelled out, or are written with their pair
	pair  map[*cnode]*cnode // a block only A has → the block only B has with the same heading and other lines
	done  map[string]bool   // the headers already written as a note
	seen  map[int]bool      // rows already written as lines to check by hand
	// hide: the side of a changed row a node does not stand for. A row
	// that pairs a line of a block with a global line after the block's
	// "#" is two nodes: the block's line, and the global one at the top.
	hide  map[*cnode]uint8
	cur   uint8           // the hidden side of the node being written (see leafOf)
	same  map[string]bool // headers (by first line) whose text both sides have alike
	headB map[int]string  // row → B's header, when A's side of the row is another header's line
	// ends: headers both sides have whose closing line differs. The
	// comparison may not show that line ("lab b%" reads as a prompt), so
	// it is told from the logs (review 2026-12-10 B-3).
	ends map[string]bool
}

// headerBodies: the text of each header of a log (by its first line), as
// listed.
func headerBodies(raw []string, in map[int]string) map[string]string {
	out := map[string]string{}
	for i, l := range raw {
		if name, ok := in[i+1]; ok {
			out[name] += strings.TrimRight(l, " \t\r") + "\n"
		}
	}
	return out
}

// lastLine: the last line of a header's text (headerBodies).
func lastLine(body string) string {
	body = strings.TrimRight(body, "\n")
	return strings.TrimSpace(body[strings.LastIndex(body, "\n")+1:])
}

// leafOf is comwareLeaf for a node: the side the node does not stand for
// is left out.
func (w *cmdWriter) leafOf(n *cnode) ([]CmdLine, bool) {
	w.cw.cur = w.cw.hide[n]
	cl, ok := w.comwareLeaf(n.row)
	w.cw.cur = 0
	return cl, ok
}

// headerLines: the lines of a log (1-based) inside a multi-line Comware
// header, each with the header's first line. The closing line is looked
// up in the log itself (a bare delimiter is not a row of the comparison);
// a header whose end is not found is not read as one.
func headerLines(raw []string) map[int]string {
	var out map[int]string
	for i := 0; i < len(raw); i++ {
		head := strings.TrimSpace(raw[i])
		var delim string
		if v := vrpHeaderHead.FindStringSubmatch(head); v != nil {
			// VRP's text in quotes over several lines (review 2026-12-10).
			if strings.Contains(v[1], `"`) {
				continue // closed on the same line
			}
			delim = `"`
		} else {
			m := cwHeaderHead.FindStringSubmatch(head)
			if m == nil {
				continue
			}
			delim = m[1]
			if c := delim[0]; c >= 0x80 || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '"' {
				continue // a word (VRP's "header login information …"): not a delimiter
			}
			if strings.Contains(m[2], delim) {
				continue // closed on the same line
			}
		}
		end := -1
		for j := i + 1; j < len(raw) && j <= i+cwHeaderMax; j++ {
			t := strings.TrimSpace(raw[j])
			if strings.HasSuffix(t, delim) {
				end = j
				break
			}
			if promptLine.MatchString(t) {
				break
			}
		}
		if end < 0 {
			continue
		}
		if out == nil {
			out = map[int]string{}
		}
		for j := i; j <= end; j++ {
			out[j+1] = head
		}
		i = end
	}
	return out
}

// comwareHeaders reads the headers of both logs onto the rows of the
// comparison.
func (w *cmdWriter) comwareHeaders() *cwHeaders {
	lines := w.res.Lines
	h := &cwHeaders{head: map[int]string{}, side: map[int]uint8{}, near: map[int]bool{}, gone: map[int]uint8{},
		skip: map[*cnode]bool{}, pair: map[*cnode]*cnode{}, hide: map[*cnode]uint8{}, done: map[string]bool{}, seen: map[int]bool{}}
	inA, inB := headerLines(w.rawA), headerLines(w.rawB)
	if len(inA) == 0 && len(inB) == 0 {
		return h
	}
	// A header whose text is the same on both sides is no change, even
	// when the comparison filed its lines under another parent on each
	// side (review 2026-12-10).
	bodyA, bodyB := headerBodies(w.rawA, inA), headerBodies(w.rawB, inB)
	h.same, h.headB, h.ends = map[string]bool{}, map[int]string{}, map[string]bool{}
	for name, t := range bodyA {
		if u, ok := bodyB[name]; ok && u == t {
			h.same[name] = true
		} else if ok && lastLine(u) != lastLine(t) {
			h.ends[name] = true
			h.dirty = true
		}
	}
	for i, l := range lines {
		var nameA, nameB string
		if name, ok := inA[l.LineA]; ok && l.Kind != "+" {
			h.head[i], h.side[i] = name, h.side[i]|sideA
			nameA = name
		}
		if name, ok := inB[l.LineB]; ok && l.Kind != "-" {
			if h.side[i] == 0 {
				h.head[i] = name
			}
			h.side[i] |= sideB
			nameB = name
			if nameA != "" && nameA != name {
				h.headB[i] = name
			}
		}
		moved := (l.Kind == "+" || h.same[nameA]) && (l.Kind == "-" || h.same[nameB])
		if h.side[i] != 0 && l.Kind != "=" && !moved {
			h.dirty = true
		}
	}
	// The rows the comparison put right under a line of a header (its
	// rows come heading first, with their depth): really global lines.
	// By the comparison's own depths, not cmdTree's — cmdTree leaves
	// comment-like lines out, a header's "# text" among them.
	under, depth := false, 0
	for i, l := range lines {
		switch {
		case l.Noise:
		case h.side[i] != 0:
			under, depth = true, l.Depth
		case under && l.Depth > depth:
			if l.Depth == depth+1 {
				h.near[i] = true
			}
		default:
			under = false
		}
	}
	return h
}

// comwareLift takes out of their block the rows that are not really in
// it, and puts them at the top level right after it:
//
//   - what the tree hung under a line of a header's text;
//   - what comes after a "#" line at the margin. On Comware / VRP that
//     line closes the block; Comware 5 lists its global lines one space
//     in, so the ones after the interfaces looked like lines of the last
//     interface and were typed inside it (review 2026-12-05, E-1). A
//     block's own lines follow its heading with no "#" between.
func (w *cmdWriter) comwareLift(tree []*cnode) []*cnode {
	lines := w.res.Lines
	seps := func(raw []string) []int {
		out := make([]int, len(raw)+1)
		for i, l := range raw {
			out[i+1] = out[i]
			if strings.TrimRight(l, " \t\r") == "#" {
				out[i+1]++
			}
		}
		return out
	}
	sepA, sepB := seps(w.rawA), seps(w.rawB)
	between := func(sep []int, from, to int) bool {
		return from > 0 && to > from && to-1 < len(sep) && sep[to-1]-sep[from] > 0
	}
	// apart: the sides of k that a "#" line parts from p.
	apart := func(p, k *cnode) uint8 {
		lp, lk := lines[p.row], lines[k.row]
		var out uint8
		if lp.Kind != "+" && lk.Kind != "+" && !lk.Moved && between(sepA, lp.LineA, lk.LineA) {
			out |= sideA
		}
		if lp.Kind != "-" && lk.Kind != "-" && between(sepB, lp.LineB, lk.LineB) {
			out |= sideB
		}
		// A heading only one side has cannot hold a line of the other
		// side, and no heading holds a line that comes before it: such
		// a line is a global one the comparison filed here.
		if lk.Kind != "+" && !lk.Moved && (lp.Kind == "+" || lk.LineA < lp.LineA) {
			out |= sideA
		}
		if lk.Kind != "-" && (lp.Kind == "-" || lk.LineB < lp.LineB) {
			out |= sideB
		}
		return out
	}
	var lift func(n *cnode) []*cnode
	lift = func(n *cnode) []*cnode {
		var out, keep []*cnode
		for _, k := range n.kids {
			far := apart(n, k)
			switch {
			case w.cw.side[n.row] != 0 || (far != 0 && (lines[k.row].Kind != "~" || far == sideA|sideB || len(k.kids) > 0)):
				out = append(out, k)
			case far != 0:
				// One side is the block's own line, the other a global
				// line past the "#": the row is split.
				w.cw.hide[k] = far
				g := &cnode{row: k.row}
				w.cw.hide[g] = (sideA | sideB) &^ far
				keep = append(keep, k)
				out = append(out, g)
			default:
				keep = append(keep, k)
			}
			out = append(out, lift(k)...)
		}
		n.kids = keep
		return out
	}
	var top []*cnode
	for _, n := range tree {
		top = append(top, n)
		top = append(top, lift(n)...)
	}
	return top
}

func cwNorm(s string) string { return strings.Join(strings.Fields(s), " ") }

// comwareCancel finds, at the top level, what only looks like a change
// because its parent differed in the comparison: the same statement
// removed on one side and added on the other, and the same block (heading
// and lines) only A has and only B has. Two such blocks with the same
// heading and other lines are paired: they are one block that changed.
func (w *cmdWriter) comwareCancel(top []*cnode) {
	lines := w.res.Lines
	h := w.cw
	type stmt struct {
		row int
		key string
	}
	var minus, plus []stmt
	sides := func(n *cnode) {
		row := n.row
		l := lines[row]
		if l.Kind == "=" || isCwVlanIDs(l.A) || isCwVlanIDs(l.B) {
			return
		}
		if l.Kind != "+" && (h.side[row]|h.hide[n])&sideA == 0 {
			minus = append(minus, stmt{row, cwNorm(l.A)})
		}
		if l.Kind != "-" && (h.side[row]|h.hide[n])&sideB == 0 {
			plus = append(plus, stmt{row, cwNorm(l.B)})
		}
	}
	var sig func(n *cnode, a bool) string
	sig = func(n *cnode, a bool) string {
		t := lines[n.row].B
		if a {
			t = lines[n.row].A
		}
		var b strings.Builder
		b.WriteString(cwNorm(t) + "\x00(")
		for _, k := range n.kids {
			b.WriteString(sig(k, a) + "\x00")
		}
		b.WriteString(")")
		return b.String()
	}
	var blocksA, blocksB []*cnode
	for _, n := range top {
		l := lines[n.row]
		switch {
		case len(n.kids) == 0:
			sides(n)
		case h.side[n.row] != 0:
		case n.all(lines, "-"):
			if _, vlan := cwVlanIDSet(l.A); !vlan {
				blocksA = append(blocksA, n)
			}
		case n.all(lines, "+"):
			if _, vlan := cwVlanIDSet(l.B); !vlan {
				blocksB = append(blocksB, n)
			}
		}
	}
	used := make([]bool, len(plus))
	for _, m := range minus {
		for i, p := range plus {
			if used[i] || p.key != m.key || p.row == m.row {
				continue
			}
			used[i] = true
			h.gone[m.row] |= sideA
			h.gone[p.row] |= sideB
			break
		}
	}
	usedB := make([]bool, len(blocksB))
	// The same block first, then the same heading.
	for pass := 0; pass < 2; pass++ {
		for _, a := range blocksA {
			if h.skip[a] || h.pair[a] != nil {
				continue
			}
			for i, b := range blocksB {
				if usedB[i] || cwNorm(lines[a.row].A) != cwNorm(lines[b.row].B) {
					continue
				}
				same := sig(a, true) == sig(b, false)
				if pass == 0 && !same {
					continue
				}
				usedB[i] = true
				h.skip[b] = true
				if same {
					h.skip[a] = true
				} else {
					h.pair[a] = b
				}
				break
			}
		}
	}
}

// headerNote: one line to check by hand for a multi-line header that
// changed (the first time one of its rows comes up; nothing after that).
// A row that pairs the lines of two headers names both (review
// 2026-12-10 B-2).
func (w *cmdWriter) headerNote(row int) []CmdLine {
	var out []CmdLine
	for _, head := range []string{w.cw.head[row], w.cw.headB[row]} {
		if head == "" || w.cw.done[head] || w.cw.same[head] {
			continue
		}
		w.cw.done[head] = true
		out = append(out, w.note(head, whyHeader, row))
	}
	return out
}

// nearNotes: the sides of a row next to a changed header that did not
// cancel out, as lines to check by hand — B's to remove, A's to put back.
func (w *cmdWriter) nearNotes(row int) []CmdLine {
	l := w.res.Lines[row]
	var out []CmdLine
	if w.cw.seen[row] {
		return nil
	}
	w.cw.seen[row] = true
	if l.Kind == "=" {
		return nil
	}
	gone := w.cw.gone[row] | w.cw.cur
	if l.Kind != "-" && w.cw.side[row]&sideB == 0 && gone&sideB == 0 {
		out = append(out, w.note(strings.TrimSpace(l.B), whyNearDrop, row))
	}
	if l.Kind != "+" && w.cw.side[row]&sideA == 0 && gone&sideA == 0 {
		out = append(out, w.note(strings.TrimSpace(l.A), whyNearHeader, row))
	}
	return out
}

// headerRow writes a row a side of which is a line of a header: the note
// of its header when the row changed, and — when the row pairs the line
// with a statement — that statement to check by hand.
func (w *cmdWriter) headerRow(row int) []CmdLine {
	l := w.res.Lines[row]
	if l.Kind == "=" {
		return nil
	}
	return append(w.headerNote(row), w.nearNotes(row)...)
}

// byHand: a top-level row that goes out as lines to check by hand: one
// that sat right under a line of a header (or whose pair did) when a
// header's own lines changed — the tree is not to be trusted there.
func (w *cmdWriter) byHand(n *cnode) bool {
	if !w.cw.dirty {
		return false
	}
	if b := w.cw.pair[n]; b != nil && w.cw.near[b.row] {
		return true
	}
	return w.cw.near[n.row]
}

// kidTexts: the lines of a block, every level, as written on one side
// (indentation kept).
func (w *cmdWriter) kidTexts(n *cnode, a bool) []string {
	lines := w.res.Lines
	var out []string
	for _, k := range n.kids {
		l := lines[k.row]
		switch {
		case a && l.Kind != "+":
			out = append(out, l.A)
		case !a && l.Kind != "-":
			out = append(out, l.B)
		}
		out = append(out, w.kidTexts(k, a)...)
	}
	return out
}

// pairDiff: for two blocks with the same heading, B's lines A lacks and
// A's lines B lacks. flat: neither has a block inside.
func (w *cmdWriter) pairDiff(a, b *cnode) (drop, back []string, flat bool) {
	flat = true
	for _, n := range []*cnode{a, b} {
		for _, k := range n.kids {
			if len(k.kids) > 0 {
				flat = false
			}
		}
	}
	ta, tb := w.kidTexts(a, true), w.kidTexts(b, false)
	has := func(list []string, t string) bool {
		for _, x := range list {
			if cwNorm(x) == cwNorm(t) {
				return true
			}
		}
		return false
	}
	for _, t := range tb {
		if !has(ta, t) {
			drop = append(drop, t)
		}
	}
	for _, t := range ta {
		if !has(tb, t) {
			back = append(back, t)
		}
	}
	return drop, back, flat
}

// handTree writes a top-level row and what is under it as lines to check
// by hand: the heading, then what to remove and what to put back.
func (w *cmdWriter) handTree(n *cnode) []CmdLine {
	lines := w.res.Lines
	l := lines[n.row]
	if len(n.kids) == 0 {
		w.cw.cur = w.cw.hide[n]
		cl := w.nearNotes(n.row)
		w.cw.cur = 0
		return cl
	}
	w.cw.seen[n.row] = true
	var out []CmdLine
	switch b := w.cw.pair[n]; {
	case b != nil:
		drop, back, _ := w.pairDiff(n, b)
		out = append(out, w.note(strings.TrimSpace(l.A), whyNearBlock, n.row))
		for _, t := range drop {
			out = append(out, w.note(" "+strings.TrimSpace(t), whyNearDrop, b.row))
		}
		for _, t := range back {
			out = append(out, w.note(" "+strings.TrimSpace(t), whyNearHeader, n.row))
		}
	case n.all(lines, "+"):
		out = append(out, w.note(strings.TrimSpace(l.B), whyNearDrop, n.row))
	case n.all(lines, "-"):
		out = append(out, w.note(strings.TrimSpace(l.A), whyNearHeader, n.row))
		for _, t := range w.kidTexts(n, true) {
			out = append(out, w.note(" "+strings.TrimSpace(t), whyNearHeader, n.row))
		}
	case l.Kind != "=":
		// Another heading on each side: B's block goes, A's comes back.
		if l.Kind != "-" {
			out = append(out, w.note(strings.TrimSpace(l.B), whyNearDrop, n.row))
		}
		if l.Kind != "+" {
			out = append(out, w.note(strings.TrimSpace(l.A), whyNearHeader, n.row))
			for _, t := range w.kidTexts(n, true) {
				out = append(out, w.note(" "+strings.TrimSpace(t), whyNearHeader, n.row))
			}
		}
	default:
		out = append(out, w.note(strings.TrimSpace(l.A), whyNearBlock, n.row))
		var walk func(k *cnode)
		walk = func(k *cnode) {
			kl := lines[k.row]
			w.cw.seen[k.row] = true
			if kl.Kind != "-" && kl.Kind != "=" {
				out = append(out, w.note(" "+strings.TrimSpace(kl.B), whyNearDrop, k.row))
			}
			if kl.Kind != "+" && kl.Kind != "=" {
				out = append(out, w.note(" "+strings.TrimSpace(kl.A), whyNearHeader, k.row))
			}
			for _, kk := range k.kids {
				walk(kk)
			}
		}
		for _, k := range n.kids {
			walk(k)
		}
	}
	return out
}

// pairBlock writes two blocks with the same heading — one the comparison
// filed as only A's, one as only B's, under different parents — as the
// one block that changed: under its heading, B's extra lines undone and
// A's missing ones put back. A block with blocks inside is left to the
// hand.
func (w *cmdWriter) pairBlock(a, b *cnode) {
	drop, back, flat := w.pairDiff(a, b)
	if !flat {
		w.add(chunk{lines: w.handTree(a), phase: phOther, sub: 5})
		return
	}
	if len(drop)+len(back) == 0 {
		return
	}
	c := chunk{phase: phOther, sub: 5}
	c.lines = append(c.lines, w.ctx(strings.TrimSpace(w.res.Lines[a.row].A), a.row))
	for _, t := range drop {
		c.lines = append(c.lines, w.comwareUndo(t, b.row)...)
	}
	for _, t := range back {
		c.lines = append(c.lines, w.line(t, a.row))
	}
	c.lines = append(c.lines, w.ctx("quit", -1))
	w.add(c)
}

// headerLeftovers writes the rows of a header that the walk of the tree
// did not reach: cmdTree leaves out a row whose current line reads as a
// comment, and a header's "# text" paired with a statement is one — the
// statement must not be lost with it.
func (w *cmdWriter) headerLeftovers() {
	if !w.cw.dirty {
		return
	}
	for i, l := range w.res.Lines {
		if l.Noise || l.Kind == "=" || w.cw.seen[i] || w.cw.side[i] == 0 {
			continue
		}
		if cl := w.headerRow(i); len(cl) > 0 {
			w.add(chunk{lines: cl, phase: phOther, sub: 5})
		}
	}
	// A header whose closing line alone changed has no changed row.
	for i := range w.res.Lines {
		if w.cw.side[i] != 0 && w.cw.ends[w.cw.head[i]] {
			if cl := w.headerNote(i); len(cl) > 0 {
				w.add(chunk{lines: cl, phase: phOther, sub: 5})
			}
		}
	}
}

// cwEntersView: a statement that, typed on its own, leaves the session in
// a view of its own ("vlan 200", "interface Vlan-interface10", "public-key
// peer ops"). Only forms that are sure to: a "quit" after a line that
// enters none drops the session from the system view to the user view,
// which is worse than a missing one (as v1.10.11 had it). So no guessing
// from the comparison's own headings ("stp region-configuration" has
// lines under it, "stp bpdu-protection" enters nothing), and no form
// whose first words also start a plain global line.
var cwEntersView = regexp.MustCompile(`(?i)^(` + strings.Join([]string{
	`vlan\s+\d+`,
	`interface\s+\S.*`,
	`public-key peer\s+\S+`,
	`user-interface\s+((vty|aux|console|con|tty)\s+)?\d+(\s+\d+)?`,
	`line\s+(vty|aux|console|con|tty)\s+\d+(\s+\d+)?`,
	`line class\s+\S+`,
	`ospf(v3)?\s+\d+`,
	`bgp\s+\d+(\.\d+)?`,
	`acl\s+(ipv6\s+)?number\s+\d+`,
	`radius scheme\s+\S+`,
	`hwtacacs scheme\s+\S+`,
	`dhcp server ip-pool\s+\S+`,
	`stp region-configuration`,
	`ip vpn-instance\s+\S+`,
	`role name\s+\S+`,
	`traffic (classifier|behavior)\s+\S+`,
	`qos policy\s+\S+`,
	`route-policy\s+\S+\s+(permit|deny)\s+node\s+\d+`,
	`aaa`,
}, "|") + `)$`)

// quitAfterViews puts a "quit" after each such statement of a top-level
// row: the next command is meant for the system view (review 2026-12-05,
// E-5).
func (w *cmdWriter) quitAfterViews(cl []CmdLine) []CmdLine {
	var out []CmdLine
	for _, l := range cl {
		out = append(out, l)
		if t := strings.TrimSpace(l.Text); l.Note == "" && !l.Context && cwEntersView.MatchString(t) {
			out = append(out, w.ctx("quit", -1))
		}
	}
	return out
}
