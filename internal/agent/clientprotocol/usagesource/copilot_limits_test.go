package usagesource_test

import (
	"testing"

	"github.com/sortie-ai/sortie/internal/agent/clientprotocol/usagesource"
	"github.com/sortie-ai/sortie/internal/domain"
)

func TestCopilotTokenLimitOf(t *testing.T) {
	t.Parallel()

	const budgetMessage = "Execution failed: Request exceeds the model's prompt budget after reserving output (210000 tokens; limit 200000). Reduce context or compact before continuing."
	tests := []struct {
		name string
		e    usagesource.CopilotSessionError
		want bool
	}{
		{"prompt-budget query", usagesource.CopilotSessionError{ErrorType: "query", Message: budgetMessage}, true},
		{"query with another failure", usagesource.CopilotSessionError{ErrorType: "query", Message: "Execution failed: upstream unavailable"}, false},
		{"provider body in a query message", usagesource.CopilotSessionError{ErrorType: "query", Message: "Error: 400 context length exceeded"}, false},
		{"budget wording under a refusal type", usagesource.CopilotSessionError{ErrorType: "quota", Message: budgetMessage}, false},
		{"no error type", usagesource.CopilotSessionError{Message: budgetMessage}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := usagesource.CopilotTokenLimitOf(tt.e); got != tt.want {
				t.Errorf("CopilotTokenLimitOf(%+v) = %v, want %v", tt.e, got, tt.want)
			}
		})
	}
}

func TestSessionErrorRefusal(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		data        string
		wantParse   bool
		wantMessage string
		wantRefusal bool
		wantQuota   bool
	}{
		{name: "quota reads its reset from the quota windows", data: `{"errorType":"quota"}`, wantParse: true, wantRefusal: true, wantQuota: true},
		{name: "rate_limit has no quota window", data: `{"errorType":"rate_limit"}`, wantParse: true, wantRefusal: true},
		{name: "query is not a refusal", data: `{"errorType":"query","message":"failed"}`, wantParse: true, wantMessage: "failed"},
		{name: "recognition is exact", data: `{"errorType":"Quota"}`, wantParse: true},
		{name: "non-string members read as empty", data: `{"errorType":402,"message":["x"]}`, wantParse: true},
		{name: "message is trimmed", data: `{"errorType":"quota","message":"  out \n"}`, wantParse: true, wantMessage: "out", wantRefusal: true, wantQuota: true},
		{name: "array data", data: `["quota"]`},
		{name: "null data", data: `null`},
		{name: "empty data", data: ``},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			e, err := usagesource.CopilotParseSessionError([]byte(tt.data))
			if (err == nil) != tt.wantParse {
				t.Fatalf("ParseSessionError(%q) error = %v, want success %v", tt.data, err, tt.wantParse)
			}
			refusal, ok := usagesource.CopilotRefusalOf(e)

			if e.Message != tt.wantMessage || ok != tt.wantRefusal || refusal.QuotaWindow != tt.wantQuota {
				t.Errorf("ParseSessionError(%q) = message %q, refusal %v, quota window %v, want %q, %v, %v",
					tt.data, e.Message, ok, refusal.QuotaWindow, tt.wantMessage, tt.wantRefusal, tt.wantQuota)
			}
			if ok && refusal.Limit != (domain.UsageLimit{ModelOnly: true}) {
				t.Errorf("RefusalOf(%q).Limit = %+v, want model-only with no reset", tt.data, refusal.Limit)
			}
		})
	}
}
