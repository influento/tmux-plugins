package draw

import (
	"slices"
	"testing"
)

func TestWidth(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]int{"": 0, "abc": 3, "é": 1, "e\u0301": 1, "世界": 4, "✅": 2, "✳": 1, "🔴 x": 4, "тест": 4} {
		if got := Width(text); got != want {
			t.Errorf("Width(%q) = %d; want %d", text, got, want)
		}
	}
}

func TestCut(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		text string
		w    int
		want string
	}{{"abcdef", 6, "abcdef"}, {"abcdef", 4, "abc…"}, {"世界世界", 4, "世…"}, {"abc", 0, ""}} {
		if got := Cut(c.text, c.w); got != c.want {
			t.Errorf("Cut(%q, %d) = %q; want %q", c.text, c.w, got, c.want)
		}
	}
}

func TestWrap(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		text string
		w    int
		want []string
	}{
		{"one two three", 7, []string{"one two", "three"}},
		{"a abcdefgh b", 3, []string{"a", "abc", "def", "gh", "b"}},
		{"世界 世", 4, []string{"世界", "世"}},
		{"", 5, []string{""}},
	} {
		if got := Wrap(c.text, c.w); !slices.Equal(got, c.want) {
			t.Errorf("Wrap(%q, %d) = %q; want %q", c.text, c.w, got, c.want)
		}
	}
}

func TestSegConstructors(t *testing.T) {
	t.Parallel()
	if got, want := Text("hi", "#112233"), (Seg{Text: "hi", Fg: "#112233"}); got != want {
		t.Errorf("Text = %#v; want %#v", got, want)
	}
	if got, want := Bold("hi", "#112233"), (Seg{Text: "hi", Fg: "#112233", Bold: true}); got != want {
		t.Errorf("Bold = %#v; want %#v", got, want)
	}
}

func TestLineFit(t *testing.T) {
	t.Parallel()
	for _, l := range []Line{{{Text: "世界"}, {Text: "abc"}}, {{Text: "abc"}, {Text: "世界"}}} {
		for w := range 10 {
			if got := l.Fit(w).Width(); got != w {
				t.Errorf("%v: Fit(%d) is %d cells", l, w, got)
			}
			if got := l.Cut(w).Width(); got > w {
				t.Errorf("%v: Cut(%d) is %d cells", l, w, got)
			}
		}
	}
}
