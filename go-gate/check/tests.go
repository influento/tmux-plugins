package main

import (
	"bufio"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
)

// event is one line of `go test -json` (cmd/test2json), with the build events of Go 1.24.
type event struct {
	Action      string `json:"Action"`
	Package     string `json:"Package"`
	Test        string `json:"Test"`
	Output      string `json:"Output"`
	ImportPath  string `json:"ImportPath"`
	FailedBuild string `json:"FailedBuild"`
}

type pkgRun struct {
	ran, failed, noFiles bool
	failedBuild          string
	out                  []string
	failedTests          map[string]bool // by top-level test
	passed               map[string]bool // passed or skipped
}

type testLine struct {
	pkg, test, text string
}

// tests reads `go test -json`, prints what each failure printed, and fails a package that has test
// files and ran no test: a TestMain without m.Run gives "ok" and exit 0 with a failing test in it.
func tests(r io.Reader, w io.Writer) int {
	pkgs := map[string]*pkgRun{}
	var order []string
	var lines []testLine
	build := map[string][]string{}
	get := func(name string) *pkgRun {
		p := pkgs[name]
		if p == nil {
			p = &pkgRun{failedTests: map[string]bool{}, passed: map[string]bool{}}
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
			fmt.Fprintln(w, sc.Text())
			continue
		}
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
			if e.Test != "" {
				lines = append(lines, testLine{e.Package, e.Test, e.Output})
				continue
			}
			p.out = append(p.out, e.Output)
			p.noFiles = p.noFiles || strings.Contains(e.Output, "[no test files]")
		case "run":
			p.ran = p.ran || e.Test != ""
		case "pass", "skip":
			p.passed[e.Test] = true
		case "fail":
			if e.Test != "" {
				p.failedTests[topTest(e.Test)] = true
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
	for _, name := range order {
		p := pkgs[name]
		switch {
		case p.failed && p.failedBuild != "" && len(build[p.failedBuild]) > 0:
			fmt.Fprint(w, strings.Join(build[p.failedBuild], ""))
			n++
		case p.failed && len(p.failedTests) > 0:
			printFailed(w, p, name, lines)
			n += len(p.failedTests)
		case p.failed:
			fmt.Fprint(w, strings.Join(p.out, ""))
			n++
		case !p.ran && !p.noFiles:
			fmt.Fprintf(w, "%s: no-test-ran: the package has test files and no test ran: a TestMain "+
				"without m.Run, or test files with no Test function\n", name)
			n++
		}
	}
	return n
}

// printFailed prints each failed top-level test's output. The Stop hook cuts the end, so the failure
// comes first: each failed subtest, its result line before the rest, then the test itself, then what
// the subtests that passed printed. That stays, without their result lines: Go can file a test's output
// under another that runs in parallel.
func printFailed(w io.Writer, p *pkgRun, pkg string, lines []testLine) {
	result, rest := map[string]string{}, map[string]string{}
	subtests := map[string][]string{} // by top-level test, in the order they printed
	var tops []string
	seen := map[string]bool{}
	for _, l := range lines {
		top := topTest(l.test)
		if l.pkg != pkg || !p.failedTests[top] || strings.HasPrefix(l.text, "=== ") {
			continue
		}
		if !seen[l.test] {
			seen[l.test] = true
			if subtests[top] == nil {
				tops = append(tops, top)
			}
			subtests[top] = append(subtests[top], l.test)
		}
		switch text := strings.TrimLeft(l.text, " "); {
		case strings.HasPrefix(text, "--- FAIL: "+l.test+" ("):
			result[l.test] += l.text
		case p.passed[l.test] && (strings.HasPrefix(text, "--- PASS: "+l.test+" (") || strings.HasPrefix(text, "--- SKIP: "+l.test+" (")):
		default:
			rest[l.test] += l.text
		}
	}
	for _, top := range tops {
		names := subtests[top]
		// Failed, then unfinished (a panic or a timeout ended the run), then passed; a subtest before
		// the test it is in.
		rank := func(n string) int {
			switch {
			case result[n] != "":
				return 0
			case !p.passed[n]:
				return 1
			}
			return 2
		}
		slices.SortStableFunc(names, func(a, b string) int {
			return cmp.Or(rank(a)-rank(b), strings.Count(b, "/")-strings.Count(a, "/"))
		})
		for _, n := range names {
			text := result[n] + rest[n]
			if text != "" && !strings.HasSuffix(text, "\n") {
				text += "\n"
			}
			fmt.Fprint(w, text)
		}
	}
}

func topTest(name string) string {
	top, _, _ := strings.Cut(name, "/")
	return top
}
