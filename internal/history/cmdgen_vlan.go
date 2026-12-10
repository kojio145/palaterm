package history

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// VLAN lists put back by their difference, and the rows a list shares with
// another statement (review 2026-12-05). A list of VLANs is a set: taking
// it from B's to A's removes the VLANs only B has and adds the ones only A
// has. "no vlan 1,10,20,30" then "vlan 1,10,20" deletes VLANs nobody
// changed — and everything that hangs on them — for a moment.

// oddSide: a changed row ("~") pairs two lines; when only one of them is a
// line of a list that is taken as a set, the other one is an ordinary
// statement of its own and gets the ordinary one-line rule — put back when
// it is A's, negated when it is B's. Leaving it out lost the statement
// (D-1: "undo port trunk pvid vlan 20" never came out).
func (w *cmdWriter) oddSide(row int, isList func(string) bool, negate func(string) string) []CmdLine {
	l := w.res.Lines[row]
	if l.Kind != "~" {
		return nil
	}
	la, lb := isList(l.A), isList(l.B)
	switch {
	case la && !lb:
		return []CmdLine{w.line(negate(l.B), row)}
	case lb && !la:
		return []CmdLine{w.line(l.A, row)}
	}
	return nil
}

// ---- cisco ----

var (
	// ciscoVlanIDs: a top-level line that only names VLANs ("vlan 30",
	// "vlan 1,10,20-25").
	ciscoVlanIDs = regexp.MustCompile(`(?i)^vlan\s+(\d[\d,\-]*)$`)
	// subVlanList: lists under a key that take "no <key> <some of them>":
	// DHCP snooping's VLANs and an MST instance's (IOS lists the latter
	// with a space after each comma).
	subVlanList = regexp.MustCompile(`(?i)^(\s*)(ip dhcp snooping vlan|instance\s+\d+\s+vlan)\s+(\d[\d,\-\s]*)$`)
)

func isCiscoVlanIDs(s string) bool { return ciscoVlanIDs.MatchString(strings.TrimSpace(s)) }

func ciscoVlanIDSet(s string) map[int]bool {
	m := ciscoVlanIDs.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return nil
	}
	return vlanSet(m[1])
}

// subVlanDelta: "ip dhcp snooping vlan 10,20" / "instance 1 vlan 10,20"
// changed to another list of the same key: B's extra VLANs are taken off,
// A's missing ones put on. ok false: not such a pair.
func (w *cmdWriter) subVlanDelta(a, b string, row int) ([]CmdLine, bool) {
	ma, mb := subVlanList.FindStringSubmatch(a), subVlanList.FindStringSubmatch(b)
	if ma == nil || mb == nil {
		return nil, false
	}
	key := strings.Join(strings.Fields(ma[2]), " ")
	if !strings.EqualFold(key, strings.Join(strings.Fields(mb[2]), " ")) {
		return nil, false
	}
	setA, setB := vlanSet(strings.Join(strings.Fields(ma[3]), "")), vlanSet(strings.Join(strings.Fields(mb[3]), ""))
	if len(setA) == 0 || len(setB) == 0 {
		return nil, false
	}
	var out []CmdLine
	if extra := vlanDiff(setB, setA); extra != "" {
		out = append(out, w.line(ma[1]+"no "+key+" "+extra, row))
	}
	if gone := vlanDiff(setA, setB); gone != "" {
		out = append(out, w.line(ma[1]+key+" "+gone, row))
	}
	return out, true
}

// vlanIDs is what a listing says about which VLANs exist, both sides: its
// top-level VLAN lines ("vlan 1,10,20", "vlan 30" with nothing under it)
// and its VLAN blocks ("vlan 30" / " name lab-c"). A VLAN is there when
// either names it — IOS moves a VLAN from the list to a block when it
// gets a name, NX-OS and VRP list every VLAN and give a named one a block
// too, Comware splits a range around a named VLAN — so the lines and the
// blocks are read together: a VLAN that both sides have, in whatever
// form, is never deleted (review 2026-12-05, second pass).
type vlanIDs struct {
	// active: the VLAN lines are taken as one set. Not so when no side has
	// a block and only one side has such lines (they then go line by line,
	// as before).
	active         bool
	rows           map[int]bool // the rows of the VLAN lines (when active)
	existA, existB map[int]bool
	first          int // the first changed row of the VLAN lines (-1 none)
	read           func(string) (map[int]bool, bool)
	done           bool // the difference of the lines is written
	// kidsA / kidsB: per VLAN, the lines its blocks hold on each side
	// (whatever the heading: "vlan 10" or "vlan 10,20").
	kidsA, kidsB map[int]map[string]bool
	// The words in front of the VLANs: "vlan " / "no vlan " (or "vlan
	// configuration " / "no vlan configuration ").
	prefix, delPrefix string
	keep1             bool // VLAN 1 is always there and never deleted
}

