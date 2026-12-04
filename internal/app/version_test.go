// Added by the bondarev/fast-note-sync-service fork.

package app

import "testing"

func TestIsForkBuild(t *testing.T) {
	saved := Version
	defer func() { Version = saved }()
	for v, want := range map[string]bool{
		"3.6.1":             false,
		"3.6.1-bondarev.2":  true,
		"3.6.2-bondarev.10": true,
		"3.6.1-alpha.1":     false,
	} {
		Version = v
		if got := IsForkBuild(); got != want {
			t.Errorf("IsForkBuild() with Version %q = %v, want %v", v, got, want)
		}
	}
}
