package history

import "testing"

func TestLogCommandsListsTypedCommandsWithLines(t *testing.T) {
	log := "lab-sw1#terminal length 0\r\nlab-sw1#show version\r\nLab Software, Version 1.0\r\n\r\nlab-sw1#show vlan brief\r\n1 default\r\nlab-sw1#show version\r\nLab Software, Version 1.0\r\nlab-sw1#\r\n"
	got := LogCommands(log)
	want := []LogCommand{{"terminal length 0", 1}, {"show version", 2}, {"show vlan brief", 5}, {"show version (2)", 7}}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("command %d = %v, want %v", i, got[i], want[i])
		}
	}
	if c := LogCommands("no prompt here\njust output\n"); len(c) != 0 {
		t.Errorf("a log without prompts lists %v", c)
	}
}