const whyVlanInside = "VLAN の中の設定は手で確認"

func vlanNorm(s string) string { return strings.Join(strings.Fields(s), " ") }

func ciscoVlanRead(s string) (map[int]bool, bool) {
	set := ciscoVlanIDSet(s)
	return set, len(set) > 0
}

// vlanIDLists reads the VLAN lines and VLAN blocks at the top level of
// both sides. skip: rows that are something else (an ACL's, a header's).
func (w *cmdWriter) vlanIDLists(tree []*cnode, skip map[int]bool, read func(string) (map[int]bool, bool)) *vlanIDs {
	lines := w.res.Lines
	v := &vlanIDs{rows: map[int]bool{}, existA: map[int]bool{}, existB: map[int]bool{}, first: -1, read: read,
		kidsA: map[int]map[string]bool{}, kidsB: map[int]map[string]bool{}, prefix: "vlan ", delPrefix: "no vlan ", keep1: true}
	kids := func(into map[int]map[string]bool, ids map[int]bool, n *cnode, a bool) {
		for id := range ids {
			if into[id] == nil {
				into[id] = map[string]bool{}
			}
			for _, k := range n.kids {
				kl := lines[k.row]
				switch {
				case a && kl.Kind != "+":
					into[id][vlanNorm(kl.A)] = true
				case !a && kl.Kind != "-":
					into[id][vlanNorm(kl.B)] = true
				}
			}
		}
	}
	listA, listB, blocks := false, false, false
	for _, n := range tree {
		if skip[n.row] || n.banner {
			continue
		}
		l := lines[n.row]
		in := false
		if l.Kind != "+" {
			if set, ok := read(l.A); ok {
				in = true
				for id := range set {
					v.existA[id] = true
				}
				kids(v.kidsA, set, n, true)
				listA = listA || !n.head
			}
		}
		if l.Kind != "-" {
			if set, ok := read(l.B); ok {
				in = true
				for id := range set {
					v.existB[id] = true
				}
				kids(v.kidsB, set, n, false)
				listB = listB || !n.head
			}
		}
		switch {
		case !in:
		case n.head:
			blocks = true
		default:
			v.rows[n.row] = true
			if l.Kind != "=" && v.first < 0 {
				v.first = n.row
			}
		}
	}
	v.active = blocks || (listA && listB)
	if !v.active {
		v.rows = map[int]bool{}
	}
	// VLAN 1 is there whether the listing names it or not (IOS does not):
	// a block of its settings that only B has is no VLAN to delete — the
	// device refuses "no vlan 1" and the settings would stay (E-4).
	v.existA[1], v.existB[1] = true, true
	return v
}

// vlanCfgRead: "vlan configuration 10,20" (NX-OS: settings of VLANs,
// apart from the VLANs themselves).
var vlanCfgHead = regexp.MustCompile(`(?i)^vlan\s+configuration\s+(\d[\d,\-]*)$`)

func vlanCfgRead(s string) (map[int]bool, bool) {
	m := vlanCfgHead.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return nil, false
	}
	set := vlanSet(m[1])
	return set, len(set) > 0
}

// vlanCfgBlocks reads the "vlan configuration" blocks of both sides the
// way vlanIDLists reads the VLAN blocks: per VLAN, the lines each side
// holds. "There" means: has such a block.
func (w *cmdWriter) vlanCfgBlocks(tree []*cnode, skip map[int]bool) *vlanIDs {
	v := w.vlanIDLists(tree, skip, vlanCfgRead)
	v.active, v.rows = false, map[int]bool{}
	delete(v.existA, 1)
	delete(v.existB, 1)
	for id := range v.kidsA {
		v.existA[id] = true
	}
	for id := range v.kidsB {
		v.existB[id] = true
	}
	v.prefix, v.delPrefix, v.keep1 = "vlan configuration ", "no vlan configuration ", false
	return v
}

