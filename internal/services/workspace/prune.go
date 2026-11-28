package workspace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"time"
)

var (
	// ErrInUse means another process holds the workspace's lock.
	ErrInUse = errors.New("workspace is already in use by another process")

	// ErrNoPruneRule means Prune was called without any rule.
	ErrNoPruneRule = errors.New(
		"prune needs at least one rule: all, an age, a maximum size, or a number to keep",
	)

	// ErrPruneAllWithRules means All was combined with another rule.
	ErrPruneAllWithRules = errors.New(
		"pruning everything cannot be combined with an age, size, or keep rule",
	)

	errChangedSinceScan = errors.New("workspace was used after it was scanned")
)

// PruneReason says which rule selected a workspace.
type PruneReason string

const (
	PruneAll     PruneReason = "all"
	PruneMaxAge  PruneReason = "max-age"
	PruneKeep    PruneReason = "keep"
	PruneMaxSize PruneReason = "max-size"
)

// PruneStatus is what happened to a selected workspace.
type PruneStatus string

const (
	PruneWouldRemove    PruneStatus = "would-remove"
	PruneRemoved        PruneStatus = "removed"
	PruneSkippedInUse   PruneStatus = "skipped-in-use"
	PruneSkippedChanged PruneStatus = "skipped-used-since-scan"
	PruneFailed         PruneStatus = "failed"
)

type PruneOptions struct {
	// MaxAge removes workspaces not used for longer than this. Zero is off.
	MaxAge time.Duration

	// MaxSize removes the least recently used workspaces until the total size
	// is at most this many bytes. Zero is off.
	MaxSize int64

	// Keep removes everything except the n most recently used workspaces.
	// Nil is off. Zero removes everything.
	Keep *int

	// DryRun reports what would be removed without removing anything.
	DryRun bool

	// Now overrides the current time in tests.
	Now time.Time

	// All removes every workspace that is not in use. It cannot be combined
	// with MaxAge, MaxSize, or Keep.
	All bool
}

func (o PruneOptions) validate() error {
	switch {
	case o.MaxAge < 0:
		return errors.New("prune age must not be negative")
	case o.MaxSize < 0:
		return errors.New("prune size must not be negative")
	case o.Keep != nil && *o.Keep < 0:
		return errors.New("prune keep count must not be negative")
	case o.All && (o.MaxAge > 0 || o.MaxSize > 0 || o.Keep != nil):
		return ErrPruneAllWithRules
	case !o.All && o.MaxAge == 0 && o.MaxSize == 0 && o.Keep == nil:
		return ErrNoPruneRule
	}

	return nil
}

// PruneItem is one workspace a rule selected.
type PruneItem struct {
	Entry  Entry
	Path   string
	Size   int64
	Reason PruneReason
	Status PruneStatus
	Err    error
}

type PruneResult struct {
	// Items lists the selected workspaces, least recently used first.
	Items []PruneItem

	// Kept counts workspaces no rule selected.
	Kept int

	// TotalBefore is the total checkout size before pruning, in bytes.
	TotalBefore int64
}

// Pruned counts workspaces that were removed, or would be in a dry run.
func (r PruneResult) Pruned() int {
	count := 0
	for _, item := range r.Items {
		if item.Status == PruneRemoved || item.Status == PruneWouldRemove {
			count++
		}
	}
	return count
}

// Freed is the number of bytes removed, or that would be in a dry run.
func (r PruneResult) Freed() int64 {
	var freed int64
	for _, item := range r.Items {
		if item.Status == PruneRemoved || item.Status == PruneWouldRemove {
			freed += item.Size
		}
	}
	return freed
}

func (r PruneResult) TotalAfter() int64 {
	return r.TotalBefore - r.Freed()
}

