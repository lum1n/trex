package ui

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"trex/internal/rexapi"
)

// Window names follow the program running in them, as tmux's
// automatic-rename does, for windows that keep Rex's default label.

type procInfo struct {
	Script string `json:"script"`
	Argv0  string `json:"argv0"`
	Name   string `json:"name"`
	Cwd    string `json:"cwd"`
}

// label is how the process should be named: the first of script, argv0
// and name, as Rex's docs advise, without a path or a login dash.
func (p procInfo) label() string {
	for _, s := range []string{p.Script, p.Argv0, p.Name} {
		if s = strings.TrimPrefix(filepath.Base(s), "-"); s != "" && s != "." {
			return s
		}
	}
	return ""
}

// pollProcNames asks for the foreground program of each focused pane in
// windows with a default label, in the given session.
func (a *App) pollProcNames(session string, view *rexapi.View) {
	if view == nil {
		return
	}
	for _, w := range view.Windows {
		if w.FocusedBlockID == "" || w.Label != "" && !defaultLabel.MatchString(w.Label) {
			continue
		}
		block := w.FocusedBlockID
		if t, ok := a.procAsked[block]; ok && time.Since(t) < 2*time.Second {
			continue
		}
		a.procAsked[block] = time.Now()
		p := map[string]any{"session_id": session, "block_id": block}
		a.call("com.superlogical.terminal.process", p, func(raw json.RawMessage, err error) {
			if err != nil {
				return
			}
			var r struct {
				Foreground *procInfo `json:"foreground"`
				Child      *procInfo `json:"child"`
			}
			json.Unmarshal(raw, &r)
			name := ""
			if r.Foreground != nil {
				name = r.Foreground.label()
				if r.Foreground.Cwd != "" && a.info(block).cwd != r.Foreground.Cwd {
					a.info(block).cwd = r.Foreground.Cwd
					a.needDraw = true
				}
			} else if r.Child != nil {
				name = r.Child.label()
			}
			if name != "" && a.procNames[block] != name {
				a.procNames[block] = name
				a.needDraw = true
			}
		})
	}
}