// inB: some of the VLANs are B's too.
func (v *vlanIDs) inB(ids map[int]bool) bool {
	for id := range ids {
		if v.existB[id] {
			return true
		}
	}
	return false
}

// inA: some of the VLANs are A's too.
func (v *vlanIDs) inA(ids map[int]bool) bool {
	for id := range ids {
		if v.existA[id] {
			return true
		}
	}
	return false
}

// onlyB: the VLANs of ids that A lacks (VLAN 1 is never one to delete).
func (v *vlanIDs) onlyB(ids map[int]bool) map[int]bool {
	out := map[int]bool{}
	for id := range ids {
		if !v.existA[id] && !(v.keep1 && id == 1) {
			out[id] = true
		}
	}
	return out
}

// vlanPlan: a VLAN block that cannot go the usual way — removed as a
// whole when only B has it, entered as a whole when only A has it, both
// when its heading changed — because a VLAN of its heading is on the
// other side too, with no block of its own or under another heading (IOS
// "vlan 20,30" → "vlan 20" + a named "vlan 30"; "vlan 10,20" with lines
// → "vlan 10,20,40" with the same lines). Removing the block would delete
// a VLAN A has; entering A's and then negating B's lines would take from
// A's VLANs a setting both sides have. Such a block is written per VLAN:
// only the lines the other side's blocks do not hold for that VLAN
// (review 2026-12-05, second and third pass). nested: it has a block
// inside, and is left to the hand.
func (w *cmdWriter) vlanPlan(n *cnode, v *vlanIDs) (planned, nested bool) {
	lines := w.res.Lines
	l := lines[n.row]
	if !n.head || n.banner {
		return false, false
	}
	idsA, okA := v.read(l.A)
	idsB, okB := v.read(l.B)
	switch {
	case l.Kind == "~":
		planned = (okB && v.inA(idsB)) || (okA && v.inB(idsA))
	case n.all(lines, "+"):
		planned = okB && v.inA(idsB)
	case n.all(lines, "-"):
		planned = okA && v.inB(idsA)
	case l.Kind == "=" && okA && okB:
		// The same heading on both sides, and a line that only one side
		// has under it is held by another block of the other side for the
		// same VLAN (NX-OS "vlan 1" the list line and "vlan 1" the named
		// block, paired the other way round): no change of that VLAN.
		for _, k := range n.kids {
			kl := lines[k.row]
			for id := range idsA {
				if kl.Kind == "+" && v.kidsA[id][vlanNorm(kl.B)] || kl.Kind == "-" && v.kidsB[id][vlanNorm(kl.A)] {
					planned = true
				}
			}
		}
	}
	if !planned {
		return false, false
	}
	for _, k := range n.kids {
		if k.head || len(k.kids) > 0 {
			return true, true
		}
	}
	return true, false
}

// vlanGroups: for the lines of a block on one side (a: A's), the VLANs
// of its heading that need each line — the ones for which the other
// side's blocks do not hold it — grouped by that set of VLANs, in the
// order of the lines. among: the VLANs of the heading that count.
type vlanGroup struct {
	ids  map[int]bool
	rows []int
}

func (w *cmdWriter) vlanGroups(n *cnode, v *vlanIDs, among map[int]bool, a bool) []vlanGroup {
	lines := w.res.Lines
	var out []vlanGroup
	at := map[string]int{}
	other := v.kidsB
	if !a {
		other = v.kidsA
	}
	for _, k := range n.kids {
		kl := lines[k.row]
		t := kl.B
		if a {
			t = kl.A
		}
		if kl.Noise || (a && kl.Kind == "+") || (!a && kl.Kind == "-") {
			continue
		}
		need := map[int]bool{}
		for id := range among {
			if !other[id][vlanNorm(t)] {
				need[id] = true
			}
		}
		if len(need) == 0 {
			continue
		}
		key := vlanDiff(need, map[int]bool{})
		i, ok := at[key]
		if !ok {
			i = len(out)
			at[key] = i
			out = append(out, vlanGroup{ids: need})
		}
		out[i].rows = append(out[i].rows, k.row)
	}
	return out
}

