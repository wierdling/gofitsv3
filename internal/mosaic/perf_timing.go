package mosaic

import (
	"fmt"
	"time"

	"gofitsv3/internal/debuglog"
)

// stageStart returns the start time for a logStage call.
func stageStart() time.Time { return time.Now() }

// logStage writes one wall-time line for a build stage so stage costs can be
// compared between runs. frames is the number of frames the stage processed
// and workers the number of goroutines it used; pass 0 when not applicable.
func logStage(stage string, start time.Time, frames, workers int) {
	debuglog.Log(fmt.Sprintf("timing[%s]: %s frames=%d workers=%d",
		stage, time.Since(start).Round(time.Millisecond), frames, workers))
}