// Prune removes workspaces selected by the rules in options. A workspace that
// is locked by a running process, or that was used after it was measured, is
// skipped and reported rather than removed.
func (s *Service) Prune(ctx context.Context, options PruneOptions) (PruneResult, error) {
	if err := options.validate(); err != nil {
		return PruneResult{}, err
	}

	now := options.Now
	if now.IsZero() {
		now = time.Now()
	}

	entries, err := s.List(ctx)
	if err != nil {
		return PruneResult{}, err
	}

	type candidate struct {
		entry Entry
		path  string
		size  int64
	}

	candidates := make([]candidate, 0, len(entries))
	var total int64

	for _, entry := range entries {
		path := filepath.Join(s.root, entry.ID)

		size, err := directorySize(ctx, path)
		if err != nil {
			return PruneResult{}, fmt.Errorf("measure workspace %s: %w", entry.ID[:12], err)
		}

		total += size
		candidates = append(candidates, candidate{entry: entry, path: path, size: size})
	}

	// Most recently used first.
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i].entry, candidates[j].entry
		if !a.RefreshedAt.Equal(b.RefreshedAt) {
			return a.RefreshedAt.After(b.RefreshedAt)
		}
		return a.ID < b.ID
	})

	reasons := make([]PruneReason, len(candidates))

	for i, c := range candidates {
		switch {
		case options.All:
			reasons[i] = PruneAll
		case options.Keep != nil && i >= *options.Keep:
			reasons[i] = PruneKeep
		case options.MaxAge > 0 && now.Sub(c.entry.RefreshedAt) > options.MaxAge:
			reasons[i] = PruneMaxAge
		}
	}

	if options.MaxSize > 0 {
		var remaining int64
		for i, c := range candidates {
			if reasons[i] == "" {
				remaining += c.size
			}
		}

		// Walk from the least recently used end.
		for i := len(candidates) - 1; i >= 0 && remaining > options.MaxSize; i-- {
			if reasons[i] != "" || candidates[i].size == 0 {
				continue
			}
			reasons[i] = PruneMaxSize
			remaining -= candidates[i].size
		}
	}

	result := PruneResult{TotalBefore: total}
	var failures error

	// Oldest first, so an interrupted run has removed the best candidates.
	for i := len(candidates) - 1; i >= 0; i-- {
		if reasons[i] == "" {
			result.Kept++
			continue
		}

		if err := ctx.Err(); err != nil {
			return result, errors.Join(err, failures)
		}

		c := candidates[i]
		item := PruneItem{
			Entry:  c.entry,
			Path:   c.path,
			Size:   c.size,
			Reason: reasons[i],
		}

		if options.DryRun {
			item.Status = PruneWouldRemove
		} else {
			item.Status, item.Err = s.pruneOne(ctx, c.entry)
			if item.Status == PruneFailed {
				failures = errors.Join(
					failures,
					fmt.Errorf("remove workspace %s: %w", c.entry.ID[:12], item.Err),
				)
			}
		}

		result.Items = append(result.Items, item)
	}

	return result, failures
}

func (s *Service) pruneOne(ctx context.Context, planned Entry) (PruneStatus, error) {
	err := s.withEntry(ctx, planned.ID, func(current Entry) error {
		// withEntry rereads the metadata under the lock. If a run refreshed
		// the workspace since it was measured, it is no longer a candidate.
		if !current.RefreshedAt.Equal(planned.RefreshedAt) {
			return errChangedSinceScan
		}
		return s.removeEntry(ctx, current)
	})

	switch {
	case err == nil:
		return PruneRemoved, nil
	case errors.Is(err, ErrInUse):
		return PruneSkippedInUse, nil
	case errors.Is(err, errChangedSinceScan):
		return PruneSkippedChanged, nil
	default:
		return PruneFailed, err
	}
}

// directorySize sums the sizes of regular files under root without following
// symlinks. A missing directory has size zero.
func directorySize(ctx context.Context, root string) (int64, error) {
	var total int64

	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}

		if err := ctx.Err(); err != nil {
			return err
		}

		if entry.Type().IsRegular() {
			info, err := entry.Info()
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			total += info.Size()
		}

		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}

	return total, err
}
