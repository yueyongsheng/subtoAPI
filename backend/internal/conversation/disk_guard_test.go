package conversation

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDiskGuardThresholds(t *testing.T) {
	for _, root := range []string{"", t.TempDir()} {
		g := newDiskGuard(root)
		for _, tc := range []struct {
			used float64
			want string
		}{
			{69.99, ""}, {70, ""}, {78, ""}, {79.9999, ""}, {80, "disk"}, {85, "disk"},
			{90, "disk"}, {100, "disk"}, {79.9999, "disk"}, {78, "disk"},
			{77.9999, ""}, {79.9999, ""}, {80, "disk"}, {77, ""},
		} {
			used, got := g.sample(tc.used, nil)
			require.Equal(t, tc.used, used)
			require.Equal(t, tc.want, got, "usage %g", tc.used)
		}
	}
}

func TestDiskGuardRestartAndInvalidReadings(t *testing.T) {
	dir := t.TempDir()
	g := newDiskGuard(dir)
	_, reason := g.sample(80, nil)
	require.Equal(t, "disk", reason)
	info, err := os.Stat(g.marker)
	require.NoError(t, err)
	require.Zero(t, info.Size())
	g = newDiskGuard(dir)
	_, reason = g.sample(79, nil)
	require.Equal(t, "disk", reason)
	for _, invalid := range []float64{math.NaN(), math.Inf(-1), math.Inf(1), -0.1, 101} {
		used, reason := g.sample(invalid, nil)
		require.Zero(t, used)
		require.Equal(t, "disk_unknown", reason)
	}
	_, reason = g.sample(0, errors.New("unavailable"))
	require.Equal(t, "disk_unknown", reason)
	_, reason = g.sample(78, nil)
	require.Equal(t, "disk", reason)
	_, reason = g.sample(77.99, nil)
	require.Empty(t, reason)
	require.NoFileExists(t, g.marker)
	g = newDiskGuard(dir)
	_, reason = g.sample(79, nil)
	require.Empty(t, reason)
}

func TestDiskGuardRejectsUnexpectedMarker(t *testing.T) {
	dir := t.TempDir()
	g := newDiskGuard(dir)
	require.NoError(t, os.WriteFile(g.marker, []byte("unrelated"), 0600))
	for _, v := range []float64{70, 80, 79, 77} {
		_, reason := g.sample(v, nil)
		require.Equal(t, "disk_unknown", reason)
	}
	data, err := os.ReadFile(g.marker)
	require.NoError(t, err)
	require.Equal(t, "unrelated", string(data))
	require.Empty(t, newDiskGuard(filepath.VolumeName(dir)+string(filepath.Separator)).marker)
}
