// Package features holds the application's feature flags: switches that hide
// unfinished capabilities without removing their code. A flag's state is its
// compiled default, overridden by a stored preference, overridden in turn by
// the GOFITS_FEATURES environment variable. Flags are resolved once at
// startup by Init; callers read them with Enabled.
package features

import (
	"log"
	"os"
	"strings"
	"sync"
)

// Flag names one feature flag. The name is also its spelling in
// GOFITS_FEATURES and, prefixed with PrefPrefix, its preference key.
type Flag string

// StarTools gates the Compose star tools: Gentler Star Stretch, White Stars,
// the stretch preview, Create Star Map, Pick Missed Stars and the star
// treatment diagnostics. When off, star settings saved in a project are kept
// but not applied.
const StarTools Flag = "star-tools"

// defaults is the registry: every flag and its compiled default. Flip a
// value here and rebuild to change what ships.
var defaults = map[Flag]bool{
	StarTools: false,
}

const (
	// EnvVar lists overrides as comma-separated flag names; a leading "-"
	// turns a flag off, for example "star-tools" or "-star-tools".
	EnvVar = "GOFITS_FEATURES"
	// PrefPrefix precedes a flag name in the preference store. The value is
	// "on" or "off"; anything else leaves the default in place.
	PrefPrefix = "feature."
)

// Preferences is the part of the preference store Init reads;
// fyne.Preferences satisfies it.
type Preferences interface {
	String(key string) string
}

var (
	mu        sync.RWMutex
	overrides = map[Flag]bool{}
)

// Init resolves every flag from prefs (nil is allowed) and the environment,
// replacing earlier overrides. Call it once at startup, before any UI is
// built.
func Init(prefs Preferences) {
	resolved := map[Flag]bool{}
	if prefs != nil {
		for f := range defaults {
			if on, ok := parseSwitch(prefs.String(PrefPrefix + string(f))); ok {
				resolved[f] = on
			}
		}
	}
	env, unknown := parseEnv(os.Getenv(EnvVar))
	for f, on := range env {
		resolved[f] = on
	}
	for _, name := range unknown {
		log.Printf("features: ignoring unknown flag %q in %s", name, EnvVar)
	}
	mu.Lock()
	overrides = resolved
	mu.Unlock()
}

// Enabled reports whether f is on. An unregistered flag is off.
func Enabled(f Flag) bool {
	mu.RLock()
	defer mu.RUnlock()
	if on, ok := overrides[f]; ok {
		return on
	}
	return defaults[f]
}

// Override forces f on or off and returns a function that restores the
// previous state. It exists for tests: t.Cleanup(features.Override(f, true)).
func Override(f Flag, on bool) (restore func()) {
	mu.Lock()
	prev, had := overrides[f]
	overrides[f] = on
	mu.Unlock()
	return func() {
		mu.Lock()
		defer mu.Unlock()
		if had {
			overrides[f] = prev
		} else {
			delete(overrides, f)
		}
	}
}

// parseSwitch reads a stored preference value.
func parseSwitch(s string) (on, ok bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "on", "true", "1":
		return true, true
	case "off", "false", "0":
		return false, true
	}
	return false, false
}

// parseEnv reads the GOFITS_FEATURES syntax, returning the overrides for
// registered flags and the names it did not recognize.
func parseEnv(s string) (set map[Flag]bool, unknown []string) {
	set = map[Flag]bool{}
	for _, item := range strings.Split(s, ",") {
		name := strings.ToLower(strings.TrimSpace(item))
		if name == "" {
			continue
		}
		on := true
		if rest, found := strings.CutPrefix(name, "-"); found {
			name, on = rest, false
		}
		f := Flag(name)
		if _, registered := defaults[f]; !registered {
			unknown = append(unknown, name)
			continue
		}
		set[f] = on
	}
	return set, unknown
}
