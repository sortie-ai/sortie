package jira

import (
	"encoding/json"
	"strings"

	"github.com/sortie-ai/sortie/internal/domain"
	"github.com/sortie-ai/sortie/internal/httpkit"
	"github.com/sortie-ai/sortie/internal/issuekit"
)

// blockerLinkTypeName is the Jira link type name used to identify
// blocking relationships. Links with this type and a non-nil
// inwardIssue produce a BlockerRef.
const blockerLinkTypeName = "Blocks"

// searchResponse represents the cursor-paginated search response.
type searchResponse struct {
	Issues        []jiraIssue `json:"issues"`
	NextPageToken string      `json:"nextPageToken,omitempty"`
}

// searchResponseV2 represents the offset-paginated search response.
type searchResponseV2 struct {
	StartAt    int         `json:"startAt"`
	MaxResults int         `json:"maxResults"`
	Total      int         `json:"total"`
	Issues     []jiraIssue `json:"issues"`
}

// jiraIssue represents a single issue in a search or issue-detail response.
type jiraIssue struct {
	ID     string     `json:"id"`
	Key    string     `json:"key"`
	Fields jiraFields `json:"fields"`
}

type jiraFields struct {
	Summary     string          `json:"summary"`
	Status      *jiraStatus     `json:"status"`
	Priority    *jiraPriority   `json:"priority"`
	Labels      []string        `json:"labels"`
	Assignee    *jiraUser       `json:"assignee"`
	IssueType   *jiraIssueType  `json:"issuetype"`
	Parent      *jiraParent     `json:"parent"`
	IssueLinks  []jiraIssueLink `json:"issuelinks"`
	Description json.RawMessage `json:"description"`
	Created     string          `json:"created"`
	Updated     string          `json:"updated"`
}

type jiraStatus struct {
	Name string `json:"name"`
}

type jiraPriority struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type jiraUser struct {
	DisplayName string `json:"displayName"`
	AccountID   string `json:"accountId"`
	AccountType string `json:"accountType"`
	Name        string `json:"name"`
}

type jiraIssueType struct {
	Name string `json:"name"`
}

type jiraParent struct {
	ID  string `json:"id"`
	Key string `json:"key"`
}

type jiraIssueLink struct {
	Type         jiraLinkType     `json:"type"`
	InwardIssue  *jiraLinkedIssue `json:"inwardIssue,omitempty"`
	OutwardIssue *jiraLinkedIssue `json:"outwardIssue,omitempty"`
}

type jiraLinkType struct {
	Name   string `json:"name"`
	Inward string `json:"inward"`
}

type jiraLinkedIssue struct {
	ID     string                 `json:"id"`
	Key    string                 `json:"key"`
	Fields *jiraLinkedIssueFields `json:"fields,omitempty"`
}

type jiraLinkedIssueFields struct {
	Status *jiraStatus `json:"status,omitempty"`
}

// commentResponse represents GET /rest/api/3/issue/{id}/comment response.
type commentResponse struct {
	StartAt    int           `json:"startAt"`
	MaxResults int           `json:"maxResults"`
	Total      int           `json:"total"`
	Comments   []jiraComment `json:"comments"`
}

type jiraComment struct {
	ID      string          `json:"id"`
	Author  *jiraUser       `json:"author"`
	Body    json.RawMessage `json:"body"`
	Created string          `json:"created"`
	Updated string          `json:"updated"`
}

// normalizeSearchIssue maps a Jira API issue to a domain.Issue. The
// endpoint is used to construct the browse URL, which carries no userinfo
// of the endpoint. Labels are lowercased, priority id parsed as integer
// (nil on failure), and blocker refs extracted from issuelinks. The
// description body is extracted per apiVersion: ADF is flattened on "3", the
// raw wiki-markup string is preserved on "2".
func normalizeSearchIssue(apiVersion, endpoint string, ji jiraIssue) domain.Issue {
	issue := domain.Issue{
		ID:          ji.ID,
		Identifier:  ji.Key,
		Title:       ji.Fields.Summary,
		Description: extractBody(apiVersion, ji.Fields.Description),
		URL:         httpkit.RedactURLUserinfo(endpoint) + "/browse/" + ji.Key,
		CreatedAt:   ji.Fields.Created,
		UpdatedAt:   ji.Fields.Updated,
	}

	if ji.Fields.Status != nil {
		issue.State = ji.Fields.Status.Name
	}

	if ji.Fields.Priority != nil {
		issue.Priority = issuekit.ParsePriorityIntFromString(ji.Fields.Priority.ID)
		issue.PriorityName = ji.Fields.Priority.Name
	}

	issue.Labels = issuekit.NormalizeLabels(ji.Fields.Labels)

	if ji.Fields.Assignee != nil {
		issue.Assignee = ji.Fields.Assignee.DisplayName
	}

	if ji.Fields.IssueType != nil {
		issue.IssueType = ji.Fields.IssueType.Name
	}

	if ji.Fields.Parent != nil {
		issue.Parent = &domain.ParentRef{
			ID:         ji.Fields.Parent.ID,
			Identifier: ji.Fields.Parent.Key,
		}
	}

	issue.BlockedBy = extractBlockers(ji.Fields.IssueLinks)

	return issue
}

