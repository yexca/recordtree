package mega

import (
	"bytes"
	"unicode/utf8"
)

const (
	// outputLimit is the length of each output in a result, in characters.
	outputLimit = 4000
	// chunkLimit is the length of a chunk of live output, in characters.
	chunkLimit = 4096
)

// textStream turns the bytes of one output into text and forwards it line by line. Invalid UTF-8
// becomes U+FFFD, and "\r\n" and "\r" become "\n".
type textStream struct {
	forward func(chunk string)
	keep    int    // Number of characters to keep for the result.
	kept    []rune // The first characters of the output.

	undecoded   []byte // Start of a character whose other bytes have not arrived.
	line        []rune // Start of a line whose end has not arrived.
	afterReturn bool   // The last character was "\r", so a "\n" belongs to it.
}

func (s *textStream) Write(data []byte) (int, error) {
	s.decode(append(s.undecoded, data...), false)
	return len(data), nil
}

// finish forwards what is left when the output has ended.
func (s *textStream) finish() {
	s.decode(s.undecoded, true)
	s.endChunk()
}

func (s *textStream) decode(data []byte, ended bool) {
	for len(data) > 0 && (ended || utf8.FullRune(data)) {
		char, size := utf8.DecodeRune(data)
		if char == utf8.RuneError && size == 1 {
			size = invalidLength(data)
		}
		data = data[size:]
		s.add(char)
	}
	s.undecoded = bytes.Clone(data)
}

// invalidLength returns how many of the first bytes one U+FFFD stands for: as many as could still
// have become a character, which is what Python does.
func invalidLength(data []byte) int {
	length := 1
	for length < len(data) && !utf8.FullRune(data[:length+1]) {
		length++
	}
	return length
}

func (s *textStream) add(char rune) {
	if char == '\n' && s.afterReturn {
		s.afterReturn = false
		return
	}
	s.afterReturn = char == '\r'
	if s.afterReturn {
		char = '\n'
	}
	if len(s.kept) < s.keep {
		s.kept = append(s.kept, char)
	}
	s.line = append(s.line, char)
	if char == '\n' || len(s.line) == chunkLimit {
		s.endChunk()
	}
}

func (s *textStream) endChunk() {
	if len(s.line) > 0 {
		s.forward(string(s.line))
		s.line = s.line[:0]
	}
}

// truncate shortens text to outputLimit characters.
func truncate(text string) string {
	if utf8.RuneCountInString(text) <= outputLimit {
		return text
	}
	return string([]rune(text)[:outputLimit-15]) + "...<truncated>"
}
