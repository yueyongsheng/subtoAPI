package conversation

import (
	"errors"
	"math"
	"os"
	"path/filepath"
)

const (
	diskPausePercent = 80
	diskResumeBelow  = 78
	diskPauseMarker  = ".conversation-history-disk-paused"
)

// diskGuard is owned by refreshMu. It is independent of the current policy:
// an unavailable sample or a metadata outage must not clear a previous pause.
type diskGuard struct {
	paused bool
	marker string
}

// Only an explicitly configured data directory is used for persistence. Never
// create a file at the filesystem root used for fallback capacity measurements.
func newDiskGuard(root string) diskGuard {
	if root == "" || filepath.Dir(filepath.Clean(root)) == filepath.Clean(root) {
		return diskGuard{}
	}
	return diskGuard{marker: filepath.Join(root, diskPauseMarker)}
}

func (g *diskGuard) sample(used float64, err error) (float64, string) {
	if err != nil || math.IsNaN(used) || used < 0 || used > 100 {
		return 0, "disk_unknown"
	}
	if used >= diskPausePercent {
		g.paused = true
	}
	if g.marker != "" && g.syncMarker(used) != nil {
		return used, "disk_unknown"
	}
	if used < diskResumeBelow {
		g.paused = false
	}
	if g.paused {
		return used, "disk"
	}
	return used, ""
}

// A zero-byte marker on the persistent data mount carries the high-water
// state across restarts. No conversation data or settings are stored here.
func (g *diskGuard) syncMarker(used float64) error {
	info, err := os.Lstat(g.marker)
	switch {
	case err == nil:
		if !info.Mode().IsRegular() || info.Size() != 0 {
			return errUnavailable
		}
		g.paused = true
		if used < diskResumeBelow {
			return os.Remove(g.marker)
		}
	case errors.Is(err, os.ErrNotExist):
		if g.paused && used >= diskResumeBelow {
			f, err := os.OpenFile(g.marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if err != nil {
				return err
			}
			return f.Close()
		}
	default:
		return err
	}
	return nil
}
