package client

import (
	"bytes"
	"unicode/utf8"
)

var (
	mousePrefix = []byte("\033[<")
	pasteStart  = []byte("\033[200~")
	pasteEnd    = []byte("\033[201~")
)

// partialSuffix returns how many bytes at the end of data could be the start of
// marker, with the rest still to arrive.
func partialSuffix(data, marker []byte) int {
	for n := min(len(data), len(marker)-1); n > 0; n-- {
		if bytes.HasPrefix(marker, data[len(data)-n:]) {
			return n
		}
	}
	return 0
}

// nextInput takes the next unit of input from data. One read can return several
// key presses and mouse events together, particularly over SSH.
//
// Mouse reports and paste markers are always returned on their own. Other input is returned
// whole when bulk is set, as for typing and pastes going to a shell, and one
// key at a time otherwise. An empty token means data ends with an incomplete
// mouse report or paste marker, to be retried once more input arrives.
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
	if bytes.HasPrefix(data, pasteStart) {
		return data[:len(pasteStart)], data[len(pasteStart):]
	}
	// Shorter beginnings are more likely to be the Escape key or Alt+[.
	if len(data) > 2 && bytes.HasPrefix(pasteStart, data) {
		return nil, data
	}
	if bulk {
		end := len(data)
		for _, marker := range [][]byte{mousePrefix, pasteStart} {
			if i := bytes.Index(data[:end], marker); i > 0 {
				end = i
			}
		}
		if n := partialSuffix(data[:end], pasteStart); end == len(data) && n > 2 && n < end {
			end -= n
		}
		return data[:end], data[end:]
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
