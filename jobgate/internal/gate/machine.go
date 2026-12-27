package gate

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Machine reads the load from a proc folder: /proc, or a test's.
type Machine struct{ Proc string }

// Read reads the CPU stall and the memory. Either half that succeeds is
// kept in the returned Load even when the other fails, so a missing
// /proc/pressure/cpu does not drop memory protection and a broken meminfo
// does not drop CPU protection.
func (m Machine) Read() (Load, error) {
	var l Load
	cpuStall, cpuErr := m.readCPU()
	if cpuErr == nil {
		l.CPUStall = cpuStall
	}
	memTotal, memAvail, memErr := m.readMem()
	if memErr == nil {
		l.MemTotal = memTotal
		l.MemAvailable = memAvail
	}
	return l, errors.Join(cpuErr, memErr)
}

func (m Machine) readCPU() (float64, error) {
	b, err := os.ReadFile(filepath.Join(m.Proc, "pressure", "cpu"))
	if err != nil {
		return 0, err
	}
	return someAvg10(b)
}

func (m Machine) readMem() (total, avail uint64, err error) {
	b, err := os.ReadFile(filepath.Join(m.Proc, "meminfo"))
	if err != nil {
		return 0, 0, err
	}
	var hasAvail bool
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
			total = kb << 10
		case "MemAvailable:":
			avail = kb << 10
			hasAvail = true
		}
	}
	if err := s.Err(); err != nil {
		return 0, 0, err
	}
	if total == 0 {
		return 0, 0, fmt.Errorf("meminfo: no MemTotal")
	}
	if !hasAvail {
		return 0, 0, fmt.Errorf("meminfo: no MemAvailable")
	}
	return total, avail, nil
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
