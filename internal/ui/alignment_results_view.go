package ui

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/widget"

	"gofitsv3/internal/mosaic"
)

// alignmentResultsModel is the UI-free state of the Star Alignment Results
// window: which rows go on which tab, and which rows are checked for Apply.
type alignmentResultsModel struct {
	rows     []alignmentResultRow
	names    []string
	verdicts []alignmentVerdict
	checked  []bool
	// failed, review and ok list row indices per tab; ok is sorted worst
	// RMS first.
	failed, review, ok []int
}

func newAlignmentResultsModel(rows []alignmentResultRow, names []string) *alignmentResultsModel {
	results := make([]mosaic.StarAlignmentResult, len(rows))
	for i, r := range rows {
		results[i] = r.result
	}
	m := &alignmentResultsModel{
		rows:     rows,
		names:    names,
		verdicts: classifyAlignmentResults(results),
		checked:  make([]bool, len(rows)),
	}
	for i, v := range m.verdicts {
		switch v.Status {
		case alignmentFailed:
			m.failed = append(m.failed, i)
		case alignmentReview:
			m.review = append(m.review, i)
		default:
			if !rows[i].result.Applied {
				continue // nothing to apply or report (for example a reference)
			}
			m.ok = append(m.ok, i)
			m.checked[i] = true
		}
	}
	sort.SliceStable(m.ok, func(a, b int) bool { return rows[m.ok[a]].result.RMS > rows[m.ok[b]].result.RMS })
	return m
}

// initialTab is the tab the window opens on: Failed when anything failed,
// else Needs review when anything needs review, else Succeeded.
func (m *alignmentResultsModel) initialTab() alignmentStatus {
	switch {
	case len(m.failed) > 0:
		return alignmentFailed
	case len(m.review) > 0:
		return alignmentReview
	}
	return alignmentOK
}

func (m *alignmentResultsModel) tabRows(s alignmentStatus) []int {
	switch s {
	case alignmentFailed:
		return m.failed
	case alignmentReview:
		return m.review
	}
	return m.ok
}

// setAll checks or clears every applicable row on tab s.
func (m *alignmentResultsModel) setAll(s alignmentStatus, on bool) {
	for _, i := range m.tabRows(s) {
		if m.rows[i].result.Applied {
			m.checked[i] = on
		}
	}
}

// alignmentRowSummary is the one-line summary of a row's fit.
func alignmentRowSummary(r mosaic.StarAlignmentResult) string {
	if !r.Applied {
		return r.Error
	}
	text := fmt.Sprintf("stars %d  RMS %.3f", r.MatchedStars, r.RMS)
	if r.GroupMatchedStars > 0 {
		text = fmt.Sprintf("exposure stars %d  RMS %.3f  (detector %d)", r.GroupMatchedStars, r.GroupRMS, r.MatchedStars)
	}
	if r.HasCenterShift {
		text += fmt.Sprintf("  shift (%.2f, %.2f)", r.CenterShiftX, r.CenterShiftY)
	}
	text += fmt.Sprintf("  rot %.4f°", alignmentRotationDeg(r))
	if r.AlignedVia != "" {
		text += "  [" + r.AlignedVia + "]"
	}
	return text + alignmentGroupSuffix(r)
}

func alignmentTabTitle(s alignmentStatus, n int) string {
	switch s {
	case alignmentFailed:
		return fmt.Sprintf("Failed (%d)", n)
	case alignmentReview:
		return fmt.Sprintf("Needs review (%d)", n)
	}
	return fmt.Sprintf("Succeeded (%d)", n)
}

// alignmentResultsUI is the open results window; the review window uses it
// to set checks.
type alignmentResultsUI struct {
	model    *alignmentResultsModel
	lists    map[alignmentStatus]*widget.List
	snapshot alignmentInputSnapshot
	// ref is the input whose pixel grid the corrections are expressed in.
	ref    mosaic.Input
	hasRef bool
}

// setChecked sets row i's Apply check and redraws the lists.
func (u *alignmentResultsUI) setChecked(i int, on bool) {
	if !u.model.rows[i].result.Applied {
		return
	}
	u.model.checked[i] = on
	for _, l := range u.lists {
		l.Refresh()
	}
}

// newAlignmentResultList builds the virtualized row list of one tab.
func (u *alignmentResultsUI) newList(s alignmentStatus, win fyne.Window) *widget.List {
	m := u.model
	idx := m.tabRows(s)
	list := widget.NewList(
		func() int { return len(idx) },
		func() fyne.CanvasObject {
			check := widget.NewCheck("", nil)
			name := widget.NewLabel("")
			name.TextStyle = fyne.TextStyle{Bold: true}
			name.Truncation = fyne.TextTruncateEllipsis
			summary := widget.NewLabel("")
			summary.Truncation = fyne.TextTruncateEllipsis
			reasons := widget.NewLabel("")
			reasons.Importance = widget.WarningImportance
			reasons.Truncation = fyne.TextTruncateEllipsis
			return container.NewBorder(nil, nil, check, nil, container.NewGridWithColumns(3, name, summary, reasons))
		},
		func(id widget.ListItemID, o fyne.CanvasObject) {
			i := idx[id]
			row := o.(*fyne.Container)
			grid := row.Objects[0].(*fyne.Container)
			check := row.Objects[1].(*widget.Check)
			check.OnChanged = nil
			check.SetChecked(m.checked[i])
			if m.rows[i].result.Applied {
				check.Enable()
				check.OnChanged = func(on bool) { m.checked[i] = on }
			} else {
				check.Disable()
			}
			grid.Objects[0].(*widget.Label).SetText(m.names[i])
			grid.Objects[1].(*widget.Label).SetText(alignmentRowSummary(m.rows[i].result))
			reasons := m.verdicts[i].Reasons
			if s == alignmentFailed {
				reasons = nil // the error is the summary
			}
			grid.Objects[2].(*widget.Label).SetText(strings.Join(reasons, "; "))
		},
	)
	list.OnSelected = func(id widget.ListItemID) {
		list.UnselectAll()
		if i := idx[id]; m.rows[i].result.Applied {
			showAlignmentDiagnosticsDialog(win, m.rows[i], m.names[i])
		}
	}
	return list
}

