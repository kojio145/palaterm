package history

import (
	"fmt"
	"math/rand"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// Final review 2026-12-05, second pass: the VLANs a listing names — in a
// list line or as a block — are one set. The generated commands are run
// against a model of the device: from one listing's VLANs they must reach
// the other's, and never delete on the way a VLAN the target has (a VLAN
// that is deleted and created again loses its ports for that moment).
// Lab values only.

// simVlan is one VLAN's settings: its name ("" none) and one more
// setting that is there or not ("mtu 9000" / "igmp-snooping enable").
type simVlan struct {
	name  string
	extra bool
}

// simVlans is a device's VLANs. VLAN 1 is always there.
type simVlans map[int]simVlan

func (s simVlans) ids() []int {
	var out []int
	for id := range s {
		out = append(out, id)
	}
	sort.Ints(out)
	return out
}

// simRuns groups sorted ids into runs of consecutive numbers.
func simRuns(ids []int) [][2]int {
	var out [][2]int
	for i := 0; i < len(ids); {
		j := i
		for j+1 < len(ids) && ids[j+1] == ids[j]+1 {
			j++
		}
		out = append(out, [2]int{ids[i], ids[j]})
		i = j + 1
	}
	return out
}

func simItems(ids []int, dash string) []string {
	var out []string
	for _, r := range simRuns(ids) {
		if r[0] == r[1] {
			out = append(out, strconv.Itoa(r[0]))
		} else {
			out = append(out, strconv.Itoa(r[0])+dash+strconv.Itoa(r[1]))
		}
	}
	return out
}

// simListing writes the VLANs as a device of the given kind lists them.
func simListing(kind string, s simVlans, rng *rand.Rand) string {
	// named: a block of its own. extras: no name but the other setting —
	// Cisco-style listings may put several under one heading. plain: no
	// setting, in the list lines (VLAN 1 only where the kind lists it).
	var named, extras, plain []int
	for _, id := range s.ids() {
		switch {
		case s[id].name != "":
			named = append(named, id)
		case s[id].extra:
			extras = append(extras, id)
		case id != 1:
			plain = append(plain, id)
		}
	}
	var b strings.Builder
	block := func(head, ind, word string, v simVlan, extra string, end string) {
		b.WriteString(head + "\n")
		if v.name != "" {
			b.WriteString(ind + word + " " + v.name + "\n")
		}
		if v.extra {
			b.WriteString(ind + extra + "\n")
		}
		b.WriteString(end)
	}
	switch kind {
	case "ios", "nxos":
		ind, end := " ", "!\n"
		if kind == "nxos" {
			ind, end = "  ", ""
			b.WriteString("lab-sw1# show running-config\n\nversion 9.3(5)\nhostname lab-sw1\nfeature interface-vlan\n")
			b.WriteString("vlan " + strings.Join(simItems(s.ids(), "-"), ",") + "\n")
		} else {
			b.WriteString("lab-sw1#show running-config\nBuilding configuration...\n!\nhostname lab-sw1\n!\n")
		}
		for _, id := range named {
			block("vlan "+strconv.Itoa(id), ind, "name", s[id], "mtu 9000", end)
		}
		// The VLANs with the other setting alone: one heading for all, or
		// one each.
		if len(extras) > 0 && rng.Intn(2) == 0 {
			block("vlan "+strings.Join(simItems(extras, "-"), ","), ind, "name", simVlan{extra: true}, "mtu 9000", end)
		} else {
			for _, id := range extras {
				block("vlan "+strconv.Itoa(id), ind, "name", s[id], "mtu 9000", end)
			}
		}
		if kind == "ios" {
			// The rest share list lines: one, or one per stretch.
			if rng.Intn(2) == 0 {
				if len(plain) > 0 {
					b.WriteString("vlan " + strings.Join(simItems(plain, "-"), ",") + "\n!\n")
				}
			} else {
				for _, r := range simRuns(plain) {
					b.WriteString("vlan " + strings.Join(simItems([]int{r[0], r[1]}[:1+btoi(r[0] != r[1])], "-"), "-") + "\n!\n")
				}
			}
			b.WriteString("interface Vlan1\n no ip address\n!\nend\nlab-sw1#\n")
		} else {
			b.WriteString("interface Vlan1\n  no ip address\n\nlab-sw1# \n")
		}
	case "cw5", "cw7":
		b.WriteString("<lab-sw1>display current-configuration\n#\n sysname lab-sw1\n#\n")
		if kind == "cw7" {
			if s[1] == (simVlan{}) {
				b.WriteString("vlan 1\n#\n")
			}
			// Comware 7 takes several items a line.
			items := simItems(plain, " to ")
			for i := 0; i < len(items); i += 10 {
				j := i + 10
				if j > len(items) {
					j = len(items)
				}
				b.WriteString("vlan " + strings.Join(items[i:j], " ") + "\n#\n")
			}
			for _, id := range s.ids() {
				if s[id] != (simVlan{}) {
					block("vlan "+strconv.Itoa(id), " ", "name", s[id], "igmp-snooping enable", "#\n")
				}
			}
		} else {
			// Comware 5: in order, a VLAN with settings splits the range
			// around it.
			var run []int
			flush := func() {
				for _, it := range simItems(run, " to ") {
					b.WriteString("vlan " + it + "\n#\n")
				}
				run = nil
			}
			for _, id := range s.ids() {
				if s[id] == (simVlan{}) {
					if id == 1 {
						b.WriteString("vlan 1\n#\n")
					} else {
						run = append(run, id)
					}
					continue
				}
				flush()
				block("vlan "+strconv.Itoa(id), " ", "name", s[id], "igmp-snooping enable", "#\n")
			}
			flush()
		}
		b.WriteString("interface GigabitEthernet1/0/1\n port link-mode bridge\n#\nreturn\n<lab-sw1>\n")
	case "vrp":
		b.WriteString("<lab-sw1>display current-configuration\n#\nsysname lab-sw1\n#\n")
		var all []int
		for _, id := range s.ids() {
			if id != 1 {
				all = append(all, id)
			}
		}
		items := simItems(all, " to ")
		for i := 0; i < len(items); i += 10 {
			j := i + 10
			if j > len(items) {
				j = len(items)
			}
			b.WriteString("vlan batch " + strings.Join(items[i:j], " ") + "\n")
		}
		b.WriteString("#\n")
		for _, id := range s.ids() {
			if s[id] != (simVlan{}) {
				block("vlan "+strconv.Itoa(id), " ", "description", s[id], "igmp-snooping enable", "#\n")
			}
		}
		b.WriteString("interface GigabitEthernet0/0/1\n port link-type access\n#\nreturn\n<lab-sw1>\n")
	}
	return b.String()
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

var (
	simCiscoVlan = regexp.MustCompile(`^(no )?vlan ([\d,\-]+)$`)
	simCwVlan    = regexp.MustCompile(`^(undo )?vlan (batch )?(\d+(?: (?:to )?\d+)*)$`)
	simSetting   = regexp.MustCompile(`^(no |undo )?(name|description)(?: (\S+))?$`)
	simExtra     = regexp.MustCompile(`^(no |undo )?(mtu 9000|igmp-snooping enable)$`)
)

// simApply runs the generated lines on a copy of from and says what went
// wrong on the way ("" nothing), given the VLANs of the target.
func simApply(kind string, g CmdGen, from, to simVlans) (simVlans, string) {
	s := simVlans{}
	for id, n := range from {
		s[id] = n
	}
	var cur []int // the VLAN view the session is in
	del := func(ids map[int]bool, text string) string {
		for id := range ids {
			if id == 1 {
				return fmt.Sprintf("%q deletes VLAN 1", text)
			}
			if _, keep := to[id]; keep {
				if _, there := s[id]; there {
					return fmt.Sprintf("%q deletes VLAN %d, which the target has", text, id)
				}
			}
			delete(s, id)
		}
		return ""
	}
	mk := func(ids map[int]bool) {
		for id := range ids {
			if _, ok := s[id]; !ok {
				s[id] = simVlan{}
			}
		}
	}
	for _, l := range g.Lines {
		text := strings.Join(strings.Fields(l.Text), " ")
		if l.Note != "" {
			return s, "a line left to the hand: " + text
		}
		if m := simSetting.FindStringSubmatch(text); m != nil {
			if cur == nil {
				return s, fmt.Sprintf("%q outside a VLAN", text)
			}
			for _, id := range cur {
				v, ok := s[id]
				if !ok {
					continue
				}
				v.name = ""
				if m[1] == "" {
					v.name = m[3]
				}
				s[id] = v
			}
			continue
		}
		if m := simExtra.FindStringSubmatch(text); m != nil {
			if cur == nil {
				return s, fmt.Sprintf("%q outside a VLAN", text)
			}
			for _, id := range cur {
				if v, ok := s[id]; ok {
					v.extra = m[1] == ""
					s[id] = v
				}
			}
			continue
		}
		if kind == "ios" || kind == "nxos" {
			m := simCiscoVlan.FindStringSubmatch(text)
			if m == nil {
				cur = nil // configure terminal, exit, end, anything else
				continue
			}
			ids := vlanSet(m[2])
			if m[1] != "" {
				if bad := del(ids, text); bad != "" {
					return s, bad
				}
				cur = nil
				continue
			}
			mk(ids)
			cur = nil
			for id := range ids {
				cur = append(cur, id)
			}
			continue
		}
		m := simCwVlan.FindStringSubmatch(text)
		if m == nil {
			cur = nil // system-view, quit, return
			continue
		}
		ids, ok := comwareVlanSet(m[3])
		if !ok {
			return s, fmt.Sprintf("%q cannot be read", text)
		}
		items := len(strings.Fields(strings.ReplaceAll(m[3], " to ", "-")))
		switch {
		case kind == "vrp" && m[2] == "" && (items != 1 || len(ids) != 1):
			return s, fmt.Sprintf("%q: VRP takes a list with batch only", text)
		case kind != "vrp" && m[2] != "":
			return s, fmt.Sprintf("%q: batch is VRP's", text)
		case kind == "cw5" && items != 1:
			return s, fmt.Sprintf("%q: Comware 5 takes one VLAN or one range", text)
		case items > 10:
			return s, fmt.Sprintf("%q: more than ten items", text)
		}
		cur = nil
		if m[1] != "" {
			if bad := del(ids, text); bad != "" {
				return s, bad
			}
			continue
		}
		mk(ids)
		if m[2] == "" && len(ids) == 1 {
			for id := range ids {
				cur = []int{id} // one VLAN: its view
			}
		}
	}
	return s, ""
}

func simSame(a, b simVlans) bool {
	if len(a) != len(b) {
		return false
	}
	for id, n := range a {
		if m, ok := b[id]; !ok || m != n {
			return false
		}
	}
	return true
}

func simSettings(rng *rand.Rand) simVlan {
	names := []string{"users", "voice", "lab-a", "lab-b", "mgmt"}
	var v simVlan
	if rng.Intn(3) == 0 {
		v.name = names[rng.Intn(len(names))]
	}
	if rng.Intn(4) == 0 {
		v.extra = true
	}
	return v
}

func simRandom(rng *rand.Rand, span int) simVlans {
	s := simVlans{1: {}}
	if rng.Intn(6) == 0 {
		s[1] = simSettings(rng)
	}
	p := 2 + rng.Intn(6)
	for id := 2; id < 2+span; id++ {
		if rng.Intn(10) < p {
			s[id] = simSettings(rng)
		}
	}
	return s
}

// simNear is s with a few changes: the work of one evening.
func simNear(rng *rand.Rand, s simVlans, span int) simVlans {
	out := simVlans{}
	for id, n := range s {
		out[id] = n
	}
	for k := 1 + rng.Intn(3); k > 0; k-- {
		id := 1 + rng.Intn(span+1)
		switch v, ok := out[id]; {
		case !ok:
			out[id] = simSettings(rng)
		case id != 1 && rng.Intn(3) == 0:
			delete(out, id)
		case rng.Intn(2) == 0:
			v.extra = !v.extra
			out[id] = v
		default:
			v.name = simSettings(rng).name
			out[id] = v
		}
	}
	return out
}

func simCheck(kind string, a, b simVlans, la, lb string) string {
	osType := map[string]string{"ios": "cisco-ios", "nxos": "cisco-nxos", "cw5": "comware", "cw7": "comware", "vrp": "huawei-vrp"}[kind]
	for _, dir := range []string{"rollback", "forward"} {
		from, to := b, a
		if dir == "forward" {
			from, to = a, b
		}
		g := GenerateCommands(la, lb, dir, osType)
		got, bad := simApply(kind, g, from, to)
		if bad == "" && !simSame(got, to) {
			bad = fmt.Sprintf("ends with %v, want %v", got, to)
		}
		if bad != "" {
			return fmt.Sprintf("%s %s: %s\nA:\n%s\nB:\n%s\ngot:\n%s", kind, dir, bad, la, lb, strings.Join(cmdTexts(g), "\n"))
		}
	}
	return ""
}

// The generated commands, run on the model, take B's VLANs to A's (and
// A's to B's), deleting no VLAN the target has. VLANSIM_N sets the number
// of pairs per kind of device (10,000 and more were run for the review).
func TestReview1205VlanModel(t *testing.T) {
	n := 1200
	if v, err := strconv.Atoi(os.Getenv("VLANSIM_N")); err == nil && v > 0 {
		n = v
	}
	for _, kind := range []string{"ios", "nxos", "cw5", "cw7", "vrp"} {
		rng := rand.New(rand.NewSource(1205))
		bad := 0
		for i := 0; i < n; i++ {
			span := []int{6, 12, 40}[rng.Intn(3)]
			a := simRandom(rng, span)
			b := simRandom(rng, span)
			if rng.Intn(2) == 0 {
				b = simNear(rng, a, span)
			}
			la, lb := simListing(kind, a, rng), simListing(kind, b, rng)
			if msg := simCheck(kind, a, b, la, lb); msg != "" {
				bad++
				if bad <= 2 {
					t.Errorf("#%d %s", i, msg)
				}
			}
		}
		if bad > 0 {
			t.Errorf("%s: %d of %d pairs", kind, bad, n)
		}
	}
}

// The shapes of the review, by name.
func TestReview1205VlanBlockAndList(t *testing.T) {
	// A: a named block and a list; B: all in the list.
	a := r5ios("vlan 10", " name users", "!", "vlan 20,30")
	b := r5ios("vlan 10,20,30")
	r5eq(t, r5roll(a, b, "cisco-ios"), "configure terminal", "vlan 10", "name users", "exit", "end")
	r5eq(t, r5roll(b, a, "cisco-ios"), "configure terminal", "vlan 10", "no name users", "exit", "end")
	r5eq(t, cmdTexts(GenerateCommands(a, b, "forward", "cisco-ios")), "configure terminal", "vlan 10", "no name users", "exit", "end")
	// The heading changed, and B's list holds A's VLAN.
	a = r5ios("vlan 30", " name lab-c", "!", "vlan 10,40")
	b = r5ios("vlan 40", " name lab-c", "!", "vlan 10,30")
	got := r5roll(a, b, "cisco-ios")
	h2lacks(t, got, "no vlan 30", "no vlan 40", "no vlan 10")
	h2has(t, got, "vlan 30", "name lab-c", "no name lab-c")
	// Only B has a list line; A has the VLAN as a block.
	a = r5ios("vlan 30", " name lab-c")
	b = r5ios("vlan 30-31")
	got = r5roll(a, b, "cisco-ios")
	h2has(t, got, "no vlan 31", "vlan 30", "name lab-c")
	h2lacks(t, got, "no vlan 30-31", "no vlan 30")
	// Comware 5: the name splits the range.
	a = r5cw("vlan 1", "#", "vlan 10", " name users", "#", "vlan 11 to 25")
	b = r5cw("vlan 1", "#", "vlan 10 to 25")
	r5eq(t, r5roll(a, b, "comware"), "system-view", "vlan 10", "name users", "quit", "return")
	r5eq(t, r5roll(b, a, "comware"), "system-view", "vlan 10", "undo name users", "quit", "return")
}
