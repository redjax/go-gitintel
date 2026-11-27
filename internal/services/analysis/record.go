package analysis

import (
	"log/slog"
	"time"

	"ingit.dev/redjax/go-gitintel/internal/services/runs"
)

// recordRun finalizes and saves a manifest. An empty dir disables recording,
// and a failure to record only logs a warning.
func recordRun(dir string, started time.Time, manifest runs.Manifest, findings bool, runErr error) {
	if dir == "" {
		return
	}

	manifest.StartedAt = started.UTC()
	manifest.DurationMS = time.Since(started).Milliseconds()

	switch {
	case runErr != nil:
		manifest.Status = runs.StatusError
		manifest.Error = runErr.Error()
	case findings:
		manifest.Status = runs.StatusFindings
	case manifest.Status == "":
		manifest.Status = runs.StatusSuccess
	}

	id, err := runs.New(dir).Write(manifest)
	if err != nil {
		slog.Warn("could not record run", "error", err)
		return
	}

	slog.Info("recorded run", "id", id)
}
