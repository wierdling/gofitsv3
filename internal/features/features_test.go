package features

import (
	"reflect"
	"testing"
)

type fakePrefs map[string]string

func (p fakePrefs) String(key string) string { return p[key] }

// withFlag registers a scratch flag for one test so the tests do not depend
// on the shipped defaults.
func withFlag(t *testing.T, f Flag, def bool) {
	t.Helper()
	mu.Lock()
	defaults[f] = def
	mu.Unlock()
	t.Cleanup(func() {
		mu.Lock()
		delete(defaults, f)
		overrides = map[Flag]bool{}
		mu.Unlock()
	})
}

func TestEnabledUsesCompiledDefault(t *testing.T) {
	withFlag(t, "on-by-default", true)
	withFlag(t, "off-by-default", false)
	t.Setenv(EnvVar, "")
	Init(nil)

	if !Enabled("on-by-default") {
		t.Error("on-by-default = off, want on")
	}
	if Enabled("off-by-default") {
		t.Error("off-by-default = on, want off")
	}
	if Enabled("never-registered") {
		t.Error("unregistered flag = on, want off")
	}
}

func TestInitPreferenceOverridesDefault(t *testing.T) {
	withFlag(t, "a", false)
	withFlag(t, "b", true)
	withFlag(t, "c", true)
	t.Setenv(EnvVar, "")
	Init(fakePrefs{
		PrefPrefix + "a": "on",
		PrefPrefix + "b": "off",
		PrefPrefix + "c": "maybe", // unreadable: default stays
	})

	if !Enabled("a") {
		t.Error("a = off, want on from preference")
	}
	if Enabled("b") {
		t.Error("b = on, want off from preference")
	}
	if !Enabled("c") {
		t.Error("c = off, want default on for an unreadable preference")
	}
}

func TestInitEnvironmentOverridesPreference(t *testing.T) {
	withFlag(t, "a", false)
	withFlag(t, "b", true)
	t.Setenv(EnvVar, " A , -b ,unknown")
	Init(fakePrefs{PrefPrefix + "a": "off", PrefPrefix + "b": "on"})

	if !Enabled("a") {
		t.Error("a = off, want on from environment")
	}
	if Enabled("b") {
		t.Error("b = on, want off from environment")
	}
}

func TestInitReplacesEarlierOverrides(t *testing.T) {
	withFlag(t, "a", false)
	t.Setenv(EnvVar, "a")
	Init(nil)
	t.Setenv(EnvVar, "")
	Init(nil)

	if Enabled("a") {
		t.Error("a = on after re-Init without the override, want default off")
	}
}

func TestOverrideRestoresPreviousState(t *testing.T) {
	withFlag(t, "a", false)

	restoreOuter := Override("a", true)
	restoreInner := Override("a", false)
	if Enabled("a") {
		t.Error("a = on under inner override, want off")
	}
	restoreInner()
	if !Enabled("a") {
		t.Error("a = off after inner restore, want outer override on")
	}
	restoreOuter()
	if Enabled("a") {
		t.Error("a = on after outer restore, want default off")
	}
}

func TestParseEnvReportsUnknownNames(t *testing.T) {
	withFlag(t, "a", false)

	set, unknown := parseEnv("a,,-typo, other ")
	if want := map[Flag]bool{"a": true}; !reflect.DeepEqual(set, want) {
		t.Errorf("set = %v, want %v", set, want)
	}
	if want := []string{"typo", "other"}; !reflect.DeepEqual(unknown, want) {
		t.Errorf("unknown = %v, want %v", unknown, want)
	}
}
