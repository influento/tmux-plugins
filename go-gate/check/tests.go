package main

import (
	"bufio"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

// The report's bounds, the same in every gate (ecosystems/shared/failed-tests.py).
const (
	maxTests       = 10  // failed tests that get a block
	assertionLines = 3   // lines of a test's assertion
	lineWidth      = 200 // characters of a report line
	noTestLines    = 20  // lines of a failure that names no test
)

// event is one line of `go test -json` (cmd/test2json), with the build events of Go 1.24 and the
// OutputType of Go 1.25: "error" and "error-continue" mark what t.Error and t.Fatal printed.
type event struct {
	Action      string `json:"Action"`
	Package     string `json:"Package"`
	Test        string `json:"Test"`
	Output      string `json:"Output"`
	OutputType  string `json:"OutputType"`
	ImportPath  string `json:"ImportPath"`
	FailedBuild string `json:"FailedBuild"`
}

type pkgRun struct {
	ran, failed, noFiles bool
	failedBuild          string
	out                  []string
	failedTests          []string
	marked, other        map[string][]string // a test's output lines: marked as its error, and the rest
}

type failedTest struct {
	pkg, test string
	lines     []string
}

// A failed test with no marked line: a panic or a race, else the lines t.Log and t.Error print.
var (
	crashLine  = regexp.MustCompile(`^panic: |race detected`)
	assertLine = regexp.MustCompile(`^\S+\.go:\d+: `)
)

// tests reads `go test -json`, writes all that the run printed to the log, and prints the short
// report: each failed test with its assertion, each failure that names no test in its first lines.
// It fails a package that has test files and ran no test: a TestMain without m.Run gives "ok" and
// exit 0 with a failing test in it.
func tests(r io.Reader, w, log io.Writer) int {
	pkgs := map[string]*pkgRun{}
	var order []string
	var stray []string
	build := map[string][]string{}
	get := func(name string) *pkgRun {
		p := pkgs[name]
		if p == nil {
			p = &pkgRun{marked: map[string][]string{}, other: map[string][]string{}}
			pkgs[name] = p
			order = append(order, name)
		}
		return p
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 1<<26)
	for sc.Scan() {
		var e event
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			fmt.Fprintln(log, sc.Text())
			stray = append(stray, sc.Text()+"\n")
			continue
		}
		fmt.Fprint(log, e.Output)
		if e.Action == "build-output" {
			build[e.ImportPath] = append(build[e.ImportPath], e.Output)
			continue
		}
		if e.Package == "" {
			continue
		}
		p := get(e.Package)
		switch e.Action {
		case "output":
			switch {
			case e.Test == "":
				p.out = append(p.out, e.Output)
				p.noFiles = p.noFiles || strings.Contains(e.Output, "[no test files]")
			case e.OutputType == "error" || e.OutputType == "error-continue":
				p.marked[e.Test] = append(p.marked[e.Test], e.Output)
			case e.OutputType == "":
				p.other[e.Test] = append(p.other[e.Test], e.Output)
			}
		case "run":
			p.ran = p.ran || e.Test != ""
		case "fail":
			if e.Test != "" {
				p.failedTests = append(p.failedTests, e.Test)
				continue
			}
			p.failed, p.failedBuild = true, e.FailedBuild
		}
	}
	n := 0
	// test2json splits a test's output into short events, but not a build-output line. The events
	// after an unread line are lost, and with them a package where no test ran: fail the run.
	if err := sc.Err(); err != nil {
		fmt.Fprintf(w, "go test -json: %v: the rest of its output is unread, so the run cannot pass\n", err)
		n++
	}
	printHead(w, stray)
	var failed []failedTest
	for _, name := range order {
		p := pkgs[name]
		switch {
		case p.failed && p.failedBuild != "" && len(build[p.failedBuild]) > 0:
			printHead(w, build[p.failedBuild])
			n++
		case p.failed && len(p.failedTests) > 0:
			failed = append(failed, failedIn(name, p)...)
			n += len(p.failedTests)
		case p.failed:
			printHead(w, p.out)
			n++
		case !p.ran && !p.noFiles:
			fmt.Fprintf(w, "%s: no-test-ran: the package has test files and no test ran: a TestMain "+
				"without m.Run, or test files with no Test function\n", name)
			n++
		}
	}
	printFailed(w, failed)
	return n
}

// failedIn gives each failed test of a package that failed by itself: a test whose only failure is a
// subtest's is left out, since the subtest is listed.
func failedIn(pkg string, p *pkgRun) []failedTest {
	parents := map[string]bool{}
	for _, t := range p.failedTests {
		for i := strings.LastIndex(t, "/"); i > 0; i = strings.LastIndex(t[:i], "/") {
			parents[t[:i]] = true
		}
	}
	var out []failedTest
	for _, t := range p.failedTests {
		lines := p.marked[t]
		if len(lines) == 0 && parents[t] {
			continue
		}
		if len(lines) == 0 {
			lines = exampleDiff(p.other[t])
		}
		if len(lines) == 0 {
			lines = matching(p.other[t], crashLine)
		}
		if len(lines) == 0 {
			lines = matching(p.other[t], assertLine)
		}
		out = append(out, failedTest{pkg, t, lines})
	}
	return out
}

// exampleDiff gives the first line where a failed example's output differs from its "// Output:"
// comment: Go prints both, under "got:" and "want:", unmarked.
func exampleDiff(lines []string) []string {
	got := slices.Index(lines, "got:\n")
	want := slices.Index(lines, "want:\n")
	if got < 0 || want < got {
		return nil
	}
	g, w := lines[got+1:want], lines[want+1:]
	for i := range max(len(g), len(w)) {
		gl, wl := "(no line)", "(no line)"
		if i < len(g) {
			gl = strings.TrimRight(g[i], "\n")
		}
		if i < len(w) {
			wl = strings.TrimRight(w[i], "\n")
		}
		if gl != wl {
			return []string{"got: " + gl, "want: " + wl}
		}
	}
	return nil
}

func matching(lines []string, re *regexp.Regexp) []string {
	var out []string
	for _, l := range lines {
		if re.MatchString(strings.TrimSpace(l)) {
			out = append(out, l)
		}
	}
	return out
}

// printFailed prints the first maxTests failed tests, by package and name, each in a FAIL line and
// its assertion, then how many more failed.
func printFailed(w io.Writer, failed []failedTest) {
	slices.SortFunc(failed, func(a, b failedTest) int { return cmp.Or(cmp.Compare(a.pkg, b.pkg), cmp.Compare(a.test, b.test)) })
	for i, f := range failed {
		if i == maxTests {
			fmt.Fprintf(w, "… %d more failed tests\n", len(failed)-maxTests)
			return
		}
		fmt.Fprintln(w, cut("FAIL "+f.pkg+" "+f.test))
		for _, l := range f.lines[:min(len(f.lines), assertionLines)] {
			fmt.Fprintln(w, cut("  "+strings.TrimSpace(l)))
		}
	}
}

// printHead prints the first noTestLines lines of a failure that names no test.
func printHead(w io.Writer, chunks []string) {
	n := 0
	for l := range strings.Lines(strings.Join(chunks, "")) {
		if l = strings.TrimRight(l, "\n"); l != "" && n < noTestLines {
			fmt.Fprintln(w, cut(l))
			n++
		}
	}
}

func cut(s string) string {
	if r := []rune(s); len(r) > lineWidth {
		return string(r[:lineWidth])
	}
	return s
}
