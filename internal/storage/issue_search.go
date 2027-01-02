package storage

import (
	"strings"
	"unicode/utf8"
)

// IssueSearchText is what a search looks at in one run.
type IssueSearchText struct{ Identifier, DisplayIdentifier, Title string }

// IssueSearch is prepared once per read. The zero value matches every run.
type IssueSearch struct {
	words []string // each with its letters in order
	text  string   // as a whole
}

// ParseIssueSearch takes the words of q and the whole of text and returns the search for both in any letter case.
func ParseIssueSearch(q, text string) IssueSearch {
	return IssueSearch{words: strings.Fields(foldCase(q)), text: foldCase(text)}
}

// IsZero reports whether s, having neither a word nor a text, matches every run.
func (s IssueSearch) IsZero() bool {
	return len(s.words) == 0 && s.text == ""
}

// Matches reports whether run, taken alone, holds every word of s and contains its text.
func (s IssueSearch) Matches(run IssueSearchText) bool {
	identifier := foldCase(run.Identifier)
	display := foldCase(run.DisplayIdentifier)
	title := foldCase(run.Title)
	if !strings.Contains(title, s.text) && !strings.Contains(identifier, s.text) && !strings.Contains(display, s.text) {
		return false
	}

	// The letters of common words stand in order in many repository names, so
	// a word must not be found in the repository part of owner/repo#12 alone.
	var own int
	if strings.HasSuffix(display, identifier) {
		own = len(display) - len(identifier)
	}
	for _, word := range s.words {
		if !holdsInOrder(title, word, 0) && !holdsInOrder(identifier, word, 0) && !holdsInOrder(display, word, own) {
			return false
		}
	}
	return true
}

// foldCase goes through upper case because some letters, such as the Greek
// sigma, have two lower-case forms and only one upper-case form.
func foldCase(s string) string {
	return strings.ToLower(strings.ToUpper(s))
}

// holdsInOrder reports whether the letters of word stand in text in this order,
// the last of them at or after the byte offset own.
func holdsInOrder(text, word string, own int) bool {
	position := 0
	for i, letter := range word {
		width := utf8.RuneLen(letter)
		from := position
		if i+width == len(word) {
			from = max(position, own)
		}
		at := strings.IndexRune(text[from:], letter)
		if at < 0 {
			return false
		}
		position = from + at + width
	}
	return true
}
