package core

import "unicode"

// CountTokens approximates byte-pair tokens for source text. Words, newlines
// and each punctuation mark count as one token, and the result is clamped up
// to len/4 so a run of dense identifiers is never under-reported. Budgets are
// only honest if the counter errs high.
func CountTokens(text string) int {
	if text == "" {
		return 0
	}

	count := 0
	inWord := false
	for _, ch := range text {
		switch {
		case unicode.IsSpace(ch):
			if inWord {
				count++
				inWord = false
			}
			if ch == '\n' {
				count++
			}
		case isASCIIPunct(ch):
			if inWord {
				count++
				inWord = false
			}
			count++
		default:
			inWord = true
		}
	}
	if inWord {
		count++
	}

	charBased := (len(text) + 3) / 4
	if charBased > count {
		return charBased
	}
	return count
}

func isASCIIPunct(ch rune) bool {
	if ch > unicode.MaxASCII {
		return false
	}
	return (ch >= '!' && ch <= '/') ||
		(ch >= ':' && ch <= '@') ||
		(ch >= '[' && ch <= '`') ||
		(ch >= '{' && ch <= '~')
}
