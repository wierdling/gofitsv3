package ui

import (
	"os"
	"strings"
	"testing"

	fynetest "fyne.io/fyne/v2/test"

	"gofitsv3/internal/features"
	"gofitsv3/internal/models"
)

// TestMain turns the star tools on for the package's tests so the flagged-off
// code stays exercised. Tests of the off state override it themselves.
func TestMain(m *testing.M) {
	features.Override(features.StarTools, true)
	os.Exit(m.Run())
}

func composeMenuLabels(t *testing.T) []string {
	t.Helper()
	app := fynetest.NewApp()
	t.Cleanup(app.Quit)
	_, menus := newComposeWorkspace(app, fynetest.NewWindow(nil))
	var labels []string
	for _, menu := range menus {
		for _, item := range menu.Items {
			labels = append(labels, item.Label)
		}
	}
	return labels
}

func starMenuLabels(labels []string) []string {
	var star []string
	for _, label := range labels {
		if strings.Contains(label, "Star") {
			star = append(star, label)
		}
	}
	return star
}

func TestComposeMenusHideStarToolsWhenFlagOff(t *testing.T) {
	t.Cleanup(features.Override(features.StarTools, false))

	if got := starMenuLabels(composeMenuLabels(t)); len(got) != 0 {
		t.Errorf("star menu items with flag off = %q, want none", got)
	}
}

func TestComposeMenusShowStarToolsWhenFlagOn(t *testing.T) {
	t.Cleanup(features.Override(features.StarTools, true))

	got := strings.Join(starMenuLabels(composeMenuLabels(t)), "|")
	want := "Gentler Star Stretch...|White Stars...|Gentler Star Stretch Preview...|Create Star Map|Pick Missed Stars"
	if got != want {
		t.Errorf("star menu items with flag on = %q, want %q", got, want)
	}
}

func TestComposeStarTreatmentsSyncIgnoresSettingWhenFlagOff(t *testing.T) {
	t.Cleanup(features.Override(features.StarTools, false))
	win := fynetest.NewWindow(nil)
	defer win.Close()
	img, model := starTreatmentTestImage(t)
	img.StarTreatment = model
	c := newComposeStarTreatments(win, func() bool { return false })

	c.sync([]*models.LoadedImage{nil, img, nil}, false)

	if img.StarTreatment != nil {
		t.Error("StarTreatment still attached with flag off, want nil")
	}
	if want := (models.StarStretchState{Enabled: true, Strength: .5}); img.StarStretch != want {
		t.Errorf("StarStretch = %+v, want the saved setting %+v kept for re-save", img.StarStretch, want)
	}
	if len(c.entries) != 0 {
		t.Errorf("entries = %d, want no model preparation started with flag off", len(c.entries))
	}
}

func TestComposeWhiteningIgnoredWhenFlagOff(t *testing.T) {
	ws := &composeWorkspace{imgs: []*models.LoadedImage{{Path: "b.fits"}, {Path: "g.fits"}, {Path: "r.fits"}}}
	ws.starWhitening = models.StarWhiteningState{Enabled: true, ReferenceBlinkID: models.ComposeChannel2BlinkID}

	if ws.whiteningReference() == nil {
		t.Fatal("whiteningReference = nil with flag on; the fixture does not select a reference")
	}

	t.Cleanup(features.Override(features.StarTools, false))
	if ref := ws.whiteningReference(); ref != nil {
		t.Errorf("whiteningReference = %v with flag off, want nil", ref)
	}
	if !ws.starWhitening.Enabled {
		t.Error("starWhitening.Enabled cleared with flag off, want the saved setting kept for re-save")
	}
}
