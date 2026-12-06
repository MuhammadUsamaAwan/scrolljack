package textdiff

import (
	"strings"
	"testing"
)

func render(lines []Line) string {
	var b strings.Builder
	for _, l := range lines {
		b.WriteString([]string{" ", "+", "-"}[l.Op] + l.Text + "\n")
	}
	return b.String()
}

func TestLines(t *testing.T) {
	a := "[General]\nfoo=1\nbar=2\nbaz=3\n"
	b := "[General]\nfoo=1\nbar=20\nbaz=3\nnew=4\n"
	lines, ok := Lines(a, b)
	if !ok {
		t.Fatal("diff failed")
	}
	want := " [General]\n foo=1\n-bar=2\n+bar=20\n baz=3\n+new=4\n"
	if got := render(lines); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestHunksElideContext(t *testing.T) {
	var a, b []string
	for i := 0; i < 50; i++ {
		a = append(a, "same")
		b = append(b, "same")
	}
	b[25] = "changed"
	lines, _ := Lines(strings.Join(a, "\n"), strings.Join(b, "\n"))
	hunks := Hunks(lines, 2)
	if len(hunks) != 3 || hunks[0].Skipped != 23 || hunks[2].Skipped != 22 {
		t.Errorf("hunks = %+v", hunks)
	}
}

func TestCRLF(t *testing.T) {
	lines, _ := Lines("a\r\nb\r\n", "a\nb\n")
	for _, l := range lines {
		if l.Op != Equal {
			t.Fatalf("line endings alone should not produce changes: %+v", lines)
		}
	}
}