// vlanHeads: the VLANs the blocks delete on their own ("no vlan 30" for a
// block only B has) and create on their own (a block A has), so the
// difference of the VLAN lines does not say them a second time.
func (w *cmdWriter) vlanHeads(tree []*cnode, skip map[int]bool, v *vlanIDs) (del, add map[int]bool) {
	lines := w.res.Lines
	del, add = map[int]bool{}, map[int]bool{}
	for _, n := range tree {
		if !n.head || n.banner || skip[n.row] {
			continue
		}
		l := lines[n.row]
		planned, nested := w.vlanPlan(n, v)
		if nested {
			continue // nothing of it is written: the lines' difference creates and deletes
		}
		if l.Kind == "~" || n.all(lines, "+") {
			if ids, ok := v.read(l.B); ok {
				for id := range v.onlyB(ids) {
					del[id] = true
				}
			}
		}
		if l.Kind == "~" || l.Kind == "-" {
			if ids, ok := v.read(l.A); ok {
				// A planned block enters a VLAN only for a line of A's.
				entered := !planned
				for _, k := range n.kids {
					if lines[k.row].Kind != "+" {
						entered = true
					}
				}
				for id := range ids {
					if entered {
						add[id] = true
					}
				}
			}
		}
	}
	return del, add
}

// delta: the VLANs to delete (B's that A lacks; never VLAN 1, never one a
// block already deletes) and to create (A's that B lacks, bar the ones a
// block creates).
func (v *vlanIDs) delta(headDel, headAdd map[int]bool) (del, add map[int]bool) {
	del, add = map[int]bool{}, map[int]bool{}
	for id := range v.existB {
		if !v.existA[id] && id != 1 && !headDel[id] {
			del[id] = true
		}
	}
	for id := range v.existA {
		if !v.existB[id] && !headAdd[id] {
			add[id] = true
		}
	}
	return del, add
}

// ciscoVlanChunks writes the top-level VLAN lines of a Cisco-style
// listing back by their difference (once).
func (w *cmdWriter) ciscoVlanChunks(tree []*cnode, skip map[int]bool, v *vlanIDs) {
	if !v.active || v.done {
		return
	}
	v.done = true
	lines := w.res.Lines
	for _, n := range tree {
		if !v.rows[n.row] || lines[n.row].Kind == "=" {
			continue
		}
		if cl := w.oddSide(n.row, isCiscoVlanIDs, noToggle); len(cl) > 0 {
			ph, sub := ciscoPhase(cl[0].Text, false)
			w.add(chunk{lines: cl, phase: ph, sub: sub})
		}
	}
	del, add := v.delta(w.vlanHeads(tree, skip, v))
	none := map[int]bool{}
	if t := vlanDiff(del, none); t != "" {
		w.add(chunk{lines: []CmdLine{w.line("no vlan "+t, v.first)}, phase: phObjDel, sub: 5})
	}
	if t := vlanDiff(add, none); t != "" {
		w.add(chunk{lines: []CmdLine{w.line("vlan "+t, v.first)}, phase: phPre, sub: 0})
	}
}

// ciscoVlanHead writes a VLAN block that is written per VLAN (see
// vlanPlan): B's lines negated for the VLANs A has without them, the
// VLANs of B's heading A lacks deleted, A's lines entered for the VLANs
// B has without them. false: not such a block (it goes the usual way).
func (w *cmdWriter) ciscoVlanHead(n *cnode, v *vlanIDs) bool {
	planned, nested := w.vlanPlan(n, v)
	if !planned {
		return false
	}
	lines := w.res.Lines
	l := lines[n.row]
	if nested {
		w.add(chunk{lines: []CmdLine{w.note(strings.TrimSpace(rowText(l)), whyVlanInside, n.row)}, phase: phOther, sub: 5})
		return true
	}
	block := func(g vlanGroup, text func(DiffLine) string) {
		head := v.prefix + vlanDiff(g.ids, map[int]bool{})
		c := chunk{}
		c.phase, c.sub = ciscoPhase(head, false)
		c.lines = append(c.lines, w.ctx(head, n.row))
		for _, r := range g.rows {
			c.lines = append(c.lines, w.line(text(lines[r]), r))
		}
		c.lines = append(c.lines, w.ctx(exitFor(head, l.Depth), -1))
		w.add(c)
	}
	if l.Kind != "-" {
		if ids, ok := v.read(l.B); ok {
			kept := map[int]bool{}
			for id := range ids {
				if v.existA[id] {
					kept[id] = true
				}
			}
			for _, g := range w.vlanGroups(n, v, kept, false) {
				block(g, func(kl DiffLine) string { return noToggle(kl.B) })
			}
			if t := vlanDiff(v.onlyB(ids), map[int]bool{}); t != "" {
				w.add(chunk{lines: []CmdLine{w.line(v.delPrefix+t, n.row)}, phase: phObjDel, sub: 5})
			}
		} else {
			w.add(w.removeBlock(strings.TrimSpace(l.B), n.row))
		}
	}
	if l.Kind != "+" {
		if ids, ok := v.read(l.A); ok {
			for _, g := range w.vlanGroups(n, v, ids, true) {
				block(g, func(kl DiffLine) string { return kl.A })
			}
		} else {
			old := strings.TrimSpace(l.A)
			a := chunk{}
			a.phase, a.sub = ciscoPhase(old, false)
			a.lines = append(a.lines, w.ctx(old, n.row))
			w.wholeBlock(n, &a)
			a.lines = append(a.lines, w.ctx(exitFor(old, l.Depth), -1))
			w.add(a)
		}
	}
	return true
}

