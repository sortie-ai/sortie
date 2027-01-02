package storage

import "testing"

func TestIssueSearchMatches(t *testing.T) {
	t.Parallel()

	ticket := IssueSearchText{Identifier: "BP-163", Title: "Pager fires twice"}
	forge := IssueSearchText{Identifier: "12", DisplayIdentifier: "sortie-ai/sortie#12", Title: "Pager fires twice"}
	cyrillic := IssueSearchText{Identifier: "BP-7", Title: "Ошибка входа"}
	greek := IssueSearchText{Identifier: "BP-8", Title: "ΚΟΣΜΟΣ"}
	tests := []struct {
		name    string
		run     IssueSearchText
		q, text string
		want    bool
	}{
		{name: "letters apart in a key", run: ticket, q: "bp6", want: true},
		{name: "letters apart in a title", run: ticket, q: "pgr", want: true},
		{name: "one word in the title and one in the key", run: ticket, q: "pager bp", want: true},
		{name: "non-ASCII letters in the other case", run: cyrillic, q: "ОШБ", want: true},
		{name: "q with the other small form of a letter", run: greek, q: "κοσμος", want: true},
		{name: "text with the other small form of a letter", run: greek, text: "κοσμος", want: true},
		{name: "letters of the repository name alone", run: forge, q: "sort"},
		{name: "number sign and number", run: forge, q: "#12", want: true},
		{name: "repository name running into the key", run: forge, q: "sortie-ai/sortie#12", want: true},
		{name: "text in another case with the repository name", run: forge, text: "Sortie-AI/SORTIE#12", want: true},
		{name: "text with letters apart", run: ticket, text: "pgr"},
		{name: "q met and text not", run: ticket, q: "bp6", text: "twice fires"},
		{name: "text met and q not", run: ticket, q: "retry", text: "fires twice"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := ParseIssueSearch(tt.q, tt.text).Matches(tt.run); got != tt.want {
				t.Errorf("ParseIssueSearch(%q, %q).Matches(%+v) = %t, want %t", tt.q, tt.text, tt.run, got, tt.want)
			}
		})
	}
}
