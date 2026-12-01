package selfcmd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	selfupdate "ingit.dev/redjax/go-gitintel/internal/services/selfUpdate"
)

func newTestRoot(version string) *cobra.Command {
	root := &cobra.Command{
		Use:           "gitintel",
		Version:       version,
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	root.AddCommand(NewCommand())

	return root
}

func TestSelfListsTheUpdateCommand(t *testing.T) {
	root := newTestRoot("0.1.0")

	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"self"})

	if err := root.ExecuteContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "update") {
		t.Errorf("help does not list update:\n%s", out.String())
	}
}

func TestUpdateRefusesDevBuildsBeforeUsingTheNetwork(t *testing.T) {
	root := newTestRoot("dev")
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	root.SetArgs([]string{"self", "update", "--check"})

	err := root.ExecuteContext(context.Background())
	if !errors.Is(err, selfupdate.ErrDevBuild) {
		t.Fatalf("err = %v, want ErrDevBuild", err)
	}
}

func TestUpdateFlagsAreNotConfigFlags(t *testing.T) {
	root := newTestRoot("0.1.0")

	command, _, err := root.Find([]string{"self", "update"})
	if err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"to", "check", "force"} {
		if command.Flags().Lookup(name) == nil {
			t.Errorf("missing --%s flag", name)
		}
		if strings.Contains(name, ".") {
			t.Errorf("--%s would be treated as a config flag", name)
		}
	}
}
