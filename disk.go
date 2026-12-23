package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

const diskErrorCounterGlob = "/sys/block/*/device/ioerr_cnt"

// A disk fails on diskErrorThreshold I/O errors within diskErrorWindow, and
// recovers only after a whole window with no new ones (lucas42/lucos_docker_health#118).
const (
	diskErrorThreshold = 10
	diskErrorWindow    = 24 * time.Hour
)

type errorIncrease struct {
	at    time.Time
	count uint64
}

type diskState struct {
	lastCount uint64
	increases []errorIncrease // within the last diskErrorWindow
	failed    bool
}

// diskErrorDetector tracks each disk's kernel I/O error counter across polls.
type diskErrorDetector struct {
	glob  string
	state map[string]*diskState
}

func newDiskErrorDetector(glob string) *diskErrorDetector {
	return &diskErrorDetector{glob: glob, state: make(map[string]*diskState)}
}

// observe records a counter reading. The first reading, or one lower than the
// last, only sets the baseline.
func (d *diskErrorDetector) observe(disk string, count uint64, now time.Time) {
	s, seen := d.state[disk]
	if !seen {
		d.state[disk] = &diskState{lastCount: count}
		return
	}
	if count > s.lastCount {
		s.increases = append(s.increases, errorIncrease{at: now, count: count - s.lastCount})
	}
	s.lastCount = count
}

// recent drops increases older than the window, updates whether the disk has
// failed, and returns the number of errors left in the window.
func (s *diskState) recent(now time.Time) uint64 {
	s.increases = slices.DeleteFunc(s.increases, func(i errorIncrease) bool {
		return now.Sub(i.at) >= diskErrorWindow
	})
	var total uint64
	for _, i := range s.increases {
		total += i.count
	}
	if total >= diskErrorThreshold {
		s.failed = true
	} else if len(s.increases) == 0 {
		s.failed = false
	}
	return total
}

func readErrorCount(path string) (uint64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	// Base 0 handles the kernel's "0x" prefix.
	return strconv.ParseUint(strings.TrimSpace(string(data)), 0, 64)
}

// check polls every disk's counter. found is false when the host has no
// counters at all, in which case there is nothing to report.
func (d *diskErrorDetector) check(now time.Time) (found bool, healthy bool, message string) {
	// Glob only errors on a malformed pattern.
	paths, _ := filepath.Glob(d.glob)
	if len(paths) == 0 {
		return false, true, ""
	}

	var problems []string
	for _, path := range paths {
		disk := filepath.Base(filepath.Dir(filepath.Dir(path)))
		count, err := readErrorCount(path)
		if err != nil {
			problems = append(problems, fmt.Sprintf("Disk %s: failed to read I/O error count: %v", disk, err))
			continue
		}
		d.observe(disk, count, now)
	}

	// Iterates state rather than paths, so a disk dropping off the bus doesn't clear its failure early.
	disks := make([]string, 0, len(d.state))
	for disk := range d.state {
		disks = append(disks, disk)
	}
	slices.Sort(disks)
	for _, disk := range disks {
		s := d.state[disk]
		total := s.recent(now)
		if s.failed {
			problems = append(problems, fmt.Sprintf("Disk %s: %d I/O errors in the last 24 hours (%d since boot)", disk, total, s.lastCount))
		}
	}
	return true, len(problems) == 0, strings.Join(problems, ". ")
}
