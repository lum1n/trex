package rexapi

// View is the result of session.view.
type View struct {
	Revision       int64    `json:"revision"`
	SessionID      string   `json:"session_id"`
	Label          string   `json:"label"`
	ActiveWindowID string   `json:"active_window_id"`
	Windows        []Window `json:"windows"`
}

// Window is one window in a View.
type Window struct {
	WindowID           string  `json:"window_id"`
	Label              string  `json:"label"`
	FocusedBlockID     string  `json:"focused_block_id"`
	ZoomedBlockID      string  `json:"zoomed_block_id"`
	TiledZoomedBlockID string  `json:"tiled_zoomed_block_id"`
	Layers             []Layer `json:"layers"`
}

// Layer is a tiled or floating layer.
type Layer struct {
	LayerID string     `json:"layer_id"`
	Kind    string     `json:"kind"`
	Bounds  [4]float64 `json:"bounds"`
	State   string     `json:"state"`
	Layout  *Node      `json:"layout"`
	Blocks  []Block    `json:"blocks"`
}

// Node is a layout node: a block or a split.
type Node struct {
	Rect    [4]float64 `json:"rect"`
	BlockID string     `json:"block_id"`
	Split   *Split     `json:"split"`
}

// Split divides a node in two.
type Split struct {
	SplitID   string  `json:"split_id"`
	Direction string  `json:"direction"`
	Ratio     float64 `json:"ratio"`
	Before    *Node   `json:"before"`
	After     *Node   `json:"after"`
}

// Block is a block in a layer.
type Block struct {
	BlockID     string `json:"block_id"`
	Label       string `json:"label"`
	CreatorName string `json:"creator_name"`
	Flavor      string `json:"flavor"`
	HostID      string `json:"host_id"`
	Owner       string `json:"owner"`
}

// SessionInfo is one entry of session.list.
type SessionInfo struct {
	SessionID string `json:"session_id"`
	Label     string `json:"label"`
}

// Window finds a window by ID.
func (v *View) Window(id string) *Window {
	for i := range v.Windows {
		if v.Windows[i].WindowID == id {
			return &v.Windows[i]
		}
	}
	return nil
}

// ActiveWindow returns the active window, or nil.
func (v *View) ActiveWindow() *Window {
	if v == nil {
		return nil
	}
	return v.Window(v.ActiveWindowID)
}

// Block finds a block in the window by ID.
func (w *Window) Block(id string) *Block {
	for li := range w.Layers {
		for bi := range w.Layers[li].Blocks {
			if w.Layers[li].Blocks[bi].BlockID == id {
				return &w.Layers[li].Blocks[bi]
			}
		}
	}
	return nil
}

// BlockIDs lists every block in the view.
func (v *View) BlockIDs() []string {
	var ids []string
	for _, w := range v.Windows {
		for _, l := range w.Layers {
			for _, b := range l.Blocks {
				ids = append(ids, b.BlockID)
			}
		}
	}
	return ids
}

// Leaves calls fn for each block node under n.
func (n *Node) Leaves(fn func(*Node)) {
	if n == nil {
		return
	}
	if n.Split != nil {
		n.Split.Before.Leaves(fn)
		n.Split.After.Leaves(fn)
		return
	}
	if n.BlockID != "" {
		fn(n)
	}
}

// ShellFlavor is the flavor of a terminal block running a shell or a command.
const ShellFlavor = "com.superlogical.terminal.shell"

// ShellLayout is the layout for one new shell block.
func ShellLayout() map[string]any {
	return ShellLayoutAt("")
}

// ShellLayoutAt is the layout for one new shell block that starts in cwd,
// or in the home directory when cwd is empty.
func ShellLayoutAt(cwd string) map[string]any {
	block := map[string]any{"flavor": ShellFlavor}
	if cwd != "" {
		block["options"] = map[string]any{"cwd": cwd}
	}
	return map[string]any{"block": block}
}
