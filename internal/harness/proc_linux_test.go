package harness

import "testing"

func TestParseStat(t *testing.T) {
	line := []byte("1234 (a (weird) name) S 99 1234 1234 0 -1 4194560 100 0 0 0 1 2 0 0 20 0 1 0 777 1000 10")
	ppid, start, ok := parseStat(line)
	if !ok || ppid != 99 || start != "777" {
		t.Fatalf("parseStat = %d %q %v", ppid, start, ok)
	}
}
