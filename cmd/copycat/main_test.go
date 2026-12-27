package main

import (
	"testing"
	"time"
)

func TestSplitTarget(t *testing.T) {
	for in, want := range map[string][2]string{
		"host":             {"host", ""},
		"me@host:/srv/a:b": {"me@host", "/srv/a:b"},
		"me@[::1]:/srv":    {"me@::1", "/srv"},
		"[fe80::1]":        {"fe80::1", ""},
	} {
		if h, d := splitTarget(in); h != want[0] || d != want[1] {
			t.Errorf("splitTarget(%q) = %q, %q", in, h, d)
		}
	}
}

func TestCheckShare(t *testing.T) {
	for _, c := range []struct {
		limit time.Duration
		dir   string
		ok    bool
	}{
		{0, "", true}, {time.Hour, "/srv", true}, {24 * time.Hour, "~", true}, {time.Second, "/srv", false},
		{25 * time.Hour, "/srv", false}, {-time.Hour, "/srv", false}, {time.Hour, "", false},
	} {
		if err := checkShare(c.limit, c.dir); (err == nil) != c.ok {
			t.Errorf("%+v: %v", c, err)
		}
	}
}
