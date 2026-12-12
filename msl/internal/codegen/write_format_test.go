package codegen

import (
	"fmt"
	"testing"
)

// The fast path in write must produce exactly what fmt.Sprintf produces.
func TestWriteMatchesSprintf(t *testing.T) {
	type handle uint32
	cases := []struct {
		format string
		args   []any
	}{
		{"%s = %d;", []any{"x", 3}},
		{"%d%%%s", []any{int64(-7), "y"}},
		{"%s", []any{""}},
		{"[%d][%d]", []any{uint32(4), uint8(255)}},
		{"%s %d", []any{"named", handle(9)}}, // named type: fmt path
		{"%c%s", []any{'a', "b"}},            // other verb: fmt path
		{"%s %s", []any{"only one"}},         // missing argument
		{"%s", []any{"a", "extra"}},          // extra argument
		{"%d", []any{"not an int"}},          // wrong type
		{"trailing %", []any{"x"}},           // dangling percent
		{"%5d|%-3s|", []any{42, "z"}},        // flags: fmt path
	}
	for _, c := range cases {
		var w Writer
		w.write(c.format, c.args...)
		if got, want := w.Out.String(), fmt.Sprintf(c.format, c.args...); got != want {
			t.Errorf("write(%q, %v) = %q, want %q", c.format, c.args, got, want)
		}
	}
}
