package ui

import (
	"fmt"
	"os"
	"time"
	"trex/internal/pane"
)

var logFile *os.File

func init() {
	if p := os.Getenv("TREX_LOG"); p != "" {
		logFile, _ = os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		pane.Logf = logf
	}
}

// logf writes to $TREX_LOG when it is set.
func logf(format string, args ...any) {
	if logFile == nil {
		return
	}
	fmt.Fprintf(logFile, time.Now().Format("15:04:05.000 ")+format+"\n", args...)
}
