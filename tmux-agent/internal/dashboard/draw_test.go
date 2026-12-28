package dashboard

import "testing"

func TestBrailleLineSymmetric(t *testing.T) {
	t.Parallel()
	fwd := newBraille(4, 2)
	fwd.line(0, 0, 7, 7, "green", 1, 0)

	rev := newBraille(4, 2)
	rev.line(7, 7, 0, 0, "green", 1, 0)

	if got, want := dump(rev.lines()), dump(fwd.lines()); got != want {
		t.Errorf("reverse line =\n%s\nwant\n%s", got, want)
	}
}

func TestViewMarkAndColourFallback(t *testing.T) {
	t.Parallel()
	v := View{
		Palette: testPalette,
		Marks:   map[string][2]string{"agy": {"✦", "blue"}},
	}
	if got := v.mark("agy"); got != "✦" {
		t.Errorf("mark(agy) = %q, want %q", got, "✦")
	}
	if got := v.mark("unknown"); got != "•" {
		t.Errorf("mark(unknown) = %q, want %q", got, "•")
	}
	if got := v.colour("agy"); got != "blue" {
		t.Errorf("colour(agy) = %q, want %q", got, "blue")
	}
	if got := v.colour("unknown"); got != testPalette.Text {
		t.Errorf("colour(unknown) = %q, want %q", got, testPalette.Text)
	}
}
