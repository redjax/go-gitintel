package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/gofrs/flock"
)

var pruneNow = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

func before(age time.Duration) time.Time { return pruneNow.Add(-age) }

// pruneSeed writes metadata and a checkout of size bytes. A negative size
// writes metadata only, like a checkout that was deleted by hand.
func pruneSeed(t *testing.T, s *Service, name string, lastUsed time.Time, size int) Entry {
	t.Helper()

	sum := sha256.Sum256([]byte(name))
	entry := Entry{
		Version:         metadataVersion,
		ID:              hex.EncodeToString(sum[:]),
		RepositoryLabel: name,
		Ref:             "HEAD",
		Commit:          "0123456",
		CreatedAt:       lastUsed,
		RefreshedAt:     lastUsed,
	}

	if err := s.writeEntry(entry); err != nil {
		t.Fatal(err)
	}

	if size >= 0 {
		checkout := filepath.Join(s.root, entry.ID)
		if err := os.MkdirAll(filepath.Join(checkout, ".git"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(checkout, "data.bin"), make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return entry
}

func pruneExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func pruneLabels(result PruneResult) []string {
	labels := make([]string, 0, len(result.Items))
	for _, item := range result.Items {
		labels = append(labels, item.Entry.RepositoryLabel)
	}
	return labels
}

func (s *Service) gone(entry Entry) bool {
	return !pruneExists(filepath.Join(s.root, entry.ID)) && !pruneExists(s.metadataPath(entry.ID))
}

func (s *Service) present(entry Entry) bool {
	return pruneExists(filepath.Join(s.root, entry.ID)) && pruneExists(s.metadataPath(entry.ID))
}

func TestPruneRequiresARule(t *testing.T) {
	s := &Service{root: t.TempDir()}

	_, err := s.Prune(context.Background(), PruneOptions{})
	if !errors.Is(err, ErrNoPruneRule) {
		t.Fatalf("err = %v, want ErrNoPruneRule", err)
	}
}

func TestPruneRejectsNegativeValues(t *testing.T) {
	s := &Service{root: t.TempDir()}
	negative := -1

	for _, options := range []PruneOptions{
		{MaxAge: -time.Hour},
		{MaxSize: -1},
		{Keep: &negative},
	} {
		if _, err := s.Prune(context.Background(), options); err == nil {
			t.Errorf("options %+v: expected an error", options)
		}
	}
}

func TestPruneMaxAge(t *testing.T) {
	s := &Service{root: t.TempDir()}
	fresh := pruneSeed(t, s, "fresh", before(time.Hour), 10)
	stale := pruneSeed(t, s, "stale", before(72*time.Hour), 10)
	ancient := pruneSeed(t, s, "ancient", before(240*time.Hour), 10)

	result, err := s.Prune(context.Background(), PruneOptions{MaxAge: 48 * time.Hour, Now: pruneNow})
	if err != nil {
		t.Fatal(err)
	}

	if got := pruneLabels(result); !slices.Equal(got, []string{"ancient", "stale"}) {
		t.Errorf("selected = %v, want oldest first", got)
	}
	for _, item := range result.Items {
		if item.Status != PruneRemoved || item.Reason != PruneMaxAge {
			t.Errorf("item = %+v", item)
		}
	}

	if !s.present(fresh) || !s.gone(stale) || !s.gone(ancient) {
		t.Error("the wrong workspaces were removed")
	}
	if result.Kept != 1 || result.Pruned() != 2 || result.Freed() != 20 ||
		result.TotalBefore != 30 || result.TotalAfter() != 10 {
		t.Errorf("result = %+v", result)
	}
}

func TestPruneDryRunChangesNothing(t *testing.T) {
	s := &Service{root: t.TempDir()}
	old := pruneSeed(t, s, "old", before(240*time.Hour), 10)

	result, err := s.Prune(context.Background(), PruneOptions{
		MaxAge: time.Hour, DryRun: true, Now: pruneNow,
	})
	if err != nil {
		t.Fatal(err)
	}

	if len(result.Items) != 1 || result.Items[0].Status != PruneWouldRemove || result.Freed() != 10 {
		t.Errorf("result = %+v", result)
	}
	if !s.present(old) {
		t.Error("a dry run removed a workspace")
	}
}

func TestPruneKeep(t *testing.T) {
	s := &Service{root: t.TempDir()}
	newest := pruneSeed(t, s, "newest", before(1*time.Hour), 10)
	second := pruneSeed(t, s, "second", before(2*time.Hour), 10)
	third := pruneSeed(t, s, "third", before(3*time.Hour), 10)
	fourth := pruneSeed(t, s, "fourth", before(4*time.Hour), 10)

	keep := 2
	result, err := s.Prune(context.Background(), PruneOptions{Keep: &keep, Now: pruneNow})
	if err != nil {
		t.Fatal(err)
	}

	if got := pruneLabels(result); !slices.Equal(got, []string{"fourth", "third"}) {
		t.Errorf("selected = %v", got)
	}
	if !s.present(newest) || !s.present(second) || !s.gone(third) || !s.gone(fourth) {
		t.Error("the wrong workspaces were removed")
	}
}

func TestPruneMaxSizeRemovesLeastRecentlyUsedFirst(t *testing.T) {
	s := &Service{root: t.TempDir()}
	a := pruneSeed(t, s, "a", before(24*time.Hour), 100)
	b := pruneSeed(t, s, "b", before(48*time.Hour), 100)
	c := pruneSeed(t, s, "c", before(72*time.Hour), 100)
	d := pruneSeed(t, s, "d", before(96*time.Hour), 100)

	result, err := s.Prune(context.Background(), PruneOptions{MaxSize: 250, Now: pruneNow})
	if err != nil {
		t.Fatal(err)
	}

	if got := pruneLabels(result); !slices.Equal(got, []string{"d", "c"}) {
		t.Errorf("selected = %v", got)
	}
	for _, item := range result.Items {
		if item.Reason != PruneMaxSize {
			t.Errorf("reason = %q", item.Reason)
		}
	}
	if !s.present(a) || !s.present(b) || !s.gone(c) || !s.gone(d) {
		t.Error("the wrong workspaces were removed")
	}
	if result.TotalAfter() != 200 {
		t.Errorf("total after = %d", result.TotalAfter())
	}
}

func TestPruneRemovesMetadataForMissingCheckouts(t *testing.T) {
	s := &Service{root: t.TempDir()}
	ghost := pruneSeed(t, s, "ghost", before(240*time.Hour), -1)

	result, err := s.Prune(context.Background(), PruneOptions{MaxAge: time.Hour, Now: pruneNow})
	if err != nil {
		t.Fatal(err)
	}

	if result.Pruned() != 1 || !s.gone(ghost) {
		t.Errorf("result = %+v", result)
	}
}

func TestPruneSkipsAWorkspaceInUse(t *testing.T) {
	s := &Service{root: t.TempDir()}
	busy := pruneSeed(t, s, "busy", before(240*time.Hour), 10)
	idle := pruneSeed(t, s, "idle", before(240*time.Hour+time.Minute), 10)

	lockDir := filepath.Join(s.root, ".locks")
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		t.Fatal(err)
	}

	lock := flock.New(filepath.Join(lockDir, busy.ID+".lock"))
	locked, err := lock.TryLock()
	if err != nil || !locked {
		t.Fatalf("could not take the lock: locked=%v err=%v", locked, err)
	}
	t.Cleanup(func() { _ = lock.Unlock() })

	result, err := s.Prune(context.Background(), PruneOptions{MaxAge: time.Hour, Now: pruneNow})
	if err != nil {
		t.Fatal(err)
	}

	statuses := map[string]PruneStatus{}
	for _, item := range result.Items {
		statuses[item.Entry.RepositoryLabel] = item.Status
	}
	if statuses["busy"] != PruneSkippedInUse || statuses["idle"] != PruneRemoved {
		t.Errorf("statuses = %v", statuses)
	}
	if !s.present(busy) || !s.gone(idle) {
		t.Error("the busy workspace must survive and the idle one must go")
	}
	if result.Pruned() != 1 || result.Freed() != 10 {
		t.Errorf("only the removed workspace should count: %+v", result)
	}
}

func pruneHold(t *testing.T, s *Service, entry Entry) {
	t.Helper()

	lockDir := filepath.Join(s.root, ".locks")
	if err := os.MkdirAll(lockDir, 0o700); err != nil {
		t.Fatal(err)
	}

	lock := flock.New(filepath.Join(lockDir, entry.ID+".lock"))
	locked, err := lock.TryLock()
	if err != nil || !locked {
		t.Fatalf("could not take the lock: locked=%v err=%v", locked, err)
	}
	t.Cleanup(func() { _ = lock.Unlock() })
}

func TestPruneAll(t *testing.T) {
	s := &Service{root: t.TempDir()}
	fresh := pruneSeed(t, s, "fresh", before(time.Minute), 10)
	old := pruneSeed(t, s, "old", before(240*time.Hour), 10)
	ghost := pruneSeed(t, s, "ghost", before(time.Hour), -1)

	result, err := s.Prune(context.Background(), PruneOptions{All: true, Now: pruneNow})
	if err != nil {
		t.Fatal(err)
	}

	if got := pruneLabels(result); !slices.Equal(got, []string{"old", "ghost", "fresh"}) {
		t.Errorf("selected = %v, want oldest first", got)
	}
	for _, item := range result.Items {
		if item.Status != PruneRemoved || item.Reason != PruneAll {
			t.Errorf("item = %+v", item)
		}
	}
	if !s.gone(fresh) || !s.gone(old) || !s.gone(ghost) {
		t.Error("everything should be removed")
	}
	if result.Pruned() != 3 || result.Kept != 0 || result.Freed() != 20 || result.TotalAfter() != 0 {
		t.Errorf("result = %+v", result)
	}
}

func TestPruneAllDryRunChangesNothing(t *testing.T) {
	s := &Service{root: t.TempDir()}
	entry := pruneSeed(t, s, "keepme", before(time.Minute), 10)

	result, err := s.Prune(context.Background(), PruneOptions{All: true, DryRun: true, Now: pruneNow})
	if err != nil {
		t.Fatal(err)
	}

	if result.Pruned() != 1 || result.Items[0].Status != PruneWouldRemove || !s.present(entry) {
		t.Errorf("result = %+v", result)
	}
}

func TestPruneAllSkipsAWorkspaceInUse(t *testing.T) {
	s := &Service{root: t.TempDir()}
	busy := pruneSeed(t, s, "busy", before(time.Minute), 10)
	idle := pruneSeed(t, s, "idle", before(time.Hour), 10)
	pruneHold(t, s, busy)

	result, err := s.Prune(context.Background(), PruneOptions{All: true, Now: pruneNow})
	if err != nil {
		t.Fatal(err)
	}

	statuses := map[string]PruneStatus{}
	for _, item := range result.Items {
		statuses[item.Entry.RepositoryLabel] = item.Status
	}
	if statuses["busy"] != PruneSkippedInUse || statuses["idle"] != PruneRemoved {
		t.Errorf("statuses = %v", statuses)
	}
	if !s.present(busy) || !s.gone(idle) {
		t.Error("the busy workspace must survive")
	}
}

func TestPruneAllCannotBeCombinedWithOtherRules(t *testing.T) {
	s := &Service{root: t.TempDir()}
	keep := 5

	for name, options := range map[string]PruneOptions{
		"max age":  {All: true, MaxAge: time.Hour},
		"max size": {All: true, MaxSize: 1},
		"keep":     {All: true, Keep: &keep},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := s.Prune(context.Background(), options); !errors.Is(err, ErrPruneAllWithRules) {
				t.Fatalf("err = %v, want ErrPruneAllWithRules", err)
			}
		})
	}
}
