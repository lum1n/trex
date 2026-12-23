package ui

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"trex/internal/rexapi"
)

// C-b e writes the focused pane's screen and scrollback, as plain text, to
// a temp file and opens $EDITOR on it in a floating pane over the window.
// The pane runs a small sh script rather than the user's scratch shell, so
// it never types into whatever the popup is running; the script deletes the
// file when the editor exits, or when the pane is closed under it, and the
// pane closes with it.

const editLabel = "scrollback"

// editScript runs the editor on the file and then deletes it. $1 is TRex's
// $EDITOR, which may hold arguments (code -w), and wins over the one the
// pane's shell startup files set; $2 is the file.
const editScript = `f=$2; trap 'rm -f -- "$f"; exit 1' HUP TERM
e=$1; [ -n "$e" ] || e=${VISUAL:-${EDITOR:-vi}}
$e "$f"; s=$?; rm -f -- "$f"; exit $s`

// editCommand is the command line for the editor pane.
func editCommand(editor, file string) []string {
	return []string{"sh", "-c", editScript, "sh", editor, file}
}

// editScrollback opens the focused pane's text in $EDITOR.
func (a *App) editScrollback() {
	focused := a.focusedBlock()
	if focused == "" {
		return
	}
	// The editor runs on the server's machine and opens a file TRex
	// writes, so the two must share a filesystem.
	if a.api.Server.Socket == "" {
		a.showErrorText("edit-scrollback: needs a server on this machine")
		return
	}
	if popupAnchor(a.activeWindow(), "") == "" {
		a.showErrorText("edit-scrollback" + noAnchor)
		return
	}
	sid := a.sessionID
	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	a.showMessage("reading scrollback…")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		text, err := readText(ctx, a.api, sid, focused)
		var file string
		if err == nil {
			file, err = writeTemp(text)
		}
		a.post(func() {
			if err != nil {
				a.showError("edit-scrollback", err)
				return
			}
			if sid != a.sessionID {
				os.Remove(file)
				return
			}
			a.openEditor(editor, file)
		})
	}()
}

// openEditor starts the editor pane on file and floats it over the window.
func (a *App) openEditor(editor, file string) {
	opts := map[string]any{"command": editCommand(editor, file), "interactive": true}
	if cwd := a.popupCwd(); cwd != "" {
		opts["cwd"] = cwd
	}
	sid := a.sessionID
	a.call("session.new_block", a.sess("flavor", "com.superlogical.terminal.shell", "options", opts, "label", editLabel), func(raw json.RawMessage, err error) {
		if err != nil {
			os.Remove(file)
			a.showError("edit-scrollback", err)
			return
		}
		var r struct {
			BlockID string `json:"block_id"`
		}
		json.Unmarshal(raw, &r)
		if r.BlockID == "" {
			os.Remove(file)
			return
		}
		if sid != a.sessionID {
			// Closing the pane hangs up the script, which removes the file.
			a.call("block.close", map[string]any{"session_id": sid, "block_id": r.BlockID}, nil)
			return
		}
		// If it can't be placed, closing it removes the file, as above.
		a.floatNew(r.BlockID, "edit-scrollback")
	})
}

// formatMax is the most a format or blob_read reply carries.
const formatMax = 983040

// readText fetches a block's screen and scrollback as plain text, one line
// per line the program wrote, with trailing spaces trimmed.
func readText(ctx context.Context, api *rexapi.Client, session, block string) (string, error) {
	var res struct {
		Content string `json:"content"`
		ID      *int64 `json:"id"`
		Total   int    `json:"total"`
	}
	args := map[string]any{"format": "text", "trim": true, "unwrap": true, "max_bytes": formatMax}
	if err := api.Block(ctx, session, block, "com.superlogical.terminal.format", args, &res); err != nil {
		return "", err
	}
	text := res.Content
	for res.ID != nil && (res.Total == 0 || len(text) < res.Total) {
		var part struct {
			Data string `json:"data"`
		}
		args := map[string]any{"id": *res.ID, "offset": len(text), "max_bytes": formatMax}
		if err := api.Block(ctx, session, block, "com.superlogical.terminal.blob_read", args, &part); err != nil {
			return "", err
		}
		if part.Data == "" {
			break
		}
		text += part.Data
	}
	return text, nil
}

// writeTemp writes text to a new temp file that only the user can read.
func writeTemp(text string) (string, error) {
	f, err := os.CreateTemp("", "trex-scrollback-*.txt")
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(text)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", errors.Join(errors.New("write temp file"), err)
	}
	return f.Name(), nil
}
