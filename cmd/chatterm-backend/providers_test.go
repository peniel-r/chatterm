package main

import "testing"

func TestEnabledProviders(t *testing.T) {
	for _, tc := range []struct {
		list    string
		teamsOn bool
		want    string // enabledNames, or "error"
	}{
		{"", false, "wa"},
		{"", true, "wa,teams"},
		{"teams", true, "teams"},
		{"WhatsApp, Teams", true, "wa,teams"},
		{"wa", true, "wa"},
		{"teams", false, "error"}, // asked for, but not configured
		{"signal", true, "error"},
	} {
		on, err := enabledProviders(tc.list, tc.teamsOn)
		got := "error"
		if err == nil {
			got = ""
			for _, n := range enabledNames(on) {
				if got != "" {
					got += ","
				}
				got += n
			}
		}
		if got != tc.want {
			t.Errorf("enabledProviders(%q, %v) = %s, want %s", tc.list, tc.teamsOn, got, tc.want)
		}
	}
}
