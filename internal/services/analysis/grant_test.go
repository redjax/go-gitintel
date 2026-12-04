package analysis

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestGrantArgs(t *testing.T) {
	list := grantArgs(GrantOptions{Format: GrantFormatJSON}, "/work/repo")
	if want := []string{"list", "dir:/work/repo", "-o", "json"}; !slices.Equal(list, want) {
		t.Errorf("list = %v, want %v", list, want)
	}

	check := grantArgs(GrantOptions{Format: GrantFormatTable, Policy: "/etc/policy.yml"}, "/work/repo")
	want := []string{"check", "dir:/work/repo", "-c", "/etc/policy.yml", "-o", "table"}
	if !slices.Equal(check, want) {
		t.Errorf("check = %v, want %v", check, want)
	}
}

func TestNormalizeGrantOptions(t *testing.T) {
	got, err := normalizeGrantOptions(GrantOptions{})
	if err != nil || got.Format != GrantFormatTable {
		t.Errorf("default = %+v, %v", got, err)
	}

	if _, err := normalizeGrantOptions(GrantOptions{Format: "xml"}); err == nil {
		t.Error("expected an unsupported format to be rejected")
	}

	again, err := normalizeGrantOptions(got)
	if err != nil || again.Format != got.Format {
		t.Errorf("normalizing twice changed the result: %+v, %v", again, err)
	}
}

func TestRunGrantValidatesBeforeDoingAnyWork(t *testing.T) {
	t.Run("output writers are required", func(t *testing.T) {
		_, err := RunGrant(context.Background(), GrantOptions{})
		if err == nil || !strings.Contains(err.Error(), "grant output writers are required") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("an invalid format is rejected", func(t *testing.T) {
		_, err := RunGrant(context.Background(), GrantOptions{
			Format: "xml",
			Stdout: io.Discard,
			Stderr: io.Discard,
		})
		if err == nil || !strings.Contains(err.Error(), "grant format must be") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("a missing policy is rejected", func(t *testing.T) {
		_, err := RunGrant(context.Background(), GrantOptions{
			Policy: filepath.Join(t.TempDir(), "missing.yml"),
			Stdout: io.Discard,
			Stderr: io.Discard,
		})
		if err == nil || !strings.Contains(err.Error(), "grant policy") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("a policy directory is rejected", func(t *testing.T) {
		_, err := RunGrant(context.Background(), GrantOptions{
			Policy: t.TempDir(),
			Stdout: io.Discard,
			Stderr: io.Discard,
		})
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("an output directory is rejected", func(t *testing.T) {
		_, err := RunGrant(context.Background(), GrantOptions{
			Output: t.TempDir(),
			Stdout: io.Discard,
			Stderr: io.Discard,
		})
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("a cancelled context stops immediately", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		if _, err := RunGrant(ctx, GrantOptions{Stdout: io.Discard, Stderr: io.Discard}); err == nil {
			t.Fatal("expected an error")
		}
	})
}

func TestGrantOutputCounter(t *testing.T) {
	var buf bytes.Buffer
	counter := &grantOutputCounter{w: &buf}

	if _, err := fmt.Fprint(counter, "abc"); err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprint(counter, "de"); err != nil {
		t.Fatal(err)
	}

	if counter.n != 5 || buf.String() != "abcde" {
		t.Errorf("n = %d, output = %q", counter.n, buf.String())
	}
}

func TestEveryReconToolHasARunner(t *testing.T) {
	for _, name := range ReconToolNames {
		if reconRunners[name] == nil {
			t.Errorf("recon tool %q has no runner", name)
		}
	}

	if !slices.Contains(ReconToolNames, "grant") {
		t.Error("grant is missing from ReconToolNames")
	}
}
