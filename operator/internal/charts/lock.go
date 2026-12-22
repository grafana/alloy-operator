package charts

import (
	"bufio"
	"fmt"
	"io"
	"strings"
)

// LockEntry is one pinned chart version.
type LockEntry struct {
	Version string
	Digest  string // "-" when not recorded yet
}

// Lock is the parsed charts.lock.
type Lock struct {
	Default string
	Entries []LockEntry
}

// ParseLock parses the charts.lock format.
func ParseLock(r io.Reader) (*Lock, error) {
	l := &Lock{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		switch {
		case f[0] == "default" && len(f) == 2:
			l.Default = f[1]
		case len(f) == 2:
			l.Entries = append(l.Entries, LockEntry{Version: f[0], Digest: f[1]})
		default:
			return nil, fmt.Errorf("charts.lock: bad line %q", line)
		}
	}
	if l.Default == "" {
		return nil, fmt.Errorf("charts.lock: missing default")
	}
	return l, sc.Err()
}
