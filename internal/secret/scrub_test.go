package secret

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
)

func TestScrub(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			"anthropic admin key",
			"request failed: x-api-key sk-ant-admin01-AbCdEf123456789GhIjKl rejected",
			"[REDACTED:sk-key]",
		},
		{
			"openai admin key",
			"401 for key sk-admin-XyZ987654321AbCdEfGh",
			"[REDACTED:sk-key]",
		},
		{
			"openai project key",
			"sk-proj--AbC123dEf456GhI789jKl",
			"[REDACTED:sk-key]",
		},
		{
			"openrouter key",
			"sk-or-v1-e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0",
			"[REDACTED:sk-key]",
		},
		{
			"cerebras key",
			"csk-3jf9d8s7a6f5d4s3a2f1d0s9a8",
			"[REDACTED:csk-key]",
		},
		{
			"aws access key id",
			"credential AKIAIOSFODNN7EXAMPLE invalid",
			"[REDACTED:aws-key-id]",
		},
		{
			"aws sts key id",
			"ASIAIOSFODNN7EXAMPLE expired",
			"[REDACTED:aws-key-id]",
		},
		{
			"aws secret access key",
			"secret wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY leaked",
			"[REDACTED:high-entropy]",
		},
		{
			"bearer header",
			"Authorization: Bearer abc123def456",
			"[REDACTED:bearer-token]",
		},
		{
			"x-api-key header",
			`"x-api-key": "someopaquevalue"`,
			"[REDACTED:x-api-key]",
		},
		{
			"jwt",
			"token eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.dBjftJeZ4CVPmB92K27uhbUJU1p1r_wW1gFWFOEjXk8",
			"[REDACTED:jwt]",
		},
		{
			"prose untouched",
			"collected 14 records for anthropic on 2026-07-11",
			"collected 14 records for anthropic on 2026-07-11",
		},
		{
			"env var name untouched",
			"credential STINT_OPENAI_ADMIN_KEY not set",
			"credential STINT_OPENAI_ADMIN_KEY not set",
		},
		{
			"model id untouched",
			"no price for model anthropic.claude-sonnet-4-5-20250929-v1:0",
			"no price for model anthropic.claude-sonnet-4-5-20250929-v1:0",
		},
		{
			"arn untouched",
			"resource arn:aws:cloudwatch:eu-west-2:786874932855:metric",
			"resource arn:aws:cloudwatch:eu-west-2:786874932855:metric",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Scrub(tt.in)
			if tt.in == tt.want {
				if got != tt.want {
					t.Fatalf("Scrub(%q) = %q, want unchanged", tt.in, got)
				}
				return
			}
			if !strings.Contains(got, tt.want) {
				t.Fatalf("Scrub(%q) = %q, want to contain %q", tt.in, got, tt.want)
			}
			// Whatever the marker, no fragment of the original secret
			// tail may survive. Check the longest run after the last
			// space of the input that is not in the output.
			for frag := range strings.FieldsSeq(tt.in) {
				if len(frag) >= 20 && strings.Contains(got, frag) {
					t.Fatalf("Scrub(%q) = %q, secret fragment %q survived", tt.in, got, frag)
				}
			}
		})
	}
}

func TestScrubHandlerMasksEverything(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(NewScrubHandler(slog.NewTextHandler(&buf, nil)))

	log = log.With("bound", "sk-ant-admin01-BoundAttrValue123456")
	log.Info("key sk-admin-MessageValue1234567890 rejected",
		"attr", "sk-or-v1-abcdef1234567890abcdef1234567890",
		slog.Group("g", slog.String("nested", "csk-nestedvalue1234567890")),
		"err", context.DeadlineExceeded,
	)

	out := buf.String()
	for _, leak := range []string{"BoundAttrValue", "MessageValue", "sk-or-v1-a", "nestedvalue"} {
		if strings.Contains(out, leak) {
			t.Errorf("handler output leaked %q: %s", leak, out)
		}
	}
	if !strings.Contains(out, "deadline exceeded") {
		t.Errorf("handler output lost benign error text: %s", out)
	}
}
