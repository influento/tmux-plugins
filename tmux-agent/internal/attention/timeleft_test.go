package attention

import "testing"

// The time left, and when the panel must show the next value.
func TestTimeLeft(t *testing.T) {
	t.Parallel()
	const minute, hour, day = 60, 60 * 60, 24 * 60 * 60
	for _, c := range []struct {
		s    int64
		want string
		next string
	}{
		{0, "", ""},
		{1, "1m", ""},
		{25 * minute, "25m", "24m"},
		{25*minute - 1, "25m", "24m"},
		{hour, "1h", "59m"},
		{5*hour + 45*minute, "5h 45m", "5h 44m"},
		{day, "1d", "23h 59m"},
		{day + 5*hour, "1d 5h", "1d 4h"},
		{day + 5*hour + 20*minute + 7, "1d 5h", "1d 4h"},
		{12 * day, "12d", "11d 23h"},
	} {
		if got := TimeLeft(c.s); got != c.want {
			t.Errorf("TimeLeft(%d) = %q, want %q", c.s, got, c.want)
		}
		if c.s == 0 {
			continue
		}
		in := timeLeftChange(c.s)
		if before, at := TimeLeft(c.s-in+1), TimeLeft(c.s-in); before != c.want || at != c.next {
			t.Errorf("%d s ahead: in %d s it shows %q, the second before %q; want %q after %q", c.s, in, at, before, c.next, c.want)
		}
	}
}