// ---- comware / VRP ----

// cwVlanIDs: a top-level line that only names VLANs — Comware's "vlan 30"
// / "vlan 10 to 20", VRP's "vlan batch 10 20 30 to 35".
var cwVlanIDs = regexp.MustCompile(`(?i)^vlan\s+(batch\s+)?(\d+(?:\s+(?:to\s+)?\d+)*)$`)

func isCwVlanIDs(s string) bool { return cwVlanIDs.MatchString(strings.TrimSpace(s)) }

// cwVlanRange: such a line that enters no view, a range or a batch
// ("vlan 20 to 30", "vlan batch 20 30"); "vlan 20" alone enters the VLAN's.
func cwVlanRange(s string) bool {
	m := cwVlanIDs.FindStringSubmatch(strings.TrimSpace(s))
	return m != nil && (m[1] != "" || len(strings.Fields(m[2])) > 1)
}

func cwVlanIDSet(s string) (map[int]bool, bool) {
	m := cwVlanIDs.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return nil, false
	}
	return comwareVlanSet(m[2])
}

// comwareVlanLists is vlanIDLists for Comware / VRP. batch: the lines are
// VRP's "vlan batch". A listing that mixes the two forms on its VLAN
// lines is left line by line.
func (w *cmdWriter) comwareVlanLists(tree []*cnode, skip map[int]bool) (v *vlanIDs, batch bool) {
	v = w.vlanIDLists(tree, skip, cwVlanIDSet)
	lines := w.res.Lines
	plain := false
	for _, n := range tree {
		if !v.rows[n.row] {
			continue
		}
		for _, s := range []string{lines[n.row].A, lines[n.row].B} {
			if m := cwVlanIDs.FindStringSubmatch(strings.TrimSpace(s)); m != nil {
				if m[1] != "" {
					batch = true
				} else if strings.Contains(strings.TrimSpace(m[2]), " ") {
					plain = true // a range or several: Comware's own form (one VLAN alone is VRP's too)
				}
			}
		}
	}
	if batch && plain {
		v.active, v.rows = false, map[int]bool{}
	}
	return v, batch
}

// comwareVlanDel / Add: the lines that delete / create VLANs. VRP's "vlan
// batch" takes ten items a line and stays in the system view. Comware's
// "vlan" takes one VLAN or one range a line (Comware 5), and with one
// VLAN it enters that VLAN's view: a "quit" follows it.
func (w *cmdWriter) comwareVlanDel(set map[int]bool, batch bool, row int) []CmdLine {
	var out []CmdLine
	if batch {
		for _, t := range comwareVlanTexts(set, map[int]bool{}) {
			out = append(out, w.line("undo vlan batch "+t, row))
		}
		return out
	}
	for _, item := range vlanItems(set) {
		out = append(out, w.line("undo vlan "+item, row))
	}
	return out
}

func (w *cmdWriter) comwareVlanAdd(set map[int]bool, batch bool, row int) []CmdLine {
	var out []CmdLine
	if batch {
		for _, t := range comwareVlanTexts(set, map[int]bool{}) {
			out = append(out, w.line("vlan batch "+t, row))
		}
		return out
	}
	for _, item := range vlanItems(set) {
		out = append(out, w.line("vlan "+item, row))
		if _, err := strconv.Atoi(item); err == nil {
			out = append(out, w.ctx("quit", -1))
		}
	}
	return out
}

