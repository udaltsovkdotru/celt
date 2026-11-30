package celtsource

import "unicode/utf8"

// RuneOffsets returns the byte offset of each rune in content, with the byte
// length of content appended as a final entry. Convert between cel-go's
// rune-based source offsets and raw byte offsets with ByteOffset.
func RuneOffsets(content string) []int {
	off := make([]int, 0, len(content))
	o := 0
	for o < len(content) {
		off = append(off, o)
		_, size := utf8.DecodeRuneInString(content[o:])
		o += size
	}
	return append(off, o)
}

// ByteOffset maps a rune offset to its byte offset using off (the value of
// RuneOffsets). Out-of-range offsets clamp to a valid index.
func ByteOffset(off []int, runeOff int) int {
	if runeOff < 0 {
		return 0
	}
	if runeOff >= len(off) {
		return off[len(off)-1]
	}
	return off[runeOff]
}
