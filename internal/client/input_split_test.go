package client

import (
	"reflect"
	"testing"
)

func TestNextInput(t *testing.T) {
	tests := []struct {
		name string
		in   string
		bulk bool
		want []string
		left string
	}{
		{"typed text stays whole", "echo hi\r", true, []string{"echo hi\r"}, ""},
		{"mouse events are separated", "\033[<35;1;2M\033[<0;3;4m", true, []string{"\033[<35;1;2M", "\033[<0;3;4m"}, ""},
		{"mouse event inside text", "ab\033[<64;1;1Mcd", true, []string{"ab", "\033[<64;1;1M", "cd"}, ""},
		{"split mouse event waits", "ab\033[<64;1", true, []string{"ab"}, "\033[<64;1"},
		{"keys one at a time", "jj\033[A\033OBé\033", false, []string{"j", "j", "\033[A", "\033OB", "é", "\033"}, ""},
		{"paste marker is separated", "ab\033[200~cd", true, []string{"ab", "\033[200~", "cd"}, ""},
		{"split paste marker waits", "ab\033[20", true, []string{"ab"}, "\033[20"},
		{"paste marker in normal mode", "j\033[200~", false, []string{"j", "\033[200~"}, ""},
		{"escape is not held back", "\033", true, []string{"\033"}, ""},
		{"alt key", "\033xq", false, []string{"\033x", "q"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got []string
			rest := []byte(tt.in)
			for len(rest) > 0 {
				var token []byte
				token, rest = nextInput(rest, tt.bulk)
				if len(token) == 0 {
					break
				}
				got = append(got, string(token))
			}
			if !reflect.DeepEqual(got, tt.want) || string(rest) != tt.left {
				t.Errorf("got %q left %q, want %q left %q", got, rest, tt.want, tt.left)
			}
		})
	}
}
