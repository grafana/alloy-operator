package logging

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func lines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if l == "" {
			continue
		}
		m := map[string]any{}
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("not JSON: %q", l)
		}
		out = append(out, m)
	}
	return out
}

func TestJSONLevelsMatchZap(t *testing.T) {
	var buf bytes.Buffer
	l, err := New(&buf, Options{Encoder: "json", Level: "debug"})
	if err != nil {
		t.Fatal(err)
	}
	l.V(1).Info("verbose")
	l.V(3).Info("very verbose")
	l.Info("info")
	l.Error(nil, "bad")
	var got []string
	for _, m := range lines(t, &buf) {
		got = append(got, m["level"].(string))
	}
	if strings.Join(got, ",") != "debug,debug,info,error" {
		t.Fatalf("levels = %v", got)
	}
}

func TestLevelFiltering(t *testing.T) {
	var buf bytes.Buffer
	l, _ := New(&buf, Options{})
	l.V(1).Info("hidden")
	l.Info("shown")
	if n := len(lines(t, &buf)); n != 1 {
		t.Fatalf("default level should hide debug, got %d lines", n)
	}
	buf.Reset()
	l, _ = New(&buf, Options{Level: "error"})
	l.Info("hidden")
	if buf.Len() != 0 {
		t.Fatal("error level should hide info")
	}
}

func TestBadOptions(t *testing.T) {
	if _, err := New(&bytes.Buffer{}, Options{Encoder: "xml"}); err == nil {
		t.Error("bad encoder accepted")
	}
	if _, err := New(&bytes.Buffer{}, Options{Level: "loud"}); err == nil {
		t.Error("bad level accepted")
	}
	if _, err := New(&bytes.Buffer{}, Options{Level: "2"}); err != nil {
		t.Errorf("integer level rejected: %v", err)
	}
}
