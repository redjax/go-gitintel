package cmd

import (
	"testing"

	"ingit.dev/redjax/go-gitintel/internal/testutil/faketool"
)

// recon's --tools flag has the same name as the "tools" config section. It
// must be treated as a command option, not as configuration.
func TestCommandFlagsDoNotOverwriteConfigSections(t *testing.T) {
	h := newHarness(t)
	h.useTool(faketool.Tool{Name: "scc", Stdout: "ok"})

	if _, _, err := h.run("recon", h.url(), "--tools", "scc"); err != nil {
		t.Fatalf("recon --tools failed: %v", err)
	}
}
