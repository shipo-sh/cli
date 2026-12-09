package main

import (
	"bytes"
	"testing"
)

// The trailer is cut out and read whatever the chunking; output without one passes untouched.
func TestExitFilter(t *testing.T) {
	marker := "\x00\x00shipo-exit:abcd1234:"
	cases := []struct {
		stream, out string
		code        int
	}{
		{"hello\r\n" + marker + "3\n", "hello\r\n", 3},
		{"done" + marker + "0\n", "done", 0},
		{"no trailer (an older API)\x00\x00shi", "no trailer (an older API)\x00\x00shi", 0},
		{"a\x00b\x00\x00x" + marker + "127\n", "a\x00b\x00\x00x", 127},
	}
	for _, c := range cases {
		for size := 1; size <= len(c.stream); size++ {
			var w bytes.Buffer
			f := &exitFilter{w: &w, marker: []byte(marker)}
			for i := 0; i < len(c.stream); i += size {
				f.Write([]byte(c.stream[i:min(i+size, len(c.stream))]))
			}
			f.flush()
			if w.String() != c.out || f.code != c.code {
				t.Fatalf("%q in chunks of %d: %q code %d", c.stream, size, w.String(), f.code)
			}
		}
	}
}
