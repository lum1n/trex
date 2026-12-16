package ui

import (
	"encoding/json"
	"fmt"

	"trex/internal/input"
	"trex/internal/rexapi"
)

// A pane whose program exited stays on screen with "exited N · r rerun ·
// x close". r starts the program again in the same place, as tmux's
// respawn-pane: the command Program Resume chose for the terminal (such as
// `claude --resume ID`), or else a new shell, in the same directory.

const recordsMethod = "com.superlogical.terminal.program_resume_records"

// resumeRecord is the part of a Program Resume record TRex uses. Its
// command can hold a secret, so it is never logged.
type resumeRecord struct {
	Command []string `json:"command"`
	Cwd     string   `json:"cwd"`
	Program string   `json:"program"`
	Chosen  bool     `json:"chosen"`
	Trusted bool     `json:"trusted"`
}

// chosenRecord is the record a restart would resume, from a
// program_resume_records reply, or nil.
func chosenRecord(raw json.RawMessage) *resumeRecord {
	var r struct {
		Records []resumeRecord `json:"records"`
	}
	json.Unmarshal(raw, &r)
	for i := range r.Records {
		if r.Records[i].Chosen && len(r.Records[i].Command) > 0 {
			return &r.Records[i]
		}
	}
	return nil
}

// exitHint is what an exited pane shows.
func exitHint(code int) string {
	return fmt.Sprintf("exited %d · r rerun · x close", code)
}

// exitedCode is the exit code of the block's program, if it has exited.
func (a *App) exitedCode(block string) (int, bool) {
	p := a.panes[block]
	if p == nil {
		return 0, false
	}
	ready, exited, _ := p.Status()
	if !ready || exited == nil {
		return 0, false
	}
	return *exited, true
}

// snapshotResume keeps the record a restart would resume as the block's
// program exits. Rex keeps a record only about 2 seconds after its
// process exits, so it is read now, for r to use later.
func (a *App) snapshotResume(block string) {
	a.call(recordsMethod, a.sess("block_id", block), func(raw json.RawMessage, err error) {
		if err != nil {
			return
		}
		bi := a.info(block)
		bi.resume = chosenRecord(raw)
		bi.resumeRead = true
	})
}

// exitKey runs r and x on an exited focused pane, and reports whether k
// was one of them.
func (a *App) exitKey(k input.Key) bool {
	focused := a.focusedBlock()
	if k.Mods&^input.Shift != 0 || focused == "" {
		return false
	}
	if _, ok := a.exitedCode(focused); !ok {
		return false
	}
	switch k.Text {
	case "r":
		a.run("pane.respawn", nil, k)
	case "x":
		// The hint already named the key; a dead pane needs no question.
		a.run("pane.close", json.RawMessage(`{"confirm":false}`), k)
	default:
		return false
	}
	return true
}

// respawnPane starts the block's program again in its place. A pane whose
// program still runs is only replaced with kill, as respawn-pane -k.
func (a *App) respawnPane(block string, kill bool) {
	if block == "" || a.panes[block] == nil {
		return
	}
	_, exited := a.exitedCode(block)
	if !exited && !kill {
		a.showErrorText("respawn-pane: pane still running (-k kills it)")
		return
	}
	if bi := a.blocks[block]; exited && bi != nil && bi.resumeRead {
		a.respawnWith(block, bi.resume)
		return
	}
	a.call(recordsMethod, a.sess("block_id", block), func(raw json.RawMessage, err error) {
		var rec *resumeRecord
		if err == nil {
			rec = chosenRecord(raw)
		}
		a.respawnWith(block, rec)
	})
}

// respawnWith replaces block with a new terminal that runs rec's command,
// or a shell when rec is nil. A record Rex doesn't trust runs only after
// the user says yes, as Rex itself asks before resuming one.
func (a *App) respawnWith(block string, rec *resumeRecord) {
	opts := respawnOptions(rec, a.paneCwd(block))
	if rec != nil && !rec.Trusted {
		a.confirm(fmt.Sprintf("rerun %s (not trusted)? (y/n)", rec.Program), func() { a.replaceBlock(block, opts) })
		return
	}
	a.replaceBlock(block, opts)
}

// respawnOptions are the new terminal's options: the record's command and
// directory, or a shell in cwd.
func respawnOptions(rec *resumeRecord, cwd string) map[string]any {
	opts := map[string]any{}
	if rec != nil {
		opts["command"] = rec.Command
		if rec.Cwd != "" {
			cwd = rec.Cwd
		}
	}
	if cwd != "" {
		opts["cwd"] = cwd
	}
	return opts
}

// replaceBlock puts a new terminal with opts where old is, keeping its
// label, focus and zoom. Rex has no respawn, so the new block splits off
// old and old closes, which gives its whole space back to the new one.
func (a *App) replaceBlock(old string, opts map[string]any) {
	var win *rexapi.Window
	for i := range a.view.Windows {
		if a.view.Windows[i].Block(old) != nil {
			win = &a.view.Windows[i]
		}
	}
	if win == nil || a.respawning[old] {
		// Already being replaced, such as when r repeats before Rex
		// answers: a second split would leave an extra shell.
		return
	}
	if a.respawning == nil {
		a.respawning = map[string]bool{}
	}
	a.respawning[old] = true
	block := map[string]any{"flavor": "com.superlogical.terminal.shell", "options": opts}
	if b := win.Block(old); b.Label != "" {
		block["label"] = b.Label
	}
	focus := win.FocusedBlockID == old
	zoomed := win.ZoomedBlockID == old || win.TiledZoomedBlockID == old
	p := a.sess("anchor_id", old, "direction", "horizontal", "side", "after",
		"layout", map[string]any{"block": block}, "focus", focus && win.WindowID == a.view.ActiveWindowID)
	a.call("session.new_split", p, func(raw json.RawMessage, err error) {
		if err != nil {
			delete(a.respawning, old)
			a.showError("respawn-pane", err)
			return
		}
		var r struct {
			BlockIDs []string `json:"block_ids"`
		}
		json.Unmarshal(raw, &r)
		if len(r.BlockIDs) != 1 {
			delete(a.respawning, old)
			return
		}
		a.call("block.close", a.sess("block_id", old), nil)
		if zoomed && focus {
			a.call("session.zoom_block", a.sess("block_id", r.BlockIDs[0], "zoom", true), nil)
		}
	})
}

// paneCwd is the block's last known directory, if it runs on the server's
// own host, where the path means the same thing to a new shell.
func (a *App) paneCwd(block string) string {
	bi := a.blocks[block]
	if bi == nil || a.hostID == "" {
		return ""
	}
	for _, w := range a.view.Windows {
		if b := w.Block(block); b != nil {
			if b.HostID != a.hostID {
				return ""
			}
			return bi.cwd
		}
	}
	return ""
}
