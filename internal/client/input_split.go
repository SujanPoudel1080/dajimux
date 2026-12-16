package client

import (
	"bytes"
	"unicode/utf8"
)

var mousePrefix = []byte("\033[<")

// nextInput takes the next unit of input from data. One read can return several
// key presses and mouse events together, particularly over SSH.
//
// Mouse reports are always returned on their own. Other input is returned
// whole when bulk is set, as for typing and pastes going to a shell, and one
// key at a time otherwise. An empty token means data ends with an incomplete
// mouse report, to be retried once more input arrives.
func nextInput(data []byte, bulk bool) (token, rest []byte) {
	if bytes.HasPrefix(data, mousePrefix) {
		i := len(mousePrefix)
		for i < len(data) && (data[i] == ';' || (data[i] >= '0' && data[i] <= '9')) {
			i++
		}
		if i == len(data) && i < 32 {
			return nil, data
		}
		return data[:min(i+1, len(data))], data[min(i+1, len(data)):]
	}
	if bulk {
		if i := bytes.Index(data, mousePrefix); i > 0 {
			return data[:i], data[i:]
		}
		return data, nil
	}
	n := keyLength(data)
	return data[:n], data[n:]
}

// keyLength returns how many bytes the first key press in data occupies.
func keyLength(data []byte) int {
	if data[0] != 0x1b || len(data) == 1 {
		_, n := utf8.DecodeRune(data)
		return n
	}
	switch data[1] {
	case '[':
		for i := 2; i < len(data); i++ {
			if data[i] >= 0x40 && data[i] <= 0x7e {
				return i + 1
			}
		}
		return len(data)
	case 'O':
		return min(3, len(data))
	case 0x1b: // Escape pressed, followed by another sequence
		return 1
	}
	_, n := utf8.DecodeRune(data[1:])
	return 1 + n
}

// normalizeArrow rewrites the arrow keys sent in application cursor mode, which
// the focused program may have enabled, to the form dajimux's own modes expect.
func normalizeArrow(key []byte) []byte {
	if len(key) == 3 && key[0] == 0x1b && key[1] == 'O' && key[2] >= 'A' && key[2] <= 'D' {
		return []byte{0x1b, '[', key[2]}
	}
	return key
}
