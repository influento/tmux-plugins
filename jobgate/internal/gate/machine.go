package gate

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Machine reads the load from a proc folder: /proc, or a test's.
type Machine struct{ Proc string }

// Read reads the CPU stall and the memory.
func (m Machine) Read() (Load, error) {
	var l Load
	b, err := os.ReadFile(filepath.Join(m.Proc, "pressure", "cpu"))
	if err != nil {
		return l, err
	}
	if l.CPUStall, err = someAvg10(b); err != nil {
		return l, err
	}
	b, err = os.ReadFile(filepath.Join(m.Proc, "meminfo"))
	if err != nil {
		return l, err
	}
	s := bufio.NewScanner(bytes.NewReader(b))
	for s.Scan() {
		f := strings.Fields(s.Text())
		if len(f) < 2 {
			continue
		}
		kb, err := strconv.ParseUint(f[1], 10, 64)
		if err != nil {
			continue
		}
		switch f[0] {
		case "MemTotal:":
			l.MemTotal = kb << 10
		case "MemAvailable:":
			l.MemAvailable = kb << 10
		}
	}
	if l.MemTotal == 0 {
		return l, fmt.Errorf("meminfo: no MemTotal")
	}
	return l, nil
}

// someAvg10 reads avg10 of the "some" line of a pressure file.
func someAvg10(b []byte) (float64, error) {
	for line := range strings.SplitSeq(string(b), "\n") {
		rest, ok := strings.CutPrefix(line, "some ")
		if !ok {
			continue
		}
		for field := range strings.FieldsSeq(rest) {
			if v, ok := strings.CutPrefix(field, "avg10="); ok {
				return strconv.ParseFloat(v, 64)
			}
		}
	}
	return 0, fmt.Errorf("pressure: no some avg10")
}
