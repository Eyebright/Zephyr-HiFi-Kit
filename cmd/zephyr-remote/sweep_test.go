package main

import (
	"reflect"
	"testing"
)

// TestResolveSweepPorts pins the port-table parsing: defaults survive blank or wholly
// invalid input, valid entries keep order, and junk/duplicates/out-of-range drop out.
func TestResolveSweepPorts(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want []int
	}{
		{"", []int{80, 8080}},
		{"   ", []int{80, 8080}},
		{"abc", []int{80, 8080}},
		{"0,-5,70000", []int{80, 8080}},
		{"8080", []int{8080}},
		{" 443,80 ", []int{443, 80}},
		{"8080,8080,9000", []int{8080, 9000}},
		{"80,,x,8080", []int{80, 8080}},
	} {
		if got := resolveSweepPorts(tc.raw); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("resolveSweepPorts(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}
