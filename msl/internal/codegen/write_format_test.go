package codegen

import (
	"fmt"
	"io"
	"testing"
)

// namedInt, namedString, stringer and formatter exercise the fallback: none of
// them is a plain string or a built-in integer, so write must leave them to fmt.
type namedInt uint32

type namedString string

type stringer struct{ s string }

func (s stringer) String() string { return s.s }

type formatter struct{}

func (formatter) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, "formatted") }

// The fast path in write must produce exactly what fmt.Sprintf produces for
// every verb and argument type it accepts, and hand everything else to fmt.
// fast is whether the case must take the fast path: the output of a fallback
// case matches fmt either way, so without it a silent regression to fmt would
// pass.
func TestWriteMatchesSprintf(t *testing.T) {
	maxInt := int(^uint(0) >> 1)
	minInt := -maxInt - 1
	maxUint := ^uint(0)

	cases := []struct {
		name   string
		format string
		args   []any
		fast   bool
	}{
		{"string and int", "%s = %d;", []any{"x", 3}, true},
		{"percent verb", "%d%%%s", []any{int64(-7), "y"}, true},
		{"empty string", "%s", []any{""}, true},
		{"bracketed", "[%d][%d]", []any{uint32(4), uint8(255)}, true},

		// Every integer kind the fast path accepts, at its limits.
		{"int min", "%d", []any{minInt}, true},
		{"int max", "%d", []any{maxInt}, true},
		{"int8 min", "%d", []any{int8(-128)}, true},
		{"int8 max", "%d", []any{int8(127)}, true},
		{"int16 min", "%d", []any{int16(-32768)}, true},
		{"int16 max", "%d", []any{int16(32767)}, true},
		{"int32 min", "%d", []any{int32(-2147483648)}, true},
		{"int32 max", "%d", []any{int32(2147483647)}, true},
		{"int64 min", "%d", []any{int64(-9223372036854775808)}, true},
		{"int64 max", "%d", []any{int64(9223372036854775807)}, true},
		{"uint zero", "%d", []any{uint(0)}, true},
		{"uint max", "%d", []any{maxUint}, true},
		{"uint8 min", "%d", []any{uint8(0)}, true},
		{"uint8 max", "%d", []any{uint8(255)}, true},
		{"uint16 max", "%d", []any{uint16(65535)}, true},
		{"uint32 max", "%d", []any{uint32(4294967295)}, true},
		{"uint64 max", "%d", []any{uint64(18446744073709551615)}, true},

		// Fallback: named types, interfaces and other verbs.
		{"named int", "%s %d", []any{"named", namedInt(9)}, false},
		{"named string", "%s", []any{namedString("named")}, false},
		{"stringer", "%s", []any{stringer{"stringer"}}, false},
		{"formatter", "%d", []any{formatter{}}, false},
		{"v verb", "%v", []any{42}, false},
		{"other verb", "%c%s", []any{'a', "b"}, false},
		{"wrong type", "%d", []any{"not an int"}, false},
		{"flags", "%5d|%-3s|", []any{42, "z"}, false},

		// Argument-count mismatches and a dangling percent.
		{"missing argument", "%s %s", []any{"only one"}, false},
		{"extra argument", "%s", []any{"a", "extra"}, false},
		{"dangling percent", "trailing %", []any{"x"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := simpleFormat(c.format, c.args); got != c.fast {
				t.Errorf("simpleFormat(%q, %v) = %v, want %v", c.format, c.args, got, c.fast)
			}
			var w Writer
			w.write(c.format, c.args...)
			if got, want := w.Out.String(), fmt.Sprintf(c.format, c.args...); got != want {
				t.Errorf("write(%q, %v) = %q, want %q", c.format, c.args, got, want)
			}
		})
	}
}
