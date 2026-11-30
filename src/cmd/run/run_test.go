package run

import (
	"reflect"
	"testing"
)

func TestSplitProgramArgs(t *testing.T) {
	tests := []struct {
		name  string
		args  []string
		build []string
		prog  []string
	}{
		{"no separator", []string{"main.nsr", "--debug"}, []string{"main.nsr", "--debug"}, nil},
		{"separator", []string{"main.nsr", "--", "a", "--b"}, []string{"main.nsr"}, []string{"a", "--b"}},
		{"separator first", []string{"--", "a"}, nil, []string{"a"}},
		{"separator only", []string{"--"}, nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, p := splitProgramArgs(tt.args)
			if !reflect.DeepEqual(b, tt.build) || !reflect.DeepEqual(p, tt.prog) {
				t.Fatalf("splitProgramArgs(%v) = %v, %v; want %v, %v", tt.args, b, p, tt.build, tt.prog)
			}
		})
	}
}