// comwareVlanChunks writes the top-level VLAN lines of a Comware / VRP
// listing back by their difference (once).
func (w *cmdWriter) comwareVlanChunks(tree []*cnode, skip map[int]bool, v *vlanIDs, batch bool) {
	if !v.active || v.done {
		return
	}
	v.done = true
	lines := w.res.Lines
	for _, n := range tree {
		if !v.rows[n.row] || lines[n.row].Kind == "=" {
			continue
		}
		if cl := w.oddSide(n.row, isCwVlanIDs, undoToggle); len(cl) > 0 {
			sub := 5
			if strings.HasPrefix(strings.TrimSpace(cl[0].Text), "undo ") {
				sub = 4
			}
			w.add(chunk{lines: w.quitAfterViews(cl), phase: phOther, sub: sub})
		}
	}
	del, add := v.delta(w.vlanHeads(tree, skip, v))
	if undo := w.comwareVlanDel(del, batch, v.first); len(undo) > 0 {
		w.add(chunk{lines: undo, phase: phOther, sub: 4})
	}
	if mk := w.comwareVlanAdd(add, batch, v.first); len(mk) > 0 {
		w.add(chunk{lines: mk, phase: phOther, sub: 5})
	}
}

// vlanItems lists a set as Comware writes it, one VLAN or one range an
// item ("15", "21 to 25").
func vlanItems(set map[int]bool) []string {
	d := vlanDiff(set, map[int]bool{})
	if d == "" {
		return nil
	}
	items := strings.Split(d, ",")
	for i, it := range items {
		items[i] = strings.ReplaceAll(it, "-", " to ")
	}
	return items
}

// cwVlanPerID: more VLANs than this to enter one by one ("vlan 10" /
// line / "quit" each — a range does not enter a view) and the block is
// left to the hand.
const cwVlanPerID = 32

// comwareVlanHead is ciscoVlanHead for Comware / VRP: a VLAN's view is
// entered one VLAN at a time.
func (w *cmdWriter) comwareVlanHead(n *cnode, v *vlanIDs, batch bool) bool {
	planned, nested := w.vlanPlan(n, v)
	if !planned {
		return false
	}
	lines := w.res.Lines
	l := lines[n.row]
	if nested {
		w.add(chunk{lines: []CmdLine{w.note(strings.TrimSpace(rowText(l)), whyVlanInside, n.row)}, phase: phOther, sub: 5})
		return true
	}
	block := func(g vlanGroup, text func(r int) []CmdLine) {
		if len(g.ids) > cwVlanPerID {
			w.add(chunk{lines: []CmdLine{w.note(strings.TrimSpace(rowText(l)), whyVlanInside, n.row)}, phase: phOther, sub: 5})
			return
		}
		var ids []int
		for id := range g.ids {
			ids = append(ids, id)
		}
		sort.Ints(ids)
		for _, id := range ids {
			c := chunk{phase: phOther, sub: 5}
			c.lines = append(c.lines, w.ctx("vlan "+strconv.Itoa(id), n.row))
			for _, r := range g.rows {
				c.lines = append(c.lines, text(r)...)
			}
			if len(c.lines) > 1 {
				c.lines = append(c.lines, w.ctx("quit", -1))
				w.add(c)
			}
		}
	}
	if l.Kind != "-" {
		if ids, ok := v.read(l.B); ok {
			kept := map[int]bool{}
			for id := range ids {
				if v.existA[id] {
					kept[id] = true
				}
			}
			for _, g := range w.vlanGroups(n, v, kept, false) {
				block(g, func(r int) []CmdLine {
					if w.cw != nil && w.cw.side[r] != 0 {
						return w.headerRow(r) // a header's line listed under the VLAN: never negated
					}
					return w.comwareUndo(lines[r].B, r)
				})
			}
			if undo := w.comwareVlanDel(v.onlyB(ids), batch, n.row); len(undo) > 0 {
				w.add(chunk{lines: undo, phase: phOther, sub: 4})
			}
		} else {
			w.add(chunk{lines: []CmdLine{w.line("undo "+strings.TrimSpace(l.B), n.row)}, phase: phOther, sub: 4})
		}
	}
	if l.Kind != "+" {
		if ids, ok := v.read(l.A); ok {
			for _, g := range w.vlanGroups(n, v, ids, true) {
				block(g, func(r int) []CmdLine {
					if w.cw != nil && w.cw.side[r] != 0 {
						return w.headerRow(r)
					}
					return []CmdLine{w.line(lines[r].A, r)}
				})
			}
		} else {
			old := strings.TrimSpace(l.A)
			a := chunk{phase: phOther, sub: 5}
			a.lines = append(a.lines, w.ctx(old, n.row))
			w.wholeBlock(n, &a)
			a.lines = append(a.lines, w.ctx("quit", -1))
			w.add(a)
		}
	}
	return true
}

