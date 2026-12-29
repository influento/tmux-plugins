package attention

// View is a layout of the panel's rows.
type View string

const (
	// TreeView lists each session's windows: agent windows first, then
	// the others, dim. The panel opens in it.
	TreeView View = "tree"
	// StateView lists only agents, grouped by their flag.
	StateView View = "state"
)

// Views are the panel's views in the order Tab steps through them.
var Views = []View{TreeView, StateView}

// AgentMark is how the panel shows which agent runs in a window: a glyph in
// the agent's colour.
type AgentMark struct {
	Glyph  string
	Colour string // #rrggbb
}

// defaultGlyph marks an agent that has no mark of its own.
const defaultGlyph = "◆"

// Panel is what the panel's rows depend on besides the panes.
type Panel struct {
	View      View
	Words     []string // the search query's words
	Current   string   // the client's session: its line marked ▾, the others ▸
	Width     int      // the columns of a row
	Col       Colours
	Marks     map[string]AgentMark // by agent name or command
	Detached  []DetachedBox        // boxes whose agent has exited, with processes left
	Schedules []PanelSchedule      // prompts that wait for their time
	Now       int64                // when the schedules were read, unix seconds
	modelW    int                  // the model column's width, 0 for no column
	Home      string               // the user's home folder, "" when unknown: paths stay whole
}

// RenderPickRows lays out the panel from List's rows (best first) and the
// sessions in tmux's order.
func RenderPickRows(rows []Row, sessions []string, p Panel) []PickRow {
	p.modelW = modelWidth(rows, p)
	if p.View == StateView {
		return renderState(rows, p)
	}
	return renderTree(rows, sessions, p)
}

// NextPickChange is when, in unix seconds, what the panel shows of rows and
// p, read at p.Now, changes with no event to tell; 0 for never.
func NextPickChange(rows []Row, p Panel) int64 {
	next, changes := NextChange(rows, p.Now)
	take := func(t int64) {
		if t > p.Now && (!changes || t < next) {
			next, changes = t, true
		}
	}
	for _, d := range p.Detached {
		if d.Started > 0 {
			take(p.Now + AgeChange(max(p.Now-d.Started, 0)))
		}
		for _, pr := range d.Procs {
			if pr.Started > 0 {
				take(p.Now + AgeChange(max(p.Now-pr.Started, 0)))
			}
		}
	}
	for _, s := range p.Schedules {
		if s.Due > p.Now {
			take(p.Now + timeLeftChange(s.Due-p.Now))
		}
	}
	return next
}
