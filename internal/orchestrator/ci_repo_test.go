package orchestrator

import (
	"context"
	"errors"
	"testing"

	"github.com/sortie-ai/sortie/internal/domain"
)

// repoAwareCI records the repository of each call and answers with its fields.
type repoAwareCI struct {
	domain.CIStatusProvider
	calls []string
}

func (c *repoAwareCI) FetchCIStatus(_ context.Context, ref string) (domain.CIResult, error) {
	c.calls = append(c.calls, "project:"+ref)
	return domain.CIResult{Ref: ref}, nil
}

func (c *repoAwareCI) FetchCIStatusForRepo(_ context.Context, owner, repo, ref string) (domain.CIResult, error) {
	c.calls = append(c.calls, "repo:"+owner+"/"+repo+":"+ref)
	return domain.CIResult{Ref: owner + "/" + repo + "@" + ref}, nil
}

var (
	_ domain.CIStatusProvider     = (*repoAwareCI)(nil)
	_ domain.RepoCIStatusProvider = (*repoAwareCI)(nil)
)

func TestFetchCIStatusForReaction(t *testing.T) {
	t.Parallel()

	t.Run("reads the pull request's own repository", func(t *testing.T) {
		t.Parallel()
		provider := &repoAwareCI{}
		result, err := fetchCIStatusForReaction(context.Background(), provider, &CIReactionData{Owner: "org", Repo: "other"}, "abc")
		if err != nil {
			t.Fatalf("fetchCIStatusForReaction: unexpected error: %v", err)
		}
		if result.Ref != "org/other@abc" {
			t.Errorf("result came from %q, want %q", result.Ref, "org/other@abc")
		}
		if len(provider.calls) != 1 || provider.calls[0] != "repo:org/other:abc" {
			t.Errorf("calls = %v, want [repo:org/other:abc]", provider.calls)
		}
	})

	t.Run("a provider that cannot read another repository answers for its project", func(t *testing.T) {
		t.Parallel()
		provider := &mockCIProvider{result: domain.CIResult{Status: domain.CIStatusPassing}}
		if _, err := fetchCIStatusForReaction(context.Background(), provider, &CIReactionData{Owner: "org", Repo: "other"}, "abc"); err != nil {
			t.Fatalf("fetchCIStatusForReaction: unexpected error: %v", err)
		}
		if len(provider.lastRef) != 1 || provider.lastRef[0] != "abc" {
			t.Errorf("refs requested = %v, want [abc]", provider.lastRef)
		}
	})

	t.Run("an entry without a repository answers for its project", func(t *testing.T) {
		t.Parallel()
		provider := &repoAwareCI{}
		if _, err := fetchCIStatusForReaction(context.Background(), provider, &CIReactionData{}, "abc"); err != nil {
			t.Fatalf("fetchCIStatusForReaction: unexpected error: %v", err)
		}
		if len(provider.calls) != 1 || provider.calls[0] != "project:abc" {
			t.Errorf("calls = %v, want [project:abc]", provider.calls)
		}
	})

	t.Run("an error of the provider is returned", func(t *testing.T) {
		t.Parallel()
		want := errors.New("boom")
		provider := &mockCIProvider{err: want}
		if _, err := fetchCIStatusForReaction(context.Background(), provider, &CIReactionData{Owner: "org", Repo: "other"}, "abc"); !errors.Is(err, want) {
			t.Errorf("error = %v, want %v", err, want)
		}
	})
}
