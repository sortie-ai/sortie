//go:build unix

package probe

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"testing"

	"github.com/sortie-ai/sortie/internal/agent/agenttest"
	"github.com/sortie-ai/sortie/tools/qualify/evidence"
	"github.com/sortie-ai/sortie/tools/qualify/profile"
)

const (
	truncationACPScenario = "truncation-acp-agent"
	truncationUpstreamEnv = "TRUNCATION_UPSTREAM"
)

func init() {
	probeScenarios[truncationACPScenario] = agenttest.Typed(runTruncationACPAgent)
}

// runTruncationACPAgent answers a prompt the way a runtime that continues a
// cut-off reply does: it requests another reply until one is complete, and
// fails the prompt once it has made continuations requests past the first.
func runTruncationACPAgent(_ []string, continuations int) int {
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var request struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &request); err != nil || len(request.ID) == 0 {
			continue
		}
		answer := `"error":{"code":-32601,"message":"method not found"}`
		switch request.Method {
		case "initialize":
			answer = `"result":{"protocolVersion":1,"agentInfo":{"name":"OpenCode","version":"0"},"agentCapabilities":{}}`
		case "session/new":
			answer = `"result":{"sessionId":"truncated-session"}`
		case "session/prompt":
			answer = `"error":{"code":-32603,"message":"still truncated","data":{"errorName":"output-limit"}}`
			for range continuations + 1 {
				truncated, err := requestTruncatedReply(os.Getenv(truncationUpstreamEnv))
				if err != nil {
					fmt.Fprintln(os.Stderr, err)
					return 2
				}
				if !truncated {
					answer = `"result":{"stopReason":"end_turn"}`
					break
				}
			}
		}
		if _, err := fmt.Printf(`{"jsonrpc":"2.0","id":%s,%s}`+"\n", request.ID, answer); err != nil {
			return 2
		}
	}
	if err := scanner.Err(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	return 0
}

func requestTruncatedReply(upstream string) (bool, error) {
	const body = `{"contents":[{"role":"user","parts":[{"text":"go"}]}],"tools":[{"functionDeclarations":[{"name":"probe"}]}]}`
	resp, err := http.Post(upstream+"/v1beta/models/scripted-model:generateContent", "application/json", bytes.NewBufferString(body)) //nolint:gosec,noctx // the test's own loopback stand-in
	if err != nil {
		return false, err
	}
	defer resp.Body.Close() //nolint:errcheck // read-only body
	var reply struct {
		Candidates []struct {
			FinishReason string `json:"finishReason"`
		} `json:"candidates"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&reply); err != nil {
		return false, err
	}
	if len(reply.Candidates) != 1 {
		return false, fmt.Errorf("stand-in answered status %d with %d candidates, want one", resp.StatusCode, len(reply.Candidates))
	}
	return reply.Candidates[0].FinishReason == "MAX_TOKENS", nil
}

func TestInduceProtocolLimitOutlastsTheRuntimesContinuations(t *testing.T) {
	t.Parallel()

	script := agenttest.FakeRuntime(t, t.TempDir(), "opencode", truncationACPScenario, 2)
	coords := Coordinates{CommandPath: script, Profile: profile.RuntimeProfile{
		ModelEnv:     &profile.ModelEnv{Name: truncationUpstreamEnv, FailingValue: "{upstream}"},
		ProbePrompts: map[string]string{promptKeySuccess: "please succeed"},
		EntryPoints:  map[evidence.Surface]profile.EntryPoint{evidence.SurfaceProtocol: {Args: []string{"acp"}}},
	}}

	got := induceProtocolLimit(t, coords, semanticFixture(t)).obs
	if got.Grade != evidence.GradeUsable || got.Outcome != evidence.OutcomePass || got.SessionID != "truncated-session" {
		t.Errorf("induceProtocolLimit(...) = %+v, want usable/pass for truncated-session", got)
	}
}
