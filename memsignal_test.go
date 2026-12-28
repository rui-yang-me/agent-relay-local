package main

import (
	"errors"
	"math"
	"strconv"
	"testing"
)

func TestParseMeminfo(t *testing.T) {
	maxStr := strconv.FormatUint(math.MaxUint64, 10)
	maxTenth := strconv.FormatUint(math.MaxUint64/10, 10)
	maxTenthPlus1 := strconv.FormatUint(math.MaxUint64/10+1, 10)
	cases := []struct {
		name string
		in   string
		want bool
	}{
		{"under_10pct", "MemTotal: 10000 kB\nMemFree: 500 kB\nMemAvailable: 999 kB\n", true},
		{"exact_10pct", "MemTotal: 10000 kB\nMemAvailable: 1000 kB\n", false},
		{"above_10pct", "MemTotal: 16384000 kB\nMemAvailable: 4000000 kB\n", false},
		{"frac_under", "MemTotal: 105 kB\nMemAvailable: 10 kB\n", true},
		{"frac_over", "MemTotal: 105 kB\nMemAvailable: 11 kB\n", false},
		{"zero_avail", "MemTotal: 1000 kB\nMemAvailable: 0 kB\n", true},
		{"zero_total", "MemTotal: 0 kB\nMemAvailable: 0 kB\n", false},
		{"missing_avail", "MemTotal: 1000 kB\nMemFree: 50 kB\n", false},
		{"missing_total", "MemAvailable: 50 kB\n", false},
		{"negative", "MemTotal: 1000 kB\nMemAvailable: -1 kB\n", false},
		{"bad_unit", "MemTotal: 1000 kB\nMemAvailable: 50 MB\n", false},
		{"crlf_tabs", "MemTotal:\t1000\tkB\r\nMemAvailable:\t90\tkB\r\n", true},
		{"no_unit_eof", "MemTotal: 1000\nMemAvailable: 99", true},
		{"max_under", "MemTotal: " + maxStr + " kB\nMemAvailable: " + maxTenth + " kB\n", true},
		{"max_over", "MemTotal: " + maxStr + " kB\nMemAvailable: " + maxTenthPlus1 + " kB\n", false},
		{"empty", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseMeminfo(tc.in); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParseDarwinPressureLevel(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"1\n", false},
		{"2\n", true},
		{"4\n", true},
		{" 2 \r\n", true},
		{"\t4\t", true},
		{"0\n", false},
		{"3\n", false},
		{"5\n", false},
		{"-2\n", false},
		{"", false},
		{"warn\n", false},
		{"2 4\n", false},
	}
	for _, tc := range cases {
		if got := parseDarwinPressureLevel(tc.in); got != tc.want {
			t.Fatalf("parseDarwinPressureLevel(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestCheckMemoryPressure(t *testing.T) {
	fail := func() (string, error) { return "", errors.New("err") }
	linuxLow := func() (string, error) { return "MemTotal: 1000 kB\nMemAvailable: 50 kB\n", nil }
	darwinWarn := func() (string, error) { return "2\n", nil }

	if !checkMemoryPressure("linux", linuxLow, fail) {
		t.Fatal("linux pressure expected true")
	}
	if checkMemoryPressure("linux", fail, darwinWarn) {
		t.Fatal("linux error expected false")
	}
	if !checkMemoryPressure("darwin", fail, darwinWarn) {
		t.Fatal("darwin pressure expected true")
	}
	if checkMemoryPressure("darwin", linuxLow, fail) {
		t.Fatal("darwin error expected false")
	}
	if checkMemoryPressure("windows", linuxLow, darwinWarn) {
		t.Fatal("other OS expected false")
	}
}
