package cerebras

import (
	"context"
	"strings"
	"testing"

	"github.com/rxbynerd/stint/internal/types"
)

func TestStub(t *testing.T) {
	c := New()
	if c.Provider() != types.ProviderCerebras {
		t.Errorf("provider = %s", c.Provider())
	}
	ok, reason := c.Available()
	if ok {
		t.Error("stub reports available")
	}
	if !strings.Contains(reason, "no usage or billing API") {
		t.Errorf("reason = %q", reason)
	}
	if !c.Unsupported() {
		t.Error("stub must mark itself unsupported, not merely skipped")
	}
	if _, err := c.Collect(context.Background(), "2026-07-11"); err == nil {
		t.Error("Collect must refuse")
	}
}