// showAlignmentResults shows the Star Alignment Results window: Failed,
// Needs review and Succeeded tabs, plus a Roman coverage tab when exposures
// are incomplete. Call on the UI thread.
func (ws *mosaicWorkspace) showAlignmentResults(win fyne.Window, rows []alignmentResultRow, snapshot alignmentInputSnapshot, coverageLines []string) {
	names := make([]string, len(rows))
	for i, r := range rows {
		if r.stateIdx >= 0 && r.stateIdx < len(snapshot.inputs) {
			names[i] = mosaic.InputLabel(snapshot.inputs[r.stateIdx])
		}
	}
	m := newAlignmentResultsModel(rows, names)
	u := &alignmentResultsUI{model: m, lists: map[alignmentStatus]*widget.List{}, snapshot: snapshot}
	u.ref, u.hasRef = alignmentReference(rows, snapshot)

	tabs := container.NewAppTabs()
	tabFor := map[alignmentStatus]*container.TabItem{}
	for _, s := range []alignmentStatus{alignmentFailed, alignmentReview, alignmentOK} {
		list := u.newList(s, win)
		u.lists[s] = list
		var body fyne.CanvasObject = list
		if s != alignmentFailed {
			status := s
			all := widget.NewButton("Select all", func() { m.setAll(status, true); list.Refresh() })
			none := widget.NewButton("Select none", func() { m.setAll(status, false); list.Refresh() })
			bar := container.NewHBox(all, none)
			if s == alignmentReview && len(m.review) > 0 && u.hasRef {
				bar.Add(widget.NewButton("Review…", func() { ws.showAlignmentReviewWindow(u) }))
			}
			body = container.NewBorder(bar, nil, nil, nil, list)
		}
		tabFor[s] = container.NewTabItem(alignmentTabTitle(s, len(m.tabRows(s))), body)
		tabs.Append(tabFor[s])
	}
	if msg := romanCoverageMessage(coverageLines); msg != "" {
		label := widget.NewLabel(msg)
		label.Wrapping = fyne.TextWrapWord
		tabs.Append(container.NewTabItem(fmt.Sprintf("Coverage (%d)", len(coverageLines)), container.NewVScroll(label)))
	}
	tabs.Select(tabFor[m.initialTab()])

	var d dialog.Dialog
	exportBtn := widget.NewButton("Export CSV...", func() { ws.exportAlignmentCSV(win, rows) })
	applyBtn := widget.NewButton("Apply checked", func() {
		saveErr := ws.applyAlignmentRowsAndSave(rows, func(i int) bool { return m.checked[i] }, mosaic.MergeSaveAlignmentSidecar)
		d.Hide()
		ws.rebuildOffsetControls()
		ws.updateStatus()
		go ws.buildDrizzlePreview()
		if saveErr != nil {
			dialog.ShowError(saveErr, win)
		}
	})
	d = dialog.NewCustom("Star Alignment Results", "Dismiss", container.NewBorder(nil, container.NewGridWithColumns(2, exportBtn, applyBtn), nil, nil, tabs), win)
	size := win.Canvas().Size()
	d.Resize(fyne.NewSize(float32(math.Min(1100, float64(size.Width)*0.95)), float32(math.Min(700, float64(size.Height)*0.9))))
	d.Show()
}

// exportAlignmentCSV asks for a file and writes the results CSV to it.
func (ws *mosaicWorkspace) exportAlignmentCSV(win fyne.Window, rows []alignmentResultRow) {
	save := dialog.NewFileSave(func(uc fyne.URIWriteCloser, saveErr error) {
		if saveErr != nil || uc == nil {
			return
		}
		path := uc.URI().Path()
		_ = uc.Close()
		if filepath.Ext(path) == "" {
			path += ".csv"
		}
		file, createErr := os.Create(path)
		if createErr != nil {
			dialog.ShowError(createErr, win)
			return
		}
		writeErr := writeAlignmentCSV(file, rows, ws.state.inputs)
		closeErr := file.Close()
		if writeErr != nil {
			dialog.ShowError(writeErr, win)
			return
		}
		if closeErr != nil {
			dialog.ShowError(closeErr, win)
			return
		}
		dialog.ShowInformation("Exported", "Alignment CSV exported successfully.", win)
	}, win)
	name := "alignment_results.csv"
	if ws.activeFilter != "" {
		name = ws.activeFilter + "_alignment_results.csv"
	}
	save.SetFileName(name)
	save.SetFilter(storage.NewExtensionFileFilter([]string{".csv"}))
	save.Show()
}
