package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeSysBlock returns a detector over a temporary /sys/block, and a function to set a disk's counter file.
func fakeSysBlock(t *testing.T) (*diskErrorDetector, func(disk, value string)) {
	root := t.TempDir()
	set := func(disk, value string) {
		dir := filepath.Join(root, disk, "device")
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "ioerr_cnt"), []byte(value+"\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return newDiskErrorDetector(filepath.Join(root, "*", "device", "ioerr_cnt")), set
}

func TestDiskErrorThresholds(t *testing.T) {
	type poll struct {
		after   time.Duration // since the first poll
		value   string
		healthy bool
	}
	tests := []struct {
		name  string
		polls []poll
	}{
		{"errors before startup don't count", []poll{
			{0, "0x500", true}, {time.Minute, "0x500", true},
		}},
		{"below the threshold", []poll{
			{0, "0x0", true}, {time.Minute, "0x9", true},
		}},
		{"reaching the threshold in one poll", []poll{
			{0, "0x0", true}, {time.Minute, "0xa", false},
		}},
		{"increases add up across the window", []poll{
			{0, "0x0", true}, {time.Hour, "0x5", true}, {23 * time.Hour, "0xa", false},
		}},
		{"increases further apart than the window don't add up", []poll{
			{0, "0x0", true}, {time.Hour, "0x5", true}, {25 * time.Hour, "0xa", true},
		}},
		{"stays failed while under 10 remain in the window", []poll{
			{0, "0x0", true}, {time.Hour, "0x9", true}, {2 * time.Hour, "0xa", false},
			{25*time.Hour + time.Minute, "0xa", false},
		}},
		{"recovers after 24 quiet hours", []poll{
			{0, "0x0", true}, {time.Hour, "0xa", false},
			{25*time.Hour - time.Second, "0xa", false}, {25 * time.Hour, "0xa", true},
		}},
		{"a lower reading is a new baseline", []poll{
			{0, "0x64", true}, {time.Minute, "0x2", true}, {2 * time.Minute, "0xb", true}, {3 * time.Minute, "0xc", false},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, set := fakeSysBlock(t)
			start := time.Now()
			for i, p := range tt.polls {
				set("sda", p.value)
				found, healthy, message := d.check(start.Add(p.after))
				if !found || healthy != p.healthy {
					t.Errorf("poll %d: got found=%v healthy=%v (%q), want healthy=%v", i, found, healthy, message, p.healthy)
				}
			}
		})
	}
}

func TestDiskErrorMessageNamesOnlyFailedDisks(t *testing.T) {
	d, set := fakeSysBlock(t)
	set("sda", "0x7")
	set("sdb", "0x0")
	d.check(time.Now())
	set("sda", "0x15")
	_, _, message := d.check(time.Now())
	want := "Disk sda: 14 I/O errors in the last 24 hours (21 since boot)"
	if message != want {
		t.Errorf("got message %q, want %q", message, want)
	}
}

func TestUnreadableDiskCounter(t *testing.T) {
	d, set := fakeSysBlock(t)
	set("sda", "0x0")
	d.check(time.Now())
	set("sda", "garbage")
	found, healthy, message := d.check(time.Now())
	if !found || healthy || !strings.Contains(message, "Disk sda: failed to read") {
		t.Errorf("got found=%v healthy=%v message=%q", found, healthy, message)
	}
	set("sda", "0x1")
	if _, healthy, message := d.check(time.Now()); !healthy {
		t.Errorf("expected recovery once readable, got %q", message)
	}
}

func TestDisappearingDiskDoesNotRecoverEarly(t *testing.T) {
	d, set := fakeSysBlock(t)
	set("sda", "0x0")
	set("sdb", "0x0")
	d.check(time.Now())
	set("sdb", "0xa")
	d.check(time.Now())
	if err := os.RemoveAll(filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(d.glob))), "sdb")); err != nil {
		t.Fatal(err)
	}
	if _, healthy, message := d.check(time.Now()); healthy || !strings.Contains(message, "Disk sdb") {
		t.Errorf("got healthy=%v message=%q", healthy, message)
	}
	if _, healthy, message := d.check(time.Now().Add(diskErrorWindow)); !healthy {
		t.Errorf("expected recovery after a quiet window, got %q", message)
	}
}

func TestNoDiskCounters(t *testing.T) {
	d, _ := fakeSysBlock(t)
	if found, _, _ := d.check(time.Now()); found {
		t.Errorf("expected no disks to be found")
	}
}