// ---- yamaha ----

// yamahaIDWords: how many leading words name the entry a Yamaha line
// sets — "ipsec ike <item> <number>", "ipsec sa policy <number>",
// "schedule at <number>", "ip route <destination>", "ip filter <number>", "ip filter
// dynamic <number>", "nat descriptor type <number>", "nat descriptor
// masquerade static <number> <id>", "dhcp scope <number>" … Two lines that
// share them set the same entry (typing A's replaces B's); otherwise B's
// is another entry, which stays until it is removed. 2 for any other
// command: the first two words, as before.
func yamahaIDWords(f []string) int {
	if len(f) < 3 {
		return 2
	}
	num := func(s string) bool { _, err := strconv.Atoi(s); return err == nil }
	switch {
	case (f[0] == "ip" || f[0] == "ipv6") && f[1] == "route":
		return 3
	case (f[0] == "ip" || f[0] == "ipv6") && f[1] == "filter":
		switch {
		case num(f[2]):
			return 3
		case f[2] == "dynamic" && len(f) > 3 && num(f[3]):
			return 4
		}
	case f[0] == "nat" && f[1] == "descriptor":
		for i := 2; i < len(f) && i < 5; i++ {
			if !num(f[i]) {
				continue
			}
			if f[i-1] == "static" && i+1 < len(f) {
				return i + 2 // the descriptor and the entry's own number
			}
			return i + 1
		}
	case f[0] == "ipsec" && f[1] == "ike":
		// "ipsec ike pre-shared-key 1 …", "ipsec ike keepalive use 1 on":
		// the item's words, then the gateway's number — for the items
		// known to take it there. "ipsec ike retry 10 5" has none: its
		// numbers are the setting (the first two words, as before).
		switch {
		case yamahaIkeItem1[f[2]] && len(f) > 3 && num(f[3]):
			return 4
		case len(f) > 4 && yamahaIkeItem2[f[2]+" "+f[3]] && num(f[4]):
			return 5
		}
	case f[0] == "ipsec" && f[1] == "sa" && f[2] == "policy" && len(f) > 3 && num(f[3]):
		return 4
	case f[0] == "schedule" && f[1] == "at" && num(f[2]):
		return 3
	case f[0] == "dhcp" && f[1] == "scope":
		switch {
		case num(f[2]):
			return 3
		case f[2] == "option" && len(f) > 3 && num(f[3]):
			return 4
		case f[2] == "bind" && len(f) > 4 && num(f[3]):
			return 5 // the scope and the address
		}
	}
	return 2
}

// The items of "ipsec ike" that are set per gateway, the gateway's number
// right after them.
var (
	yamahaIkeItem1 = map[string]bool{"pre-shared-key": true, "encryption": true, "group": true, "hash": true, "pfs": true, "always-on": true, "nat-traversal": true, "version": true, "esp-encapsulation": true}
	yamahaIkeItem2 = map[string]bool{"remote address": true, "local address": true, "remote id": true, "local id": true, "remote name": true, "local name": true, "keepalive use": true, "keepalive log": true, "payload type": true}
)

// yamahaSameEntry: the two lines set the same entry.
func yamahaSameEntry(a, b string) bool {
	fa, fb := strings.Fields(strings.ToLower(a)), strings.Fields(strings.ToLower(b))
	n := yamahaIDWords(fa)
	if m := yamahaIDWords(fb); m > n {
		n = m
	}
	if n <= 2 {
		return firstWords(a, 2) == firstWords(b, 2)
	}
	if len(fa) < n || len(fb) < n {
		return false
	}
	for i := 0; i < n; i++ {
		if fa[i] != fb[i] {
			return false
		}
	}
	return true
}
