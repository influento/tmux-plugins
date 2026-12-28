package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/influento/tmux-plugins/internal/foreground"
	"github.com/influento/tmux-plugins/internal/shell"
	"github.com/influento/tmux-plugins/internal/typein"
	"github.com/influento/tmux-plugins/tmux-agent/internal/agent"
	"github.com/influento/tmux-plugins/tmux-agent/internal/resume"
	"github.com/influento/tmux-plugins/tmux-agent/internal/sidebar"
	"github.com/influento/tmux-plugins/tmux-agent/internal/theme"
)

// resumeSpan is how far back the sessions to resume go.
const resumeSpan = 7 * 24 * time.Hour

// typeHereTimeout is how long ctrl-o waits for the pane's shell to show and
// start the command, with the popup open.
const typeHereTimeout = 8 * time.Second

// pastSessionsJSON is what `resume --json` prints.
type pastSessionsJSON struct {
	Version  int                 `json:"version"`
	Sessions []agent.PastSession `json:"sessions"`
}

// resumeCommand shows the sessions of every agent that can go on: on the
// terminal, in a popup on a client, or as JSON.
func (a *app) resumeCommand(args []string, stdin io.Reader) error {
	fs := flag.NewFlagSet("resume", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	client := fs.String("popup", "", "")
	pane := fs.String("pane", a.getenv("TMUX_PANE"), "")
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 {
		return errUsage
	}
	if *client != "" {
		return a.resumePopup(*client)
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	if *asJSON {
		sessions, left, err := a.pastSessions(ctx)
		if err != nil {
			return err
		}
		if left != nil {
			fmt.Fprintf(a.stderr, "tmux-agent resume: %v\n", left)
		}
		if sessions == nil {
			sessions = []agent.PastSession{}
		}
		enc := json.NewEncoder(a.stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(pastSessionsJSON{Version: contractVersion, Sessions: sessions})
	}
	if *pane == "" {
		return errors.New("not inside tmux: pass --pane")
	}
	from, err := a.resumeFrom(ctx, *pane)
	if err != nil {
		return err
	}
	sessions, left, err := a.pastSessions(ctx)
	if err != nil {
		return err
	}
	p := resume.New(sessions, a.env.RepoOf(ctx, from.dir))
	if left != nil {
		p.Note = left.Error()
	}
	return a.resumeLoop(p, from, stdin)
}

// pastSessions are the sessions to resume. left says why some are not
// among them (an agent whose transcripts cannot be listed), for the user to
// read beside the others; a list with none, or one cut short, is the error.
func (a *app) pastSessions(ctx context.Context) (sessions []agent.PastSession, left, err error) {
	sessions, err = a.env.PastSessions(ctx, time.Now().Add(-resumeSpan), a.events)
	if err != nil && (len(sessions) == 0 || ctx.Err() != nil) {
		return nil, nil, err
	}
	return sessions, err, nil
}

// resumePopup opens the popup on the client, for the pane it shows.
func (a *app) resumePopup(client string) error {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	pane, _, err := a.where(ctx, client)
	if err != nil {
		return err
	}
	if pane == "" {
		return fmt.Errorf("no client %s", client)
	}
	border := "fg=" + theme.Read(ctx, a.tmux).Lavender
	// A second -E keeps the popup open on an error, to be read.
	_, err = a.tmux.Interactive(context.Background(), "display-popup", "-c", client, "-t", pane, "-E", "-E",
		"-w", "90%", "-h", "85%", "-b", "rounded", "-S", border, "-T", " resume ", a.self, "resume", "--pane", pane)
	return err
}

// resumeFrom is the pane the popup was opened on.
type resumeFrom struct {
	pane, session, dir string
}

// resumeFrom reads the pane. The panel stands for the main pane that had
// the focus before it.
func (a *app) resumeFrom(ctx context.Context, pane string) (resumeFrom, error) {
	main, err := a.tmux.Display(ctx, pane, "#{?#{"+sidebar.OptClient+"},#{"+sidebar.OptLast+"},}")
	if err != nil {
		return resumeFrom{}, err
	}
	out, err := a.tmux.Display(ctx, cmp.Or(main, pane), "#{pane_id}\x1f#{session_id}\x1f#{pane_current_path}")
	if err != nil {
		return resumeFrom{}, err
	}
	f := strings.SplitN(out, "\x1f", 3)
	if len(f) != 3 {
		return resumeFrom{}, fmt.Errorf("display-message printed %q", out)
	}
	return resumeFrom{f[0], f[1], f[2]}, nil
}

// resumeLoop draws p on the terminal until a session goes on or the user
// closes it.
func (a *app) resumeLoop(p *resume.Popup, from resumeFrom, stdin io.Reader) error {
	t, err := openTerm(stdin, a.stdout)
	if err != nil {
		return err
	}
	defer t.close()
	view := resume.View{Palette: theme.Read(context.Background(), a.tmux), Marks: marks(a.reg)}
	keys := make(chan string)
	go t.keys(keys)
	resized := make(chan os.Signal, 1)
	signal.Notify(resized, syscall.SIGWINCH)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT)
	defer signal.Stop(resized)
	defer signal.Stop(stop)
	for {
		view.Width, view.Height = t.size()
		view.Now = time.Now()
		t.draw(p.Render(view))
		select {
		case <-stop:
			return nil
		case <-resized:
			continue
		case k, ok := <-keys:
			if !ok {
				return nil
			}
			p.Note = ""
			goOn := a.resumeInWindow
			switch k {
			case "\x1b", "\x03": // Esc, ctrl-c
				return nil
			case "\r":
			case "\x0f": // ctrl-o
				goOn = a.resumeInPane
			default:
				resumeKey(p, view, k)
				continue
			}
			s, ok := p.Session()
			if !ok {
				continue
			}
			if err := goOn(s, from); err != nil {
				p.Note = err.Error()
				continue
			}
			return nil
		}
	}
}

// resumeKey acts on a key that moves the cursor, searches or picks the
// scope.
func resumeKey(p *resume.Popup, v resume.View, k string) {
	if b, x, y, ok := mouse(k); ok {
		switch b {
		case mouseWheelUp:
			p.Move(-1)
		case mouseWheelDown:
			p.Move(1)
		case mouseLeft:
			p.Click(v, x, y)
		}
		return
	}
	switch k {
	case "\x1b[A", "\x10", "\x0b": // up, ctrl-p, ctrl-k
		p.Move(-1)
	case "\x1b[B", "\x0e", "\n": // down, ctrl-n, ctrl-j
		p.Move(1)
	case "\x1b[5~": // page up
		p.Move(-v.Page())
	case "\x1b[6~": // page down
		p.Move(v.Page())
	case "\t":
		p.Toggle()
	case "\x7f", "\b":
		p.Erase()
	case "\x17": // ctrl-w
		p.EraseWord()
	case "\x15": // ctrl-u
		p.Clear()
	default:
		if k[0] >= ' ' { // no other control or escape sequence
			p.Type(k)
		}
	}
}

// resumeInWindow resumes s in a new window of the session the popup was
// opened in, and shows it.
func (a *app) resumeInWindow(s agent.PastSession, from resumeFrom) error {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	ag := a.reg.Get(s.Agent)
	r, ok := ag.(agent.Resumer)
	if !ok {
		return fmt.Errorf("%s cannot resume a session", s.Agent)
	}
	var opts []string
	if s.OwnName {
		opts = []string{"-n", strings.ReplaceAll(s.Window, "#", "##")} // a format
	}
	_, err := a.openWindow(ctx, from.session+":", s.Dir, ag, r.ResumeArgs(s.Session), opts...)
	return err
}

// resumeInPane types the resume of s into the pane the popup was opened
// on, which must be at a shell's prompt.
func (a *app) resumeInPane(s agent.PastSession, from resumeFrom) error {
	ctx, cancel := context.WithTimeout(context.Background(), typeHereTimeout)
	defer cancel()
	sh, _, err := a.tmux.Option(ctx, "-g", "", "default-shell")
	if err != nil {
		return err
	}
	out, err := a.tmux.Display(ctx, from.pane, "#{pane_pid} #{pane_current_command}")
	if err != nil {
		return err
	}
	pidText, command, _ := strings.Cut(out, " ")
	pid, err := strconv.Atoi(pidText)
	if err != nil {
		return fmt.Errorf("display-message printed %q", out)
	}
	if !foreground.IsShell("/proc", pid, sh) {
		return fmt.Errorf("this pane runs %s: enter opens a new window", command)
	}
	text, ok := agent.ReviveCommand(a.reg.Get(s.Agent), s.Session)
	if !ok {
		return fmt.Errorf("%s cannot resume session %s", s.Agent, s.Session)
	}
	if s.Dir != from.dir {
		text = shell.Join([]string{"cd", s.Dir}) + " && " + text
	}
	// Ctrl-c, not C-u: only it clears the whole prompt, and leaves the
	// normal mode of a shell's vi keys. A pane in copy mode would take it.
	if _, err := a.tmux.Run(ctx, "copy-mode", "-q", "-t", from.pane, ";", "send-keys", "-t", from.pane, "C-c"); err != nil {
		return err
	}
	if err := typein.Shell(ctx, a.tmux, from.pane, text, sh); err != nil {
		return fmt.Errorf("not resumed here: %w", err)
	}
	return nil
}
