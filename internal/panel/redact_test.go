package panel

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/cedar2025/xboard-node/internal/config"
)

const fakeToken = "super-secret-fake-token"

// TestGetConfig_TokenNotLeakedOnTransportError verifies that when a GET request
// fails at the transport layer, the returned error does not contain the panel
// token even though the token is carried in the request query string.
func TestGetConfig_TokenNotLeakedOnTransportError(t *testing.T) {
	// 127.0.0.1:1 refuses connections immediately, so Do() returns a *url.Error
	// whose message embeds the full request URL (token in query).
	client := NewClient(config.PanelConfig{
		URL:    "http://127.0.0.1:1",
		Token:  fakeToken,
		NodeID: 1,
	})

	_, err := client.GetConfig()
	if err == nil {
		t.Fatal("expected a transport error")
	}
	if strings.Contains(err.Error(), fakeToken) {
		t.Fatalf("token leaked into error message: %v", err)
	}
	if !strings.Contains(err.Error(), "REDACTED") {
		t.Errorf("expected redacted placeholder in error, got: %v", err)
	}
}

// TestSanitizeErr_PreservesErrorChain verifies that redaction keeps the wrapped
// error chain intact so errors.Is (cancellation) and errors.As keep working.
func TestSanitizeErr_PreservesErrorChain(t *testing.T) {
	urlErr := &url.Error{
		Op:  "Get",
		URL: "http://panel.example.com/api/v1/server/UniProxy/config?token=" + fakeToken + "&node_id=1",
		Err: context.Canceled,
	}
	// Mirrors real usage: the transport error is sanitized first, then callers
	// wrap it (fmt.Errorf renders its message eagerly, so the order matters).
	sanitized := sanitizeErr(urlErr)
	wrapped := fmt.Errorf("get config: %w", sanitized)

	if strings.Contains(wrapped.Error(), fakeToken) {
		t.Fatalf("token leaked after sanitize: %v", wrapped)
	}
	if !errors.Is(wrapped, context.Canceled) {
		t.Fatal("errors.Is(context.Canceled) must survive redaction")
	}
	var extracted *url.Error
	if !errors.As(wrapped, &extracted) {
		t.Fatal("errors.As(*url.Error) must survive redaction")
	}
	// The shared error object must not be mutated: the original *url.Error keeps
	// its real URL, and redaction lives only in the rendered message.
	if extracted != urlErr {
		t.Error("expected the original *url.Error to remain in the chain")
	}
	if !strings.Contains(urlErr.URL, fakeToken) {
		t.Error("sanitizeErr must not mutate the shared error object")
	}
}

// TestRedactAuthParams verifies only credential params are scrubbed.
func TestRedactAuthParams(t *testing.T) {
	in := "http://panel.example.com/api?token=" + fakeToken + "&node_id=7&node_type=vmess"
	out := redactAuthParams(in)
	if strings.Contains(out, fakeToken) {
		t.Fatalf("token not redacted: %s", out)
	}
	if !strings.Contains(out, "node_id=7") || !strings.Contains(out, "node_type=vmess") {
		t.Errorf("non-sensitive params should be preserved, got: %s", out)
	}
}

func TestRedactAuthParamsRejectsCredentialEdgeCases(t *testing.T) {
	for _, raw := range []string{
		"https://fake-user:fake-password@panel.example/api?token=fake%2Ftoken&node_id=7",
		"https://fake-user:fake-password@panel.example/api?TOKEN=fake-token&node_id=7",
		"https://panel.example/api?token=fake-token&broken=%zz",
		"https://fake-user:fake-password@panel.example/%zz?token=fake-token",
	} {
		out := redactAuthParams(raw)
		for _, secret := range []string{"fake-user", "fake-password", "fake-token", "fake%2Ftoken"} {
			if strings.Contains(out, secret) {
				t.Errorf("credential remains in sanitized URL: %q", out)
			}
		}
	}
}

func TestSanitizeErrScrubsAnAlreadyFormattedWrapper(t *testing.T) {
	inner := &url.Error{Op: "Get", URL: "https://fake-user:fake-password@panel.example/?token=fake-token", Err: context.DeadlineExceeded}
	original := fmt.Errorf("cached outer error: %w", inner)
	safe := sanitizeErr(original)
	for _, secret := range []string{"fake-user", "fake-password", "fake-token"} {
		if strings.Contains(fmt.Sprintf("%+v", safe), secret) {
			t.Errorf("wrapped credential remains in ordinary log output")
		}
	}
	if !errors.Is(safe, context.DeadlineExceeded) || inner.URL != "https://fake-user:fake-password@panel.example/?token=fake-token" {
		t.Fatal("redaction changed error identity or mutated the shared error")
	}
}

// TestStatusError_DoesNotEchoBody verifies that HTTP error responses surface
// only the operation and status code, never the server-provided response body.
func TestStatusError_DoesNotEchoBody(t *testing.T) {
	const secretBody = "secret-panel-diagnostic-payload"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(secretBody))
	}))
	defer ts.Close()

	client := NewClient(config.PanelConfig{URL: ts.URL, Token: fakeToken, NodeID: 1})
	_, err := client.GetConfig()
	if err == nil {
		t.Fatal("expected error for 500 response")
	}
	if strings.Contains(err.Error(), secretBody) {
		t.Fatalf("response body leaked into error: %v", err)
	}
	if !strings.Contains(err.Error(), "500") {
		t.Errorf("expected status code in error, got: %v", err)
	}
}