// extractBlockers filters issuelinks for inward "Blocks" relationships
// and returns the corresponding BlockerRef values.
func extractBlockers(links []jiraIssueLink) []domain.BlockerRef {
	blockers := []domain.BlockerRef{}
	for _, link := range links {
		if link.Type.Name != blockerLinkTypeName || link.InwardIssue == nil {
			continue
		}
		ref := domain.BlockerRef{
			ID:         link.InwardIssue.ID,
			Identifier: link.InwardIssue.Key,
		}
		if link.InwardIssue.Fields != nil && link.InwardIssue.Fields.Status != nil {
			ref.State = link.InwardIssue.Fields.Status.Name
		}
		blockers = append(blockers, ref)
	}
	return blockers
}

// normalizeComments maps Jira comment objects to domain.Comment
// values. Comment bodies are extracted per apiVersion: ADF is
// flattened on "3", the raw wiki-markup string is preserved on "2".
// The author identity is the account ID, else the username, and the
// kind comes from the account type; the display author keeps the
// display name, and a nil author produces empty author fields.
func normalizeComments(apiVersion string, comments []jiraComment) []domain.Comment {
	source := make([]issuekit.SourceComment, len(comments))
	for i, c := range comments {
		source[i] = issuekit.SourceComment{
			ID:        c.ID,
			Body:      extractBody(apiVersion, c.Body),
			CreatedAt: c.Created,
			UpdatedAt: c.Updated,
		}
		if c.Author != nil {
			source[i].Author = c.Author.DisplayName
		}
		source[i].AuthorID, source[i].AuthorKind = jiraCommentAuthor(c.Author)
	}
	return issuekit.NormalizeComments(source)
}

// jiraCommentAuthor returns the identity and kind of a comment author.
func jiraCommentAuthor(user *jiraUser) (string, domain.CommentAuthorKind) {
	if user == nil {
		return "", domain.CommentAuthorUnknown
	}
	id := user.AccountID
	if id == "" {
		id = user.Name
	}
	switch {
	case strings.EqualFold(user.AccountType, "atlassian"):
		return id, domain.CommentAuthorPerson
	case strings.EqualFold(user.AccountType, "app"):
		return id, domain.CommentAuthorBot
	case strings.EqualFold(user.AccountType, "customer"):
		return id, domain.CommentAuthorExternal
	case user.AccountType != "":
		return id, domain.CommentAuthorUnknown
	case id != "":
		// Data Center sends no account type, so a named author cannot
		// be told from a customer or an automation user.
		return id, domain.CommentAuthorPerson
	}
	return id, domain.CommentAuthorUnknown
}

// extractBody returns the body text for a description or comment field
// according to the API version. On version "2" the raw message is a
// quoted JSON string carrying Jira wiki markup; it is decoded and
// returned verbatim, with no markup translation. On any other version
// the raw message is an ADF document, which is flattened to text.
// Empty or invalid input yields an empty string.
func extractBody(apiVersion string, raw json.RawMessage) string {
	if apiVersion == "2" {
		if len(raw) == 0 {
			return ""
		}
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return ""
		}
		return s
	}
	return flattenADF(unmarshalADF(raw))
}

// unmarshalADF decodes a json.RawMessage into an any value suitable
// for flattenADF. Returns nil on empty or invalid input.
func unmarshalADF(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil
	}
	return v
}

// transitionsResponse represents GET /rest/api/3/issue/{id}/transitions.
type transitionsResponse struct {
	Transitions []jiraTransition `json:"transitions"`
}

// jiraTransition represents a single available workflow transition.
type jiraTransition struct {
	ID   string               `json:"id"`
	Name string               `json:"name"`
	To   jiraTransitionTarget `json:"to"`
}

// jiraTransitionTarget represents the destination status of a transition.
type jiraTransitionTarget struct {
	Name string `json:"name"`
}
