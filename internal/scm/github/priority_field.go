package github

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"

	"github.com/sortie-ai/sortie/internal/domain"
)

// priorityFieldQuery reads the fields a repository inherits from its
// account. An account holds at most 25, so one page covers them all.
const priorityFieldQuery = `query($owner: String!, $repo: String!) {
  repository(owner: $owner, name: $repo) {
    issueFields(first: 50) {
      nodes {
        ... on IssueFieldSingleSelect {
          name
          options {
            name
            priority
          }
        }
      }
    }
  }
}`

type priorityFieldResponseData struct {
	Repository struct {
		IssueFields struct {
			Nodes []githubFieldDefinition `json:"nodes"`
		} `json:"issueFields"`
	} `json:"repository"`
}

type githubFieldDefinition struct {
	Name    string `json:"name"`
	Options []struct {
		Name     string `json:"name"`
		Priority *int   `json:"priority"`
	} `json:"options"`
}

// priorityOrder is the priority field's definition. The zero value means
// that no definition has been read.
type priorityOrder struct {
	names []string
	ranks map[string]int
}

func isPriorityField(name string) bool {
	return strings.EqualFold(name, "Priority")
}

// PriorityNames returns the option names of the Priority field as last
// read, and nil before the first read. It sends no request.
func (a *GitHubAdapter) PriorityNames(_ context.Context) ([]string, error) {
	a.priorityMu.Lock()
	defer a.priorityMu.Unlock()
	return slices.Clone(a.lastPriorityOrder.names), nil
}

// rankByPriority sets PriorityRank from the field's definition. It sends
// no request when no issue has a priority, so a repository that does not
// use the field pays nothing for it.
func (a *GitHubAdapter) rankByPriority(ctx context.Context, issues []domain.Issue) {
	if !slices.ContainsFunc(issues, func(issue domain.Issue) bool { return issue.PriorityName != "" }) {
		return
	}

	order := a.currentPriorityOrder(ctx)
	for i := range issues {
		if rank, ok := order.ranks[issues[i].PriorityName]; ok {
			issues[i].PriorityRank = &rank
		}
	}
}

// currentPriorityOrder falls back to the last order read, because a
// listing must not fail for the sake of its ordering.
func (a *GitHubAdapter) currentPriorityOrder(ctx context.Context) priorityOrder {
	order, err := a.readPriorityOrder(ctx)

	a.priorityMu.Lock()
	defer a.priorityMu.Unlock()

	if err == nil {
		a.lastPriorityOrder = order
		a.priorityReadFailing = false
		return order
	}
	if !a.priorityReadFailing {
		a.priorityReadFailing = true
		fallback := "last known order"
		if len(a.lastPriorityOrder.ranks) == 0 {
			fallback = "issue age"
		}
		slog.Warn("priority field order not read",
			slog.Any("error", err),
			slog.String("fallback", fallback))
	}
	return a.lastPriorityOrder
}

func (a *GitHubAdapter) readPriorityOrder(ctx context.Context) (priorityOrder, error) {
	var envelope graphqlResponseEnvelope[priorityFieldResponseData]
	variables := map[string]any{"owner": a.owner, "repo": a.repo}
	if err := sendGraphQL(ctx, a.graphqlClient, priorityFieldQuery, variables, &envelope); err != nil {
		return priorityOrder{}, err
	}
	if len(envelope.Errors) > 0 {
		return priorityOrder{}, &domain.TrackerError{
			Kind:    domain.ErrTrackerAPI,
			Message: "graphql query returned errors: " + joinErrorMessages(envelope.Errors),
		}
	}

	for _, field := range envelope.Data.Repository.IssueFields.Nodes {
		if !isPriorityField(field.Name) {
			continue
		}
		order := priorityOrder{
			names: make([]string, 0, len(field.Options)),
			ranks: make(map[string]int, len(field.Options)),
		}
		for _, option := range field.Options {
			order.names = append(order.names, option.Name)
			if option.Priority != nil {
				order.ranks[option.Name] = *option.Priority
			}
		}
		return order, nil
	}
	return priorityOrder{}, errors.New("repository reports no single-select Priority field")
}
